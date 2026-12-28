package public

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/enterprise"
	"github.com/superplanehq/superplane/pkg/integrations/gitlab"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/gorm"
)

const gitLabOAuthRetry = "Start the GitLab connection again."

var errGitLabOAuthAttempt = errors.New("GitLab OAuth attempt is no longer valid")

func (s *Server) authorizeGitLabOAuth(w http.ResponseWriter, r *http.Request, orgID uuid.UUID) (uuid.UUID, uuid.UUID, bool) {
	session, valid := middleware.RealAccountSessionFromRequest(r, s.jwt)
	accountID, accountErr := uuid.Parse(session.AccountID)
	sessionID, sessionErr := uuid.Parse(session.ID)
	if r.Header.Get("Authorization") != "" || !valid || accountErr != nil || sessionErr != nil || accountID == uuid.Nil || sessionID == uuid.Nil {
		http.Error(w, gitLabOAuthRetry, http.StatusUnauthorized)
		return uuid.Nil, uuid.Nil, false
	}
	if !middleware.AdmitAccount(w, r, accountID) {
		return uuid.Nil, uuid.Nil, false
	}
	ctx := r.Context()
	member, err := models.FindActiveHumanUserByAccountAndOrganization(database.DB(ctx), orgID, accountID)
	if err != nil || s.authService == nil {
		http.Error(w, gitLabOAuthRetry, http.StatusForbidden)
		return uuid.Nil, uuid.Nil, false
	}
	if s.sso != nil {
		required, err := s.sso.CheckOrganizationAccess(ctx, member, enterprise.SSOAccessSession{AccountID: accountID, SSO: session.SSO})
		if err != nil || required != nil {
			http.Error(w, gitLabOAuthRetry, http.StatusForbidden)
			return uuid.Nil, uuid.Nil, false
		}
	}
	allowed, err := s.authService.CheckOrganizationPermission(ctx, member.ID.String(), orgID.String(), "integrations", "update")
	if err != nil || !allowed {
		http.Error(w, gitLabOAuthRetry, http.StatusForbidden)
		return uuid.Nil, uuid.Nil, false
	}
	return accountID, sessionID, true
}

func (s *Server) startGitLabOAuth(w http.ResponseWriter, r *http.Request) {
	setGitLabOAuthResponseHeaders(w)
	// A browser POST must come from this exact origin, including the scheme.
	base, err := url.Parse(s.BaseURL)
	origins := r.Header.Values("Origin")
	if err != nil || len(origins) != 1 || origins[0] == "" || origins[0] != canonicalBrowserOrigin(base) {
		http.Error(w, "Start the GitLab connection from SuperPlane.", http.StatusForbidden)
		return
	}
	id, err := uuid.Parse(mux.Vars(r)["integrationID"])
	if err != nil {
		http.NotFound(w, r)
		return
	}
	db := database.DB(r.Context())
	instance, err := models.FindUnscopedIntegrationInTransaction(db, id)
	if err != nil || instance.AppName != "gitlab" {
		http.NotFound(w, r)
		return
	}
	accountID, sessionID, authorized := s.authorizeGitLabOAuth(w, r, instance.OrganizationID)
	if !authorized {
		return
	}
	state, err := crypto.Base64String(32)
	if err != nil {
		http.Error(w, gitLabOAuthRetry, http.StatusInternalServerError)
		return
	}

	var authorizeURL string
	err = db.Transaction(func(tx *gorm.DB) error {
		locked, err := instance.ReloadForGitLabOAuth(tx)
		if err != nil {
			return err
		}
		config, configHash, err := s.gitLabOAuthConfiguration(tx, locked)
		if err != nil || locked.State == models.IntegrationStateReady {
			return errGitLabOAuthAttempt
		}
		authorizeURL, err = config.AuthorizationURL(gitlab.OAuthCallbackURL(s.BaseURL, locked.ID), state)
		if err != nil {
			return errGitLabOAuthAttempt
		}
		attempt := models.GitLabOAuthAttempt{
			IntegrationID: locked.ID, OrganizationID: locked.OrganizationID, AccountID: accountID, SessionID: sessionID,
			StateHash: gitLabOAuthHash(state), ConfigurationHash: configHash, ExpiresAt: time.Now().Add(10 * time.Minute),
		}
		if err := attempt.Replace(tx); err != nil {
			return err
		}
		return locked.MarkGitLabOAuthStarted(tx)
	})
	if writeGitLabOAuthError(w, err) {
		return
	}
	http.Redirect(w, r, authorizeURL, http.StatusSeeOther) // #nosec G710 -- URL is generated from the authorized integration's GitLab configuration.
}

