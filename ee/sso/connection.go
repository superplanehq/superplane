package sso

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/enterprise"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

func (s *Service) GetConnection(ctx context.Context, orgID uuid.UUID) (*enterprise.SSOConnection, error) {
	conn, err := models.FindSSOConnectionByOrganization(database.DB(ctx), orgID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &enterprise.SSOConnection{}, nil
	}
	if err != nil {
		return nil, err
	}
	view, err := s.connectionView(conn)
	return view, err
}

func (s *Service) PutConnection(ctx context.Context, orgID, accountID uuid.UUID, input enterprise.SSOConnectionInput) (*enterprise.SSOConnection, error) {
	if err := s.requireLicense(ctx, orgID); err != nil {
		return nil, err
	}
	normalized, err := normalizeInput(input)
	if err != nil {
		return nil, err
	}

	var saved *models.SSOConnection
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		existing, err := models.FindSSOConnectionByOrganization(tx, orgID)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if existing != nil {
			existing, err = models.LockSSOConnection(tx, existing.ID)
			if err != nil {
				return err
			}
		}
		conn := existing
		if conn == nil {
			conn = &models.SSOConnection{
				ID:             uuid.New(),
				OrganizationID: orgID,
				Protocol:       models.SSOProtocolOIDC,
				Status:         models.SSOStatusDraft,
				CreatedBy:      &accountID,
				CreatedAt:      s.now(),
			}
		}
		previous, err := conn.OIDCConfig()
		if err != nil {
			return err
		}
		if existing != nil && conn.Status != models.SSOStatusDraft {
			if normalized.Issuer == "" {
				return invalid("The issuer URL is required.")
			}
			if normalized.ClientID == "" {
				return invalid("The client ID is required.")
			}
		}
		storedSecret := append([]byte(nil), conn.ClientSecret...)
		if err := s.applyInput(ctx, conn, normalized); err != nil {
			return err
		}
		next, err := conn.OIDCConfig()
		if err != nil {
			return err
		}
		issuerChanged := existing != nil && previous.Issuer != "" && previous.Issuer != normalized.Issuer
		claimChanged := existing != nil && previous.SubjectClaim != "" && previous.SubjectClaim != next.SubjectClaim
		if issuerChanged || claimChanged {
			count, err := conn.CountIdentities(tx)
			if err != nil {
				return err
			}
			if count > 0 && issuerChanged {
				return precondition("Delete this connection and create a new one before you change the issuer.")
			}
			if count > 0 && claimChanged {
				return precondition("Delete this connection and create a new one before you change the subject claim.")
			}
		}
		clientChanged := previous.ClientID != next.ClientID
		identityChanged := previous.Issuer != next.Issuer || clientChanged || previous.SubjectClaim != next.SubjectClaim
		secretChanged := existing != nil && s.clientSecretChanged(ctx, storedSecret, normalized.ClientSecret)
		if identityChanged || secretChanged {
			conn.LastTestedAt = nil
			conn.LastTestResult = nil
		}
		// A new secret on an active connection does not stop sign-in.
		// The issuer, client ID, and subject claim still return it to draft.
		if identityChanged && conn.Status == models.SSOStatusActive {
			conn.Status = models.SSOStatusDraft
		}
		if existing != nil && clientChanged {
			if err := conn.RevokeIdentitySessions(tx, s.now()); err != nil {
				return err
			}
		} else if !conn.IDPLogoutEnabled {
			if err := conn.ClearIdentityIDTokens(tx); err != nil {
				return err
			}
		}
		if err := conn.Save(tx); err != nil {
			return err
		}
		saved = conn
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.connectionView(saved)
}

func (s *Service) ActivateConnection(ctx context.Context, orgID uuid.UUID) (*enterprise.SSOConnection, error) {
	if err := s.requireLicense(ctx, orgID); err != nil {
		return nil, err
	}
	current, err := s.connectionForOrg(ctx, orgID)
	if err != nil {
		return nil, err
	}
	if err := requireProviderCredentials(current); err != nil {
		return nil, err
	}
	var saved *models.SSOConnection
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		conn, err := models.LockSSOConnection(tx, current.ID)
		if err != nil {
			return err
		}
		result, err := conn.TestResult()
		if err != nil {
			return err
		}
		if conn.LastTestedAt == nil || result == nil || !result.OK {
			return precondition("Test the connection before you activate it.")
		}
		count, err := models.CountVerifiedOrganizationDomains(tx, orgID)
		if err != nil {
			return err
		}
		if count < 1 {
			return precondition("Verify a domain before you activate Single Sign-On.")
		}
		conn.Status = models.SSOStatusActive
		if err := conn.Save(tx); err != nil {
			return err
		}
		saved = conn
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.connectionView(saved)
}

