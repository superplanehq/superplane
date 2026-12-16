package slack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/core"
)

const (
	OAuthStartPath    = "/api/v1/slack/oauth/start"
	OAuthCallbackPath = "/api/v1/slack/oauth/callback"
	OAuthBotToken     = "slackOAuthBotToken"
	oauthSetupKey     = "slackOAuth"
)

var oauthBotScopes = []string{
	"app_mentions:read", "chat:write", "chat:write.public",
	"channels:read", "channels:history", "groups:read", "groups:history",
	"im:read", "im:history", "mpim:read", "mpim:history",
	"reactions:read", "reactions:write", "users:read", "users:read.email",
	"files:read", "files:write",
}

var oauthPaidPlans = []string{"std", "plus", "enterprise", "compliance"}

func UseHostedInstall(name string) bool {
	return name == "slack" && config.LoadSlackAppConfig().Enabled()
}

func ConfigureNewConnection(configuration map[string]any) error {
	delete(configuration, oauthSetupKey)
	app := config.LoadSlackAppConfig()
	if !app.Enabled() {
		return nil
	}
	for _, key := range []string{"botToken", "signingSecret"} {
		if value, ok := configuration[key].(string); ok && strings.TrimSpace(value) != "" {
			if app.Marketplace {
				return errors.New("select Connect Slack to create a new integration")
			}
			return nil
		}
	}
	configuration[oauthSetupKey] = true
	return nil
}

func (s *Slack) syncOAuth(ctx core.SyncContext, metadata Metadata) error {
	if metadata.URL != "" || ctx.ActorUserID == "" {
		return nil
	}
	app := config.LoadSlackAppConfig()
	if !app.Enabled() || metadata.OAuthAppID != "" && metadata.OAuthAppID != app.AppID {
		return errors.New("the Slack app for this connection is unavailable")
	}

	settings, _ := ctx.Configuration.(map[string]any)
	returnPath, _ := settings["setupReturnPath"].(string)
	if returnPath == "" {
		returnPath = metadata.OAuthReturnPath
	}
	metadata.OAuthAppID = app.AppID
	metadata.OAuthStateHash = ""
	metadata.OAuthStateExpires = 0
	metadata.OAuthActorID = ctx.ActorUserID
	metadata.OAuthReturnPath = returnPath
	ctx.Integration.SetMetadata(metadata)

	ctx.Integration.NewBrowserAction(core.BrowserAction{
		URL:    strings.TrimRight(ctx.BaseURL, "/") + OAuthStartPath + "?integrationId=" + ctx.Integration.ID().String(),
		Method: http.MethodGet, Description: "Select a Slack workspace and allow access.",
	})
	return nil
}

func OAuthAuthorizeURL(app config.SlackAppConfig, baseURL, teamID, state string) string {
	query := url.Values{
		"client_id": {app.ClientID}, "scope": {strings.Join(requiredOAuthScopes(app.Marketplace), ",")},
		"state": {state}, "redirect_uri": {strings.TrimRight(baseURL, "/") + OAuthCallbackPath},
	}
	if teamID != "" {
		query.Set("team", teamID)
	}
	return "https://slack.com/oauth/v2/authorize?" + query.Encode()
}

func OAuthStateHash(state string) string {
	hash := sha256.Sum256([]byte(state))
	return hex.EncodeToString(hash[:])
}

func OAuthReturnPath(returnPath, organizationID, organizationSlug string) string {
	fallback := "/" + organizationID + "/settings/integrations"
	target, err := url.Parse(returnPath)
	if err != nil || target.IsAbs() || target.Host != "" || strings.Contains(target.Path, "\\") {
		return fallback
	}
	cleaned := path.Clean(target.Path)
	if target.Path == "/slack/install" {
		selected := target.Query().Get("organization")
		if selected == organizationID || organizationSlug != "" && selected == organizationSlug {
			query := url.Values{"organization": {selected}}
			return "/slack/install?" + query.Encode()
		}
	}
	sameOrganization := strings.HasPrefix(cleaned, "/"+organizationID+"/") ||
		organizationSlug != "" && strings.HasPrefix(cleaned, "/"+organizationSlug+"/")
	if !sameOrganization || cleaned != target.Path {
		return fallback
	}
	return target.RequestURI()
}

