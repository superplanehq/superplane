package public

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/openrouter"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var errOpenRouterConsent = errors.New("OpenRouter consent is invalid or already used")

func (s *Server) handleOpenRouterBrowserRequest(w http.ResponseWriter, r *http.Request, integration *models.Integration) {
	integrationID := mux.Vars(r)["integrationID"]
	callbackPath := core.IntegrationRequestPath(s.BasePath, integrationID) + "/callback"
	start := r.URL.Path == openrouter.AuthorizePath(s.BasePath, integrationID)
	if !start && r.URL.Path != callbackPath {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")

	actor, ok := s.authorizeOpenRouterBrowserRequest(w, r, integration.OrganizationID)
	if !ok {
		return
	}
	if start {
		s.redirectToOpenRouterConsent(w, r, integration, actor, s.BaseURL+callbackPath)
		return
	}
	s.completeOpenRouterCallback(w, r, integration, actor)
}

func (s *Server) authorizeOpenRouterBrowserRequest(w http.ResponseWriter, r *http.Request, orgID uuid.UUID) (string, bool) {
	account, ok := middleware.RealAccountFromRequest(r, s.jwt)
	if !ok {
		http.Error(w, "A signed-in account is required", http.StatusUnauthorized)
		return "", false
	}
	if !middleware.AdmitAccount(w, r, account.ID) {
		return "", false
	}
	ctx := r.Context()
	member, err := models.FindActiveHumanUserByAccountAndOrganization(database.DB(ctx), orgID, account.ID)
	if err != nil {
		http.Error(w, "Access denied", http.StatusForbidden)
		return "", false
	}
	if s.sso != nil && !s.checkAccountOrganizationSSO(w, r, account, member) {
		return "", false
	}
	allowed, err := s.authService.CheckOrganizationPermission(ctx, member.ID.String(), orgID.String(), "integrations", "update")
	if err != nil || !allowed {
		http.Error(w, "Access denied", http.StatusForbidden)
		return "", false
	}
	return member.ID.String(), true
}

func (s *Server) redirectToOpenRouterConsent(w http.ResponseWriter, r *http.Request, integration *models.Integration, actor, callbackURL string) {
	var verifier string
	err := database.DB(r.Context()).Transaction(func(tx *gorm.DB) error {
		current, err := lockOpenRouterIntegration(tx, integration)
		if err != nil {
			return err
		}
		_, verifier, err = s.pendingOpenRouterConsent(tx, current, actor)
		return err
	})
	if err != nil {
		writeOpenRouterConsentError(w, err)
		return
	}
	http.Redirect(w, r, openrouter.ConsentURL(callbackURL, verifier), http.StatusSeeOther) // #nosec G710 -- ConsentURL uses the fixed OpenRouter endpoint and encodes the callback URL as a query parameter.
}

func (s *Server) completeOpenRouterCallback(w http.ResponseWriter, r *http.Request, integration *models.Integration, actor string) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query["code"]) != 1 || len(query["state"]) != 1 || query.Get("code") == "" || query.Get("state") == "" {
		writeOpenRouterConsentError(w, errOpenRouterConsent)
		return
	}
	ctx := r.Context()
	db := database.DB(ctx)
	claimed, verifier, err := s.claimOpenRouterConsent(db, integration, actor, query.Get("state"))
	if err != nil {
		writeOpenRouterConsentError(w, err)
		return
	}

	key, err := openrouter.NewAuth(s.openRouterOAuthHTTP).ExchangeCode(ctx, query.Get("code"), verifier)
	if err != nil {
		http.Error(w, "OpenRouter could not complete the connection. Edit the integration to restart.", http.StatusBadGateway)
		return
	}
	currentActor, ok := s.authorizeOpenRouterBrowserRequest(w, r, integration.OrganizationID)
	if !ok {
		return
	}
	if currentActor != actor {
		http.Error(w, "Access denied", http.StatusForbidden)
		return
	}
	if err := s.saveOpenRouterKey(db, integration, claimed, key); err != nil {
		writeOpenRouterConsentError(w, err)
		return
	}
	settingsURL := fmt.Sprintf("%s/%s/settings/integrations/%s", s.BaseURL, integration.OrganizationID, integration.ID)
	http.Redirect(w, r, settingsURL, http.StatusSeeOther) // #nosec G710 -- the destination uses the configured SuperPlane base URL and stored UUIDs.
}

