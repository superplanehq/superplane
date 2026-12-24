package organizations

import (
	"context"
	"strings"

	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/linear"
	"github.com/superplanehq/superplane/pkg/models"
)

type linearOAuthSessionKey struct{}

type linearOAuthSession struct {
	binding core.BrowserSessionBinding
	userID  string
	orgID   string
	auth    authorization.Authorization
}

// WithLinearOAuthSession carries a validated browser session from the local gateway.
func WithLinearOAuthSession(ctx context.Context, session authentication.AccountSession, actor *models.User, auth authorization.Authorization) context.Context {
	if !actor.IsHuman() || actor.AccountID == nil || actor.AccountID.String() != session.AccountID || session.ID == "" {
		return ctx
	}
	return context.WithValue(ctx, linearOAuthSessionKey{}, linearOAuthSession{
		binding: core.BrowserSessionBinding{AccountID: session.AccountID, SessionID: session.ID},
		userID:  actor.ID.String(), orgID: actor.OrganizationID.String(), auth: auth,
	})
}

func linearOAuthWriter(ctx context.Context, instance *models.Integration) *core.BrowserSessionBinding {
	if instance.AppName != "linear" {
		return nil
	}
	session, ok := ctx.Value(linearOAuthSessionKey{}).(linearOAuthSession)
	actor, _ := authentication.GetUserIdFromMetadata(ctx)
	if !ok || actor != session.userID || instance.OrganizationID.String() != session.orgID {
		return nil
	}
	allowed, err := session.auth.CheckOrganizationPermission(ctx, actor, session.orgID, "integrations", "update")
	if err != nil || !allowed {
		return nil
	}
	return &session.binding
}

func canShareBrowserAction(ctx context.Context, instance *models.Integration) bool {
	if instance.AppName != "linear" || strings.HasPrefix(instance.BrowserAction.Data().URL, linear.AppsNewURL+"?") {
		return true
	}
	state, _, binding := instance.LinearOAuthAttempt()
	if state == "" || binding.SessionID == "" {
		return false
	}
	writer := linearOAuthWriter(ctx, instance)
	return writer != nil && *writer == binding
}

func integrationStatusState(instance *models.Integration) string {
	if instance.AppName == "linear" && instance.State == models.IntegrationStateReady {
		// Older Linear connections could stay ready while waiting for consent.
		state, _, _ := instance.LinearOAuthAttempt()
		legacyState, _ := instance.Metadata.Data()["state"].(string)
		if state != "" || legacyState != "" || instance.LinearOAuthClaim() != "" {
			return models.IntegrationStatePending
		}
	}
	return instance.State
}
