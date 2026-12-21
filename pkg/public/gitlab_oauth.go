package public

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/gitlab"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/gorm"
)

func (s *Server) handleGitLabIntegrationRequest(w http.ResponseWriter, r *http.Request, integration *models.Integration) {
	if r.URL.Path != s.BasePath+"/integrations/"+integration.ID.String()+"/callback" ||
		integration.Configuration.Data()["authType"] != gitlab.AuthTypeAppOAuth {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	middleware.AccountAuthMiddleware(s.jwt)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.completeGitLabOAuth(w, r, integration)
	})).ServeHTTP(w, r)
}

func (s *Server) completeGitLabOAuth(w http.ResponseWriter, r *http.Request, integration *models.Integration) {
	if rejectInSupportSession(w, r) {
		return
	}
	ctx := r.Context()
	account, ok := middleware.GetAccountFromContext(ctx)
	if !ok {
		http.Error(w, "account session required", http.StatusUnauthorized)
		return
	}

	db := database.DB(ctx)
	user, err := models.FindActiveHumanUserByAccountAndOrganization(db, integration.OrganizationID, account.ID)
	if err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	allowed, err := s.authService.CheckOrganizationPermission(ctx, user.ID.String(), integration.OrganizationID.String(), "integrations", "update")
	if err != nil || !allowed {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	query := r.URL.Query()
	state, code := query.Get("state"), query.Get("code")
	metadata := integration.Metadata.Data()
	pendingState, _ := metadata["state"].(string)
	if query.Get("error") != "" || code == "" || state == "" || state != pendingState {
		http.Error(w, "invalid GitLab OAuth callback", http.StatusBadRequest)
		return
	}
	initiator, _ := metadata["oauthStartedBy"].(string)
	if initiator != user.ID.String() {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	claimed, err := integration.ClaimGitLabOAuthState(db, state, user.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		http.Error(w, "invalid GitLab OAuth callback", http.StatusBadRequest)
		return
	}
	if err != nil {
		logging.ForIntegration(*integration).WithError(err).Error("failed to claim GitLab OAuth state")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	logger := logging.ForIntegration(*claimed)
	redirectURI := fmt.Sprintf("%s/api/v1/integrations/%s/callback", s.BaseURL, claimed.ID)
	tokens, oauthMetadata, err := gitlab.PrepareOAuthCallback(core.SyncContext{
		Logger:      logger,
		HTTP:        s.registry.HTTPContext(),
		Integration: contexts.NewIntegrationContext(db, nil, claimed, s.encryptor, s.registry, nil),
	}, code, redirectURI)
	if err == nil && tokens != nil {
		err = s.saveGitLabOAuthCallback(db, claimed, tokens, oauthMetadata)
	}
	if err != nil {
		logger.WithError(err).Error("failed to complete GitLab OAuth callback")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	settingsPath := fmt.Sprintf("/%s/settings/integrations/%s", claimed.OrganizationID, claimed.ID)
	http.Redirect(w, r, settingsPath, http.StatusSeeOther) // #nosec G710 -- The fixed same-origin path contains only stored UUIDs.
}

func (s *Server) saveGitLabOAuthCallback(db *gorm.DB, claimed *models.Integration, tokens *gitlab.TokenResponse, metadata *gitlab.Metadata) error {
	return db.Transaction(func(tx *gorm.DB) error {
		integration := contexts.NewIntegrationContext(tx, nil, claimed, s.encryptor, s.registry, nil)
		integration.SetMetadata(metadata)
		integration.Ready()

		// Lock the claimed version before writing secrets or scheduling a sync.
		saved, err := claimed.UpdateIfUnchanged(tx, claimed.UpdatedAt)
		if err != nil || !saved {
			return err
		}
		if err := integration.SetSecret(gitlab.OAuthAccessToken, []byte(tokens.AccessToken)); err != nil {
			return err
		}
		if tokens.RefreshToken != "" {
			if err := integration.SetSecret(gitlab.OAuthRefreshToken, []byte(tokens.RefreshToken)); err != nil {
				return err
			}
		}
		return integration.ScheduleResync(tokens.GetExpiration())
	})
}
