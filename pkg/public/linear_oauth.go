package public

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/enterprise"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/gorm"
)

type linearOAuthProvider interface {
	HandleOAuthCallback(core.HTTPRequestContext) bool
	LoadWorkspaceMetadata(core.HTTPContext, core.IntegrationContext) error
}

func (s *Server) HandleLinearOAuthCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	integration, err := models.FindHostedLinearOAuthAttempt(database.DB(r.Context()), r.URL.Query().Get("state"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.completeLinearOAuth(w, r, integration, true)
}

func (s *Server) completeLinearOAuth(w http.ResponseWriter, r *http.Request, integration *models.Integration, hosted bool) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	state := r.URL.Query().Get("state")
	attemptState, attemptHosted, binding := integration.LinearOAuthAttempt()
	if state == "" || state != attemptState || hosted != attemptHosted || binding.SessionID == "" {
		http.NotFound(w, r)
		return
	}
	session, valid := middleware.RealAccountSessionFromRequest(r, s.jwt)
	if !valid || r.Header.Get("Authorization") != "" {
		http.Error(w, "Browser session required", http.StatusUnauthorized)
		return
	}
	if session.AccountID != binding.AccountID || session.ID != binding.SessionID {
		http.Error(w, "Invalid Linear authorization response", http.StatusForbidden)
		return
	}
	account, err := uuid.Parse(session.AccountID)
	if err != nil {
		http.Error(w, "Invalid Linear authorization response", http.StatusForbidden)
		return
	}

	ctx := r.Context()
	db := database.DB(ctx)
	orgID := integration.OrganizationID.String()
	membership, err := middleware.ResolveAccountMembership(ctx, db, enterprise.SSOAccessSession{AccountID: account, SSO: session.SSO}, orgID, s.sso)
	if err != nil || membership.Organization.ID != integration.OrganizationID {
		http.Error(w, "Invalid Linear authorization response", http.StatusForbidden)
		return
	}
	allowed, err := s.authService.CheckOrganizationPermission(ctx, membership.User.ID.String(), orgID, "integrations", "update")
	if err != nil || !allowed {
		http.Error(w, "Invalid Linear authorization response", http.StatusForbidden)
		return
	}

	claim, err := integration.ClaimLinearOAuthAttempt(db, state, hosted, binding)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.finishClaimedLinearOAuth(w, r, db, integration, state, claim)
}

func (s *Server) finishClaimedLinearOAuth(w http.ResponseWriter, r *http.Request, db *gorm.DB, integration *models.Integration, state, claim string) {
	integrationProvider, err := s.registry.GetIntegration("linear")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	provider, ok := registry.UnwrapIntegration(integrationProvider).(linearOAuthProvider)
	if !ok {
		http.NotFound(w, r)
		return
	}

	response := httptest.NewRecorder()
	authorized, err := s.commitLinearOAuth(r, db, integration, state, claim, provider, response)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			http.NotFound(w, r)
			return
		}
		logging.ForIntegration(*integration).WithError(err).Error("failed to complete Linear OAuth")
		http.Error(w, "Could not complete Linear authorization", http.StatusInternalServerError)
		return
	}
	if authorized != nil {
		s.loadLinearWorkspace(r.Context(), db, authorized, provider)
	}
	for name, values := range response.Header() {
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}
	w.WriteHeader(response.Code)
	_, _ = w.Write(response.Body.Bytes())
}

func (s *Server) commitLinearOAuth(r *http.Request, db *gorm.DB, integration *models.Integration, state, claim string, provider linearOAuthProvider, response *httptest.ResponseRecorder) (*models.Integration, error) {
	// Bound the time that provider I/O can hold the integration lock.
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var authorized *models.Integration
	var exchangeFailed bool
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		current, err := models.LockActiveIntegration(tx, integration.OrganizationID, integration.ID)
		if err != nil {
			return err
		}
		if current.LinearOAuthClaim() != claim {
			return gorm.ErrRecordNotFound
		}
		// Keep the expected state available to Linear only until this request returns.
		current.Metadata.Data()["linearOAuthState"] = state
		// Leave time to persist the result before either the transaction or PostgreSQL times out.
		deadline, _ := ctx.Deadline()
		timeout := time.Until(deadline) / 2
		if idleTimeout := database.LoadConfig().IdleInTransactionSessionTimeout; idleTimeout > 0 {
			timeout = min(timeout, idleTimeout/2)
		}
		exchangeCtx, cancelExchange := context.WithTimeout(ctx, timeout)
		defer cancelExchange()
		exchanged := provider.HandleOAuthCallback(core.HTTPRequestContext{
			Logger: logging.ForIntegration(*current), Request: r, Response: response,
			BaseURL: s.BaseURL, OrganizationID: current.OrganizationID.String(),
			HTTP:        integrationCallHTTP{ctx: exchangeCtx, underlying: s.registry.HTTPContextInTransaction(tx)},
			Integration: contexts.NewIntegrationContext(tx, nil, current, s.encryptor, s.registry, nil),
		})
		if response.Code >= http.StatusInternalServerError {
			return errors.New("Linear OAuth callback failed")
		}
		exchangeFailed = !exchanged && response.Code == http.StatusSeeOther
		current.ClearLinearOAuthAttempt()
		if _, err := current.UpdateCallbackState(tx); err != nil || !exchanged {
			return err
		}
		// Capture the committed version so a restart or sync can supersede this lookup.
		authorized, err = models.FindIntegrationInTransaction(tx, current.OrganizationID, current.ID)
		return err
	})
	if err != nil && exchangeFailed {
		// The attempt was already consumed. The user can restart from settings.
		logging.ForIntegration(*integration).WithError(err).Warn("failed to clear Linear OAuth claim after exchange failure")
		return nil, nil
	}
	return authorized, err
}

func (s *Server) loadLinearWorkspace(ctx context.Context, db *gorm.DB, authorized *models.Integration, provider linearOAuthProvider) {
	lookupCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	lookupDB := db.WithContext(lookupCtx)
	workspace := contexts.NewIntegrationContext(lookupDB, nil, authorized, s.encryptor, s.registry, nil)
	httpClient := integrationCallHTTP{ctx: lookupCtx, underlying: s.registry.HTTPContext()}
	lookupErr := provider.LoadWorkspaceMetadata(httpClient, workspace)
	logger := logging.ForIntegration(*authorized)
	if lookupErr != nil {
		logger.WithError(lookupErr).Warn("failed to load Linear workspace data after authorization")
	}

	err := db.Transaction(func(tx *gorm.DB) error {
		current, err := models.LockActiveIntegration(tx, authorized.OrganizationID, authorized.ID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !current.UpdatedAt.Equal(*authorized.UpdatedAt) {
			return nil
		}
		if lookupErr != nil {
			workspace.Error("connected, but failed to load workspace data: " + lookupErr.Error())
		} else {
			workspace.Ready()
		}
		_, err = authorized.UpdateCallbackState(tx)
		return err
	})
	if err != nil {
		logger.WithError(err).Warn("failed to save Linear workspace data after authorization")
	}
}
