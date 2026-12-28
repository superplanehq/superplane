package slack

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/core"
)

func TestOAuthSetupUsesApplicationAndBindsTheInitiator(t *testing.T) {
	t.Setenv(config.EnvSlackAppID, "A123")
	t.Setenv(config.EnvSlackClientID, "client")
	t.Setenv(config.EnvSlackClientSecret, "secret")
	t.Setenv(config.EnvSlackSigningSecret, "signing")
	t.Setenv(config.EnvSlackAuthorizationsToken, "authorizations")
	ctx := &oauthSetupContext{}
	configuration := map[string]any{"setupReturnPath": "/org/factories/line?slackIntake=1"}
	require.NoError(t, ConfigureNewConnection(configuration))

	err := (&Slack{}).Sync(core.SyncContext{
		Integration: ctx, Configuration: configuration, ActorUserID: "member",
		BaseURL: "https://superplane.example", OrganizationID: "org",
	})
	require.NoError(t, err)
	require.Equal(t, http.MethodGet, ctx.action.Method)
	require.False(t, ctx.action.OpenInNewTab)
	require.Equal(t, "member", ctx.metadata.OAuthActorID)
	require.Equal(t, configuration["setupReturnPath"], ctx.metadata.OAuthReturnPath)
	require.Equal(t, "https://superplane.example"+OAuthStartPath+"?integrationId="+ctx.ID().String(), ctx.action.URL)
	require.Empty(t, ctx.metadata.OAuthStateHash)
}

type oauthSetupContext struct {
	core.IntegrationContext
	metadata Metadata
	action   core.BrowserAction
}

func (c *oauthSetupContext) ID() uuid.UUID { return uuid.Nil }

func (c *oauthSetupContext) GetMetadata() any                           { return c.metadata }
func (c *oauthSetupContext) SetMetadata(metadata any)                   { c.metadata = metadata.(Metadata) }
func (c *oauthSetupContext) NewBrowserAction(action core.BrowserAction) { c.action = action }

func TestExchangeOAuthCodeRejectsAnIncompleteGrant(t *testing.T) {
	transport := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		require.Equal(t, "/api/oauth.v2.access", req.URL.Path)
		require.NoError(t, req.ParseForm())
		require.Equal(t, "https://superplane.example/api/v1/slack/oauth/callback", req.PostForm.Get("redirect_uri"))
		return jsonResponse(http.StatusOK, `{"ok":true,"app_id":"A123","access_token":"test-bot","token_type":"bot","team":{"id":"T1"},"bot_user_id":"U1","scope":"chat:write"}`), nil
	})}

	_, err := ExchangeOAuthCode(t.Context(), transport, config.SlackAppConfig{AppID: "A123"}, "https://superplane.example", "code")
	require.ErrorContains(t, err, "required permissions")
}

func TestOAuthMarketplaceWorkspaceEligibility(t *testing.T) {
	for _, plan := range []struct {
		name string
		paid bool
	}{
		{name: "free", paid: false},
		{name: "std", paid: true},
	} {
		t.Run(plan.name, func(t *testing.T) {
			grant := OAuthGrant{AccessToken: "test-bot"}
			transport := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				require.Equal(t, "/api/team.billing.info", req.URL.Path)
				require.Equal(t, "Bearer test-bot", req.Header.Get("Authorization"))
				return jsonResponse(http.StatusOK, `{"ok":true,"plan":"`+plan.name+`"}`), nil
			})}
			paid, err := grant.PaidWorkspace(t.Context(), transport)
			require.NoError(t, err)
			require.Equal(t, plan.paid, paid)
		})
	}
}

func TestOAuthReturnPathKeepsMarketplaceInstallBoundToTheOrganization(t *testing.T) {
	returnPath := "/slack/install?organization=support"
	require.Equal(t, returnPath, OAuthReturnPath(returnPath, "support-id", "support"))
	require.Equal(t, "/support-id/settings/integrations", OAuthReturnPath(returnPath, "support-id", "engineering"))
	require.Equal(t, "/support-id/settings/integrations",
		OAuthReturnPath("https://example.org/slack/install?organization=support", "support-id", "support"))
}
