package core

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

// AccessDecision is the enforcement result for one cookie request.
type AccessDecision struct {
	Required   bool
	StartURL   string
	Connection *models.SSOConnection
}

// CheckOrganizationAccess applies the session rules for an active connection.
// A nil decision means the request may continue.
func (p *Pipeline) CheckOrganizationAccess(ctx context.Context, user *models.User, session authentication.AccountSession, browserDeadline time.Time) (*AccessDecision, error) {
	if user == nil || user.OrganizationID == uuid.Nil {
		return nil, nil
	}
	db := database.DB(ctx)
	conn, err := models.FindActiveSSOConnection(db, user.OrganizationID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	now := p.now()
	entry, ok := sessionProofFor(session.SSO, conn.ID)
	if ok {
		pastBrowserDeadline := !browserDeadline.IsZero() && !now.Before(browserDeadline)
		valid, err := validSessionProof(db, user.AccountID, entry, pastBrowserDeadline)
		if err != nil {
			return nil, err
		}
		if !valid {
			return required(conn), nil
		}
		authAt := time.Unix(entry.AuthUnix, 0)
		if SessionStillOpensOrganization(conn, authAt, now, user.IsOwner) {
			if conn.Enforcement != models.SSOEnforcementOptional && now.Sub(authAt) > time.Duration(conn.MaxSessionAgeSeconds)*time.Second {
				logging.AddRequestLogFields(ctx, map[string]any{"sso_owner_bypass": true})
			}
			return nil, nil
		}
		return required(conn), nil
	}

	if conn.Enforcement == models.SSOEnforcementOptional {
		return nil, nil
	}
	if user.IsOwner && conn.AllowOwnerBypass {
		logging.AddRequestLogFields(ctx, map[string]any{"sso_owner_bypass": true})
		return nil, nil
	}
	return required(conn), nil
}

func required(conn *models.SSOConnection) *AccessDecision {
	return &AccessDecision{
		Required:   true,
		StartURL:   "/auth/sso/" + conn.ID.String() + "/start",
		Connection: conn,
	}
}

// sessionProofFor finds the account session's SSO proof for one connection.
func sessionProofFor(raw string, connectionID uuid.UUID) (authentication.SSOSession, bool) {
	for _, session := range authentication.ParseSSOSessions(raw) {
		if session.ConnectionID == connectionID {
			return session, true
		}
	}
	return authentication.SSOSession{}, false
}

// validSessionProof also requires a way to match back-channel logout after the browser deadline.
func validSessionProof(db *gorm.DB, accountID *uuid.UUID, proof authentication.SSOSession, pastBrowserDeadline bool) (bool, error) {
	if accountID == nil {
		return false, nil
	}
	identity, err := models.FindSSOIdentityByAccount(db, proof.ConnectionID, *accountID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !identity.Active || revoked(identity, proof.AuthUnix) {
		return false, nil
	}
	if !pastBrowserDeadline {
		return true, nil
	}
	if proof.SubjectOnly {
		return identity.IDPSubject != nil && *identity.IDPSubject != "", nil
	}
	return identity.HasUnrevokedProviderSession(db, time.Unix(proof.AuthUnix, 0))
}

// SessionStillOpensOrganization reports whether a sign-in at authAt can still
// open the organization under the connection's current rules.
func SessionStillOpensOrganization(conn *models.SSOConnection, authAt, now time.Time, owner bool) bool {
	age := time.Duration(conn.MaxSessionAgeSeconds) * time.Second
	if now.Sub(authAt) <= age {
		return true
	}
	if conn.Enforcement == models.SSOEnforcementOptional {
		return true
	}
	return owner && conn.AllowOwnerBypass
}

func revoked(identity *models.SSOIdentity, authUnix int64) bool {
	if identity.SessionsRevokedAt == nil {
		return false
	}
	return !identity.SessionsRevokedAt.Before(time.Unix(authUnix, 0))
}
