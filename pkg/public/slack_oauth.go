package public

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/slack"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/gorm"
)

const slackOAuthLifetime = 15 * time.Minute

func (s *Server) HandleSlackOAuthStart(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	app := config.LoadSlackAppConfig()
	id, err := uuid.Parse(r.URL.Query().Get("integrationId"))
	if !app.Enabled() || err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	state, err := uuid.NewRandom()
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	var metadata slack.Metadata
	err = database.DB(r.Context()).Transaction(func(tx *gorm.DB) error {
		integration, err := models.LockSlackIntegration(tx, id)
		if err != nil {
			return err
		}
		metadata = slack.OAuthMetadata(integration.Metadata.Data())
		if metadata.OAuthAppID != app.AppID || integration.BrowserAction == nil ||
			!s.canFinishSlackOAuth(r, integration, metadata.OAuthActorID) {
			return gorm.ErrRecordNotFound
		}
		// Generate state here so the integration API never returns it to other members.
		metadata.OAuthStateHash = slack.OAuthStateHash(state.String())
		metadata.OAuthStateExpires = time.Now().Add(slackOAuthLifetime).Unix()
		connection := contexts.NewIntegrationContext(tx, nil, integration, s.encryptor, s.registry, nil)
		connection.SetMetadata(metadata)
		return tx.Model(integration).Update("metadata", integration.Metadata).Error
	})
	if err != nil {
		http.Error(w, "This Slack authorization expired. Start again in SuperPlane.", http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, slack.OAuthAuthorizeURL(app, s.BaseURL, metadata.TeamID, state.String()), http.StatusSeeOther)
}

func (s *Server) HandleSlackOAuthCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	app := config.LoadSlackAppConfig()
	state := r.URL.Query().Get("state")
	if _, err := uuid.Parse(state); !app.Enabled() || err != nil {
		http.Error(w, "Invalid Slack authorization request.", http.StatusBadRequest)
		return
	}

	db := database.DB(r.Context())
	stateHash := slack.OAuthStateHash(state)
	pending, err := models.FindSlackOAuthState(db, stateHash)
	if err != nil {
		http.Error(w, "This Slack authorization expired. Start again in SuperPlane.", http.StatusBadRequest)
		return
	}
	metadata := slack.OAuthMetadata(pending.Metadata.Data())
	if !s.canFinishSlackOAuth(r, pending, metadata.OAuthActorID) {
		http.Error(w, "Sign in to the account that started Slack setup.", http.StatusForbidden)
		return
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		current, err := models.LockSlackIntegration(tx, pending.ID)
		if err != nil {
			return err
		}
		metadata = slack.OAuthMetadata(current.Metadata.Data())
		if current.BrowserAction == nil || metadata.OAuthStateHash != stateHash ||
			metadata.OAuthAppID != app.AppID || metadata.OAuthStateExpires <= time.Now().Unix() {
			return gorm.ErrRecordNotFound
		}
		pending = current
		return tx.Model(current).Update("browser_action", nil).Error
	})
	if err != nil {
		http.Error(w, "This Slack authorization expired. Start again in SuperPlane.", http.StatusBadRequest)
		return
	}

	outcome := "authorization"
	var connectedID uuid.UUID
	if r.URL.Query().Get("error") == "access_denied" {
		outcome = "denied"
	} else if code := r.URL.Query().Get("code"); code != "" {
		connectedID, outcome = s.exchangeSlackOAuth(r, app, pending, metadata, code)
	}
	if outcome != "" {
		// Limit the update to this attempt so a newer authorization can continue.
		_ = db.Model(pending).Where("metadata->>'oauthStateHash' = ?", stateHash).
			Updates(map[string]any{"state": models.IntegrationStateError, "state_description": slackOAuthErrorMessage(outcome)}).Error
	}
	organizationID := pending.OrganizationID.String()
	var organizationSlug string
	if organization, err := models.FindOrganizationByIDInTransaction(db, organizationID); err == nil {
		organizationSlug = organization.Slug
	}
	target, _ := url.Parse(slack.OAuthReturnPath(metadata.OAuthReturnPath, organizationID, organizationSlug))
	query := target.Query()
	if connectedID != uuid.Nil && (query.Get("slackIntake") == "1" || target.Path == "/slack/install") {
		query.Set("slackIntegrationId", connectedID.String())
	}
	if outcome != "" {
		query.Set("slackError", outcome)
	}
	target.RawQuery = query.Encode()
	http.Redirect(w, r, target.String(), http.StatusSeeOther)
}