func requiredOAuthScopes(marketplace bool) []string {
	if marketplace {
		return append(slices.Clone(oauthBotScopes), "team.billing:read")
	}
	return oauthBotScopes
}

type OAuthGrant struct {
	Scope             string `json:"scope"`
	AppID             string `json:"app_id"`
	AccessToken       string `json:"access_token"`
	TokenType         string `json:"token_type"`
	ExpiresIn         int    `json:"expires_in"`
	EnterpriseInstall bool   `json:"is_enterprise_install"`
	Team              struct {
		ID string `json:"id"`
	} `json:"team"`
	BotUserID string `json:"bot_user_id"`
}

func ExchangeOAuthCode(ctx context.Context, transport core.HTTPContext, app config.SlackAppConfig, baseURL, code string) (*OAuthGrant, error) {
	client := Client{ctx: ctx, http: transport}
	var grant OAuthGrant
	err := client.postForm("oauth.v2.access", url.Values{
		"client_id": {app.ClientID}, "client_secret": {app.ClientSecret},
		"redirect_uri": {strings.TrimRight(baseURL, "/") + OAuthCallbackPath}, "code": {code},
	}, &grant)
	if err != nil {
		return nil, err
	}
	if grant.AppID != app.AppID || grant.TokenType != "bot" || grant.AccessToken == "" ||
		grant.EnterpriseInstall || grant.Team.ID == "" || grant.BotUserID == "" {
		return nil, errors.New("Slack did not return a workspace bot installation")
	}
	if grant.ExpiresIn != 0 {
		return nil, errors.New("the Slack app must use a non-expiring bot token")
	}
	grantedScopes := strings.Split(grant.Scope, ",")
	for _, required := range requiredOAuthScopes(app.Marketplace) {
		if !slices.Contains(grantedScopes, required) {
			return nil, errors.New("Slack did not grant all required permissions")
		}
	}
	return &grant, nil
}

func (g *OAuthGrant) Verify(ctx context.Context, transport core.HTTPContext) (*AuthTestResponse, error) {
	client := Client{ctx: ctx, http: transport, botToken: g.AccessToken}
	identity, err := client.AuthTest()
	if err != nil {
		return nil, err
	}
	if identity.TeamID != g.Team.ID || identity.UserID != g.BotUserID {
		return nil, errors.New("Slack returned a different bot or workspace")
	}
	return identity, nil
}

func (g *OAuthGrant) PaidWorkspace(ctx context.Context, transport core.HTTPContext) (bool, error) {
	client := Client{ctx: ctx, http: transport, botToken: g.AccessToken}
	var result struct{ Plan string }
	err := client.postForm("team.billing.info", nil, &result)
	if err != nil {
		return false, err
	}
	if result.Plan != "free" && !slices.Contains(oauthPaidPlans, result.Plan) {
		return false, errors.New("Slack returned an unknown workspace plan")
	}
	return result.Plan != "free", nil
}

func UninstallOAuthApp(ctx context.Context, transport core.HTTPContext, app config.SlackAppConfig, token string) error {
	client := Client{ctx: ctx, http: transport, botToken: token}
	err := client.postForm("apps.uninstall", url.Values{
		"client_id": {app.ClientID}, "client_secret": {app.ClientSecret},
	}, nil)
	var apiError *APIError
	if errors.As(err, &apiError) && apiError.StatusCode == http.StatusUnauthorized {
		return nil
	}
	return err
}

func (c *Client) postForm(method string, form url.Values, result any) error {
	response, err := c.request(http.MethodPost, "https://slack.com/api/"+method,
		strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", c.botToken)
	if err != nil {
		return err
	}
	return decodeAPIResponse(response, result)
}

func oauthToken(integration core.IntegrationContext) ([]byte, error) {
	secrets, err := integration.GetSecrets()
	if err != nil {
		return nil, err
	}
	for _, secret := range secrets {
		if secret.Name == OAuthBotToken {
			return secret.Value, nil
		}
	}
	return nil, nil
}

func OAuthMetadata(value any) Metadata {
	var metadata Metadata
	_ = mapstructure.Decode(value, &metadata)
	return metadata
}