func (s *Service) DisableConnection(ctx context.Context, orgID uuid.UUID) (*enterprise.SSOConnection, error) {
	current, err := s.connectionForOrg(ctx, orgID)
	if err != nil {
		return nil, err
	}
	var saved *models.SSOConnection
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		conn, err := models.LockSSOConnection(tx, current.ID)
		if err != nil {
			return err
		}
		conn.Status = models.SSOStatusDisabled
		if err := conn.Save(tx); err != nil {
			return err
		}
		saved = conn
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.connectionView(saved)
}

func (s *Service) DeleteConnection(ctx context.Context, orgID uuid.UUID) error {
	conn, err := s.connectionForOrg(ctx, orgID)
	if err != nil {
		return err
	}
	return conn.Delete(database.DB(ctx))
}

func (s *Service) connectionForOrg(ctx context.Context, orgID uuid.UUID) (*models.SSOConnection, error) {
	conn, err := models.FindSSOConnectionByOrganization(database.DB(ctx), orgID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, notFound("This organization has no Single Sign-On connection.")
	}
	return conn, err
}

func normalizeInput(input enterprise.SSOConnectionInput) (enterprise.SSOConnectionInput, error) {
	input.Preset = models.NormalizeSSOPreset(input.Preset)
	if !models.ValidSSOPreset(input.Preset) {
		return input, invalid("The identity provider preset is not valid.")
	}
	input.DisplayName = strings.TrimSpace(input.DisplayName)
	if input.DisplayName == "" {
		return input, invalid("The display name is required.")
	}
	input.Issuer = strings.TrimRight(strings.TrimSpace(input.Issuer), "/")
	input.ClientID = strings.TrimSpace(input.ClientID)
	if input.DefaultRole == "" {
		input.DefaultRole = models.RoleOrgOperator
	}
	if !models.ValidSSORole(input.DefaultRole) {
		return input, invalid("The default role is not valid.")
	}
	if input.Enforcement == "" {
		input.Enforcement = models.SSOEnforcementOptional
	}
	if !models.ValidSSOEnforcement(input.Enforcement) {
		return input, invalid("The enforcement mode is not valid.")
	}
	if input.MaxSessionAgeSeconds == 0 {
		input.MaxSessionAgeSeconds = models.SSODefaultSessionAge
	}
	if input.MaxSessionAgeSeconds < models.SSOMinSessionAgeSeconds || input.MaxSessionAgeSeconds > models.SSOMaxSessionAgeSeconds {
		return input, invalid("The session age must be from 15 minutes to 7 days.")
	}
	if len(input.Scopes) == 0 {
		input.Scopes = []string{"openid", "email", "profile"}
	}
	defaults := models.DefaultOIDCConfig(input.Preset)
	if strings.TrimSpace(input.SubjectClaim) == "" {
		input.SubjectClaim = defaults.SubjectClaim
	}
	if strings.TrimSpace(input.EmailClaim) == "" {
		input.EmailClaim = defaults.EmailClaim
	}
	if strings.TrimSpace(input.NameClaim) == "" {
		input.NameClaim = defaults.NameClaim
	}
	return input, nil
}

func (s *Service) applyInput(ctx context.Context, conn *models.SSOConnection, input enterprise.SSOConnectionInput) error {
	cfg := models.OIDCConnectionConfig{
		Issuer:       input.Issuer,
		ClientID:     input.ClientID,
		Scopes:       input.Scopes,
		SubjectClaim: input.SubjectClaim,
		EmailClaim:   input.EmailClaim,
		NameClaim:    input.NameClaim,
	}
	conn.Preset = input.Preset
	conn.DisplayName = input.DisplayName
	conn.Enforcement = input.Enforcement
	conn.AllowOwnerBypass = input.AllowOwnerBypass
	conn.JITEnabled = input.JITEnabled
	conn.DefaultRole = input.DefaultRole
	conn.MaxSessionAgeSeconds = int(input.MaxSessionAgeSeconds)
	conn.IDPLogoutEnabled = input.IDPLogoutEnabled
	if err := conn.SetOIDCConfig(cfg); err != nil {
		return err
	}
	if err := s.adapter.ValidateConfig(ctx, conn); err != nil {
		return invalid(err.Error())
	}
	secret := strings.TrimSpace(input.ClientSecret)
	if secret == "" {
		if conn.Status != models.SSOStatusDraft && len(conn.ClientSecret) == 0 {
			return invalid("The client secret is required.")
		}
		return nil
	}
	encrypted, err := s.Encryptor.Encrypt(ctx, []byte(secret), []byte(models.SSOClientSecretAssociatedData))
	if err != nil {
		return err
	}
	conn.ClientSecret = encrypted
	return nil
}