func (s *Server) completeGitLabOAuth(w http.ResponseWriter, r *http.Request, instance *models.Integration) {
	if r.Method != http.MethodGet || r.URL.Path != s.BasePath+"/integrations/"+instance.ID.String()+"/callback" {
		http.NotFound(w, r)
		return
	}
	setGitLabOAuthResponseHeaders(w)
	accountID, sessionID, authorized := s.authorizeGitLabOAuth(w, r, instance.OrganizationID)
	if !authorized {
		return
	}
	query := r.URL.Query()
	state, code, providerDenied := query.Get("state"), query.Get("code"), query.Get("error") != ""
	if state == "" || (code == "" && !providerDenied) {
		http.Error(w, gitLabOAuthRetry, http.StatusBadRequest)
		return
	}

	db := database.DB(r.Context())
	attempt := models.GitLabOAuthAttempt{
		IntegrationID: instance.ID, OrganizationID: instance.OrganizationID, AccountID: accountID, SessionID: sessionID,
		StateHash: gitLabOAuthHash(state),
	}
	var config gitlab.Configuration
	err := db.Transaction(func(tx *gorm.DB) error {
		locked, err := instance.ReloadForGitLabOAuth(tx)
		if err != nil {
			return err
		}
		config, attempt.ConfigurationHash, err = s.gitLabOAuthConfiguration(tx, locked)
		if err != nil {
			return err
		}
		claimed, err := attempt.Claim(tx)
		if err == nil && !claimed {
			return errGitLabOAuthAttempt
		}
		return err
	})
	if writeGitLabOAuthError(w, err) {
		return
	}

	var tokens *gitlab.TokenResponse
	var metadata *gitlab.Metadata
	if !providerDenied {
		callbackURL := gitlab.OAuthCallbackURL(s.BaseURL, instance.ID)
		tokens, metadata, err = config.ExchangeOAuth(s.registry.HTTPContext().ForRequest(r.Context()), code, callbackURL)
		if err != nil {
			// Provider errors can contain credentials or response bodies.
			logging.ForIntegration(*instance).Warnf("GitLab OAuth authorization failed (%T)", err)
			tokens = nil
		}
	}
	if _, _, authorized := s.authorizeGitLabOAuth(w, r, instance.OrganizationID); !authorized {
		return
	}
	if writeGitLabOAuthError(w, s.finishGitLabOAuth(r.Context(), instance, &attempt, tokens, metadata)) {
		return
	}
	path := fmt.Sprintf("/%s/settings/integrations/%s", instance.OrganizationID, instance.ID)
	http.Redirect(w, r, path, http.StatusSeeOther) // #nosec G710 -- path contains only stored UUIDs.
}

func (s *Server) finishGitLabOAuth(ctx context.Context, instance *models.Integration, attempt *models.GitLabOAuthAttempt, tokens *gitlab.TokenResponse, metadata *gitlab.Metadata) error {
	return database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		locked, err := instance.ReloadForGitLabOAuth(tx)
		if err != nil {
			return err
		}
		_, configHash, err := s.gitLabOAuthConfiguration(tx, locked)
		if err != nil || configHash != attempt.ConfigurationHash {
			return errGitLabOAuthAttempt
		}
		removed, err := attempt.RemoveClaim(tx)
		if err != nil {
			return err
		}
		if !removed {
			return errGitLabOAuthAttempt
		}
		integration := contexts.NewIntegrationContext(tx, nil, locked, s.encryptor, s.registry, nil)
		if tokens == nil {
			integration.Error("GitLab did not complete the connection. Open GitLab to try again.")
		} else {
			if err := integration.SetSecret(gitlab.OAuthAccessToken, []byte(tokens.AccessToken)); err != nil {
				return err
			}
			if err := integration.SetSecret(gitlab.OAuthRefreshToken, []byte(tokens.RefreshToken)); err != nil {
				return err
			}
			if err := integration.ScheduleResync(tokens.GetExpiration()); err != nil {
				return err
			}
			integration.SetMetadata(metadata)
			integration.Ready()
		}
		integration.RemoveBrowserAction()
		_, err = locked.UpdateCallbackState(tx)
		return err
	})
}

func (s *Server) gitLabOAuthConfiguration(tx *gorm.DB, instance *models.Integration) (gitlab.Configuration, string, error) {
	stored := instance.Configuration.Data()
	if stored["authType"] != gitlab.AuthTypeAppOAuth {
		return gitlab.Configuration{}, "", errGitLabOAuthAttempt
	}
	integration := contexts.NewIntegrationContext(tx, nil, instance, s.encryptor, s.registry, nil)
	clientID, _ := integration.GetConfig("clientId")
	secret, _ := integration.GetConfig("clientSecret")
	if len(clientID) == 0 || len(secret) == 0 {
		return gitlab.Configuration{}, "", errGitLabOAuthAttempt
	}
	baseURL, _ := stored["baseUrl"].(string)
	groupID, _ := stored["groupId"].(string)
	config := gitlab.Configuration{BaseURL: baseURL, GroupID: groupID, ClientID: string(clientID), ClientSecret: string(secret)}
	// Bind to the stored configuration so edits during exchange cannot publish old credentials.
	encoded, err := json.Marshal(stored)
	return config, gitLabOAuthHash(string(encoded)), err
}

func gitLabOAuthHash(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

func setGitLabOAuthResponseHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
}

func writeGitLabOAuthError(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	status := http.StatusInternalServerError
	if errors.Is(err, errGitLabOAuthAttempt) || errors.Is(err, gorm.ErrRecordNotFound) {
		status = http.StatusBadRequest
	}
	http.Error(w, gitLabOAuthRetry, status)
	return true
}