func (s *Server) canFinishSlackOAuth(r *http.Request, pending *models.Integration, actorID string) bool {
	account, ok := middleware.GetEffectiveAccountFromContext(r.Context())
	if !ok {
		return false
	}
	user, err := models.FindActiveHumanUserByAccountAndOrganization(database.DB(r.Context()), pending.OrganizationID, account.ID)
	if err != nil || user.ID.String() != actorID {
		return false
	}
	for _, action := range []string{"create", "update"} {
		allowed, err := s.authService.CheckOrganizationPermission(r.Context(), actorID, pending.OrganizationID.String(), "integrations", action)
		if err == nil && allowed {
			return true
		}
	}
	return false
}

func (s *Server) exchangeSlackOAuth(r *http.Request, app config.SlackAppConfig, pending *models.Integration, metadata slack.Metadata, code string) (uuid.UUID, string) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	transport := s.registry.HTTPContext()
	grant, err := slack.ExchangeOAuthCode(ctx, transport, app, s.BaseURL, code)
	if err != nil {
		return uuid.Nil, "authorization"
	}
	if metadata.TeamID != "" && metadata.TeamID != grant.Team.ID {
		return uuid.Nil, "workspace"
	}
	identity, err := grant.Verify(ctx, transport)
	if err != nil {
		return uuid.Nil, "authorization"
	}
	paid := true
	if app.Marketplace {
		paid, err = grant.PaidWorkspace(ctx, transport)
		if err != nil {
			return uuid.Nil, "billing"
		}
	}

	var connectedID uuid.UUID
	outcome := "authorization"
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := models.LockSlackOAuthWorkspace(tx, app.AppID, grant.Team.ID); err != nil {
			return err
		}
		current, err := models.LockSlackIntegration(tx, pending.ID)
		if err != nil {
			return err
		}
		if current.BrowserAction != nil || slack.OAuthMetadata(current.Metadata.Data()).OAuthStateHash != metadata.OAuthStateHash {
			return gorm.ErrRecordNotFound
		}
		owner, err := models.FindSlackOAuthWorkspace(tx, app.AppID, grant.Team.ID)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil && (owner.OrganizationID != current.OrganizationID || owner.DeletedAt.Valid) {
			outcome = "workspace"
			return nil
		}
		if !paid {
			if err := slack.UninstallOAuthApp(ctx, transport, app, grant.AccessToken); err != nil {
				outcome = "billing"
				return err
			}
			outcome = "plan"
			return nil
		}
		if owner.ID != uuid.Nil && owner.ID != current.ID {
			if err := tx.Delete(current).Error; err != nil {
				return err
			}
			current, err = models.LockSlackIntegration(tx, owner.ID)
			if err != nil {
				return err
			}
		}
		integration := contexts.NewIntegrationContext(tx, nil, current, s.encryptor, s.registry, nil)
		if err := integration.SetSecret(slack.OAuthBotToken, []byte(grant.AccessToken)); err != nil {
			return err
		}
		integration.SetMetadata(slack.Metadata{
			OAuthAppID: app.AppID, OAuthInstalledAt: time.Now().Unix(), TeamID: identity.TeamID, Team: identity.Team,
			URL: identity.URL, UserID: identity.UserID, User: identity.User, BotID: identity.BotID,
		})
		integration.Ready()
		integration.RemoveBrowserAction()
		connectedID, outcome = current.ID, ""
		return tx.Save(current).Error
	})
	if err != nil && outcome != "billing" {
		return uuid.Nil, "authorization"
	}
	return connectedID, outcome
}

func slackOAuthErrorMessage(outcome string) string {
	switch outcome {
	case "denied":
		return "Slack authorization was canceled."
	case "plan":
		return "The SuperPlane app requires a paid Slack workspace."
	case "billing":
		return "SuperPlane could not verify the Slack plan. Try again."
	case "workspace":
		return "This Slack workspace cannot be connected here. Select a different workspace or reconnect the existing integration."
	default:
		return "SuperPlane could not connect to Slack. Try again."
	}
}