func (s *Service) clientSecretChanged(ctx context.Context, stored []byte, next string) bool {
	secret := strings.TrimSpace(next)
	if secret == "" {
		return false
	}
	if len(stored) == 0 || s.Encryptor == nil {
		return true
	}
	plain, err := s.Encryptor.Decrypt(ctx, stored, []byte(models.SSOClientSecretAssociatedData))
	if err != nil {
		return true
	}
	return string(plain) != secret
}

func requireProviderCredentials(conn *models.SSOConnection) error {
	cfg, err := conn.OIDCConfig()
	if err != nil {
		return err
	}
	if strings.TrimSpace(cfg.Issuer) == "" || strings.TrimSpace(cfg.ClientID) == "" || len(conn.ClientSecret) == 0 {
		return precondition("Add the issuer URL, client ID and client secret before you test the connection.")
	}
	return nil
}

func (s *Service) connectionView(conn *models.SSOConnection) (*enterprise.SSOConnection, error) {
	cfg, err := conn.OIDCConfig()
	if err != nil {
		return nil, err
	}
	test, err := conn.TestResult()
	if err != nil {
		return nil, err
	}
	var last *enterprise.SSOTestResult
	if test != nil {
		last = &enterprise.SSOTestResult{OK: test.OK, Error: test.Error, Subject: test.Subject, Email: test.Email, Name: test.Name}
	}
	id := conn.ID.String()
	return &enterprise.SSOConnection{
		Exists:                   true,
		ID:                       conn.ID,
		OrganizationID:           conn.OrganizationID,
		Protocol:                 conn.Protocol,
		Preset:                   conn.Preset,
		DisplayName:              conn.DisplayName,
		Status:                   conn.Status,
		Enforcement:              conn.Enforcement,
		AllowOwnerBypass:         conn.AllowOwnerBypass,
		JITEnabled:               conn.JITEnabled,
		DefaultRole:              conn.DefaultRole,
		MaxSessionAgeSeconds:     int32(conn.MaxSessionAgeSeconds),
		IDPLogoutEnabled:         conn.IDPLogoutEnabled,
		Issuer:                   cfg.Issuer,
		ClientID:                 cfg.ClientID,
		Scopes:                   cfg.Scopes,
		SubjectClaim:             cfg.SubjectClaim,
		EmailClaim:               cfg.EmailClaim,
		NameClaim:                cfg.NameClaim,
		ClientSecretSet:          len(conn.ClientSecret) > 0,
		LastTestedAt:             conn.LastTestedAt,
		LastTest:                 last,
		RedirectURI:              s.BaseURL + "/auth/sso/" + id + "/callback",
		InitiateLoginURI:         s.BaseURL + "/auth/sso/" + id + "/start",
		PostLogoutRedirectURI:    s.BaseURL + "/login",
		BackChannelLogoutURI:     s.BaseURL + "/auth/sso/" + id + "/backchannel-logout",
		SCIMBaseURL:              s.BaseURL + "/scim/v2/" + id,
		GlobalTokenRevocationURI: s.BaseURL + "/auth/sso/" + id + "/global-token-revocation",
	}, nil
}

func (s *Service) recordTest(ctx context.Context, conn *models.SSOConnection, ok bool, reason, subject, email, name, note string) error {
	if len(reason) > 500 || strings.Contains(strings.ToLower(reason), "token") || strings.Contains(reason, "eyJ") {
		reason = "The sign-in test failed."
	}
	if ok && note != "" {
		reason = note
	}
	document := models.SSOTestResultDocument{OK: ok, Error: reason, Subject: subject, Email: email, Name: name}
	raw, err := json.Marshal(document)
	if err != nil {
		return err
	}
	now := s.now()
	tested, err := conn.OIDCConfig()
	if err != nil {
		return err
	}
	return database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		current, err := models.LockSSOConnection(tx, conn.ID)
		if err != nil {
			return err
		}
		latest, err := current.OIDCConfig()
		if err != nil {
			return err
		}
		if tested.Issuer != latest.Issuer || tested.ClientID != latest.ClientID || tested.SubjectClaim != latest.SubjectClaim {
			return nil
		}
		if err := current.RecordTest(tx, now, raw); err != nil {
			return err
		}
		conn.LastTestedAt = &now
		conn.LastTestResult = raw
		return nil
	})
}