func (s *Server) claimOpenRouterConsent(db *gorm.DB, integration *models.Integration, actor, state string) (openrouter.Consent, string, error) {
	var claimed openrouter.Consent
	var verifier string
	err := db.Transaction(func(tx *gorm.DB) error {
		current, err := lockOpenRouterIntegration(tx, integration)
		if err != nil {
			return err
		}
		claimed, verifier, err = s.pendingOpenRouterConsent(tx, current, actor)
		if err != nil {
			return err
		}
		if !openrouter.MatchesState(state, verifier) {
			return errOpenRouterConsent
		}
		claimed.Claimed = true
		integrationCtx := s.openRouterIntegrationContext(tx, current)
		integrationCtx.SetMetadata(claimed)
		integrationCtx.RemoveBrowserAction()
		// A ready pasted-key connection remains usable if the exchange fails.
		if current.State != models.IntegrationStateReady {
			integrationCtx.Error("Edit the integration to restart the OpenRouter connection if it does not complete.")
		}
		if err := current.DeleteSecret(tx, openrouter.SecretCodeVerifier); err != nil {
			return err
		}
		return current.PersistCallbackBeforeRedirect(tx, nil)
	})
	return claimed, verifier, err
}

func (s *Server) saveOpenRouterKey(db *gorm.DB, integration *models.Integration, claimed openrouter.Consent, key string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		current, err := lockOpenRouterIntegration(tx, integration)
		if err != nil {
			return err
		}
		consent, err := openrouter.ReadConsent(current.Metadata.Data())
		if err != nil || consent != claimed {
			return errOpenRouterConsent
		}
		integrationCtx := s.openRouterIntegrationContext(tx, current)
		if err := integrationCtx.SetSecret(openrouter.SecretAPIKey, []byte(key)); err != nil {
			return err
		}
		integrationCtx.SetMetadata(openrouter.Consent{})
		integrationCtx.RemoveBrowserAction()
		integrationCtx.Ready()
		return current.PersistCallbackBeforeRedirect(tx, nil)
	})
}

func lockOpenRouterIntegration(tx *gorm.DB, integration *models.Integration) (*models.Integration, error) {
	current, err := models.FindIntegrationInTransaction(tx.Clauses(clause.Locking{Strength: "UPDATE"}), integration.OrganizationID, integration.ID)
	if err != nil {
		return nil, err
	}
	if current.AppName != openrouter.Name {
		return nil, errOpenRouterConsent
	}
	return current, nil
}

func (s *Server) pendingOpenRouterConsent(db *gorm.DB, integration *models.Integration, actor string) (openrouter.Consent, string, error) {
	consent, err := openrouter.ReadConsent(integration.Metadata.Data())
	if err != nil || !consent.Pending() || consent.StartedBy != actor {
		return openrouter.Consent{}, "", errOpenRouterConsent
	}
	secrets, err := s.openRouterIntegrationContext(db, integration).GetSecrets()
	if err != nil {
		return openrouter.Consent{}, "", err
	}
	var verifier string
	for _, secret := range secrets {
		switch secret.Name {
		case openrouter.SecretAPIKey:
			return openrouter.Consent{}, "", errOpenRouterConsent
		case openrouter.SecretCodeVerifier:
			verifier = string(secret.Value)
		}
	}
	if verifier == "" {
		return openrouter.Consent{}, "", errOpenRouterConsent
	}
	return consent, verifier, nil
}

func (s *Server) openRouterIntegrationContext(db *gorm.DB, integration *models.Integration) *contexts.IntegrationContext {
	return contexts.NewIntegrationContext(db, nil, integration, s.encryptor, s.registry, nil)
}

func writeOpenRouterConsentError(w http.ResponseWriter, err error) {
	if errors.Is(err, errOpenRouterConsent) || errors.Is(err, gorm.ErrRecordNotFound) {
		http.Error(w, "OpenRouter consent is invalid or already used", http.StatusBadRequest)
		return
	}
	http.Error(w, "Could not complete the OpenRouter connection", http.StatusInternalServerError)
}
