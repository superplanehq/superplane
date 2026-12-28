package linear

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
)

const (
	OAuthAccessToken  = "accessToken"
	OAuthRefreshToken = "refreshToken"

	// scopeWithAdmin is requested when SuperPlane creates webhooks through the
	// API. Linear allows webhookCreate only for a workspace admin or a token
	// with the admin scope. scopeReadWrite is enough when the Linear OAuth
	// application sends events to SuperPlane's webhook URL.
	scopeWithAdmin = "read,write,admin"
	scopeReadWrite = "read,write"

	// WebhookSecretConfig is the signing secret of a customer Linear OAuth application.
	WebhookSecretConfig = "webhookSecret"

	// tokenRefreshMargin is how much of the access token lifetime is left when
	// it gets refreshed. Linear rotates refresh tokens, so only the most
	// recently issued one keeps working: refreshing on every sync lets two
	// overlapping runs - a scheduled resync racing a manual sync - spend the
	// same refresh token, and the loser would tear down credentials that the
	// winner just renewed. Refreshing only near expiration keeps them apart.
	tokenRefreshMargin = 2 * time.Hour
)

const (
	appSetupDescription = `
- Click **Open Linear** to open the prefilled OAuth application form.
- Once on Linear, click **Create** at the bottom of the form which will take you to the credentials page.
- Copy the **Client ID** and **Client Secret** into the fields below and click **Save**.
`

	appConnectDescription = `Click **Open Linear** to authorize SuperPlane to access your Linear workspace.`
)

func init() {
	registry.RegisterIntegrationWithWebhookHandler("linear", &Linear{}, &LinearWebhookHandler{})
}

type Linear struct{}

type Metadata struct {
	State                *string `json:"linearOAuthState,omitempty" mapstructure:"linearOAuthState"`
	OAuthAccountID       string  `json:"oauthAccountId,omitempty" mapstructure:"oauthAccountId"`
	OAuthSessionID       string  `json:"oauthSessionId,omitempty" mapstructure:"oauthSessionId"`
	User                 *User   `json:"user,omitempty" mapstructure:"user,omitempty"`
	Teams                []Team  `json:"teams" mapstructure:"teams"`
	Organization         string  `json:"organization,omitempty" mapstructure:"organization,omitempty"`
	OrganizationID       string  `json:"organizationId,omitempty" mapstructure:"organizationId,omitempty"`
	URLKey               string  `json:"urlKey,omitempty" mapstructure:"urlKey,omitempty"`
	AccessTokenExpiresAt string  `json:"accessTokenExpiresAt,omitempty" mapstructure:"accessTokenExpiresAt,omitempty"`
	// HostedOAuth is true when this connection uses SuperPlane's Linear OAuth app.
	HostedOAuth bool `json:"hostedOAuth,omitempty" mapstructure:"hostedOAuth,omitempty"`
	// SetupReturnPath is a same-origin path to open after OAuth, such as the intake wizard.
	SetupReturnPath string `json:"setupReturnPath,omitempty" mapstructure:"setupReturnPath,omitempty"`
	// OAuthScopes is the scope list from the last authorize URL.
	// A delivery-mode change uses it to decide when consent must be requested again.
	OAuthScopes string `json:"oauthScopes,omitempty" mapstructure:"oauthScopes,omitempty"`
}

// errNeedsAdminAuthorization tells Sync to stop after asking the user to
// authorize the admin scope. The connection is not ready until that consent exists.
var errNeedsAdminAuthorization = errors.New("linear connection needs admin authorization")

const installationInstructions = `
SuperPlane connects to Linear with OAuth. The person who authorizes the connection must be a member of each private team you want to listen to.

1. Open Linear, then **Settings**, then **Administration**, then **API**.
2. Under **OAuth applications**, click **Create new**.
3. Set the callback URL to the address SuperPlane shows.
4. Set the webhook URL to the SuperPlane address plus ` + "`/api/v1/linear/webhook`" + `.
5. Select **Issues**, **Comments**, and **Issue attachments**.
6. Create the application.
7. Copy the **Client ID** into the **Client ID** field.
8. Copy the **Client Secret** into the **Client Secret** field.
9. Copy the **Webhook signing secret** into the **Webhook signing secret** field.
10. Save the credentials. Click **Open Linear** to authorize the connection.

You can also leave the fields empty and click **Save**. SuperPlane opens Linear's application form with the callback URL and the webhook URL filled in. Copy the **Client ID**, the **Client Secret**, and the **Webhook signing secret** into the fields above, then click **Save** again.

When the webhook signing secret is set, the connection requests the **read** and **write** scopes. Write covers creating and editing issues, comments, attachments, and reactions. When the secret is empty, the connection also requests the **admin** scope so SuperPlane can create a webhook for each trigger. A workspace admin must authorize that connection.

Linear lets only a comment's own author edit it, so **Update Issue Comment** can only change comments that this same connection posted.
`

const hostedInstallationInstructions = `
Click **Connect** to authorize SuperPlane in your Linear workspace. The person who authorizes the connection must be a member of each private team you want to listen to.

The connection requests the **read**, **write**, and **admin** scopes. Write covers creating and editing issues. Admin lets SuperPlane register webhooks.

To use your own OAuth application instead, open the manual setup and paste its **Client ID** and **Client Secret**.
`

const hostedAppWebhookInstructions = `
Click **Connect** to authorize SuperPlane in your Linear workspace. The person who authorizes the connection must be a member of each private team you want to listen to.

The connection requests the **read** and **write** scopes. Write covers creating and editing issues.

On the Linear OAuth application, set the webhook URL to the SuperPlane address plus ` + "`/api/v1/linear/webhook`" + `. Select **Issues**, **Comments**, and **Issue attachments**. Copy the webhook signing secret into ` + "`SUPERPLANE_LINEAR_OAUTH_WEBHOOK_SECRET`" + `.

To use your own OAuth application instead, open the manual setup and paste its **Client ID**, **Client Secret**, and **Webhook signing secret**.
`

func (l *Linear) Name() string {
	return "linear"
}

func (l *Linear) Label() string {
	return "Linear"
}

func (l *Linear) Icon() string {
	return "linear"
}

func (l *Linear) Description() string {
	return "Manage and react to issues in Linear"
}

func (l *Linear) Instructions() string {
	if UseHostedOAuth() {
		if HostedWebhookSecret() != "" {
			return hostedAppWebhookInstructions
		}
		return hostedInstallationInstructions
	}
	return installationInstructions
}

func (l *Linear) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:        "clientId",
			Label:       "Client ID",
			Type:        configuration.FieldTypeString,
			Description: "OAuth Client ID from your Linear application. Leave empty and click Save to start the setup wizard.",
		},
		{
			Name:        "clientSecret",
			Label:       "Client Secret",
			Type:        configuration.FieldTypeString,
			Sensitive:   true,
			Description: "OAuth Client Secret from your Linear application",
		},
		{
			Name:        WebhookSecretConfig,
			Label:       "Webhook signing secret",
			Type:        configuration.FieldTypeString,
			Sensitive:   true,
			Description: "Signing secret from the Linear application webhook. Leave this empty to create webhooks with the admin scope.",
		},
	}
}

func (l *Linear) Actions() []core.Action {
	return []core.Action{
		&CreateIssue{},
		&GetIssue{},
		&UpdateIssue{},
		&AddIssueLabel{},
		&AddIssueComment{},
		&UpdateIssueComment{},
		&CreateAttachment{},
		&DeleteAttachment{},
		&RemoveIssueLabel{},
		&AddReaction{},
	}
}

func (l *Linear) Triggers() []core.Trigger {
	return []core.Trigger{
		&OnIssue{},
		&OnIssueComment{},
		&OnIssueLabel{},
		&OnIssueAttachment{},
	}
}

func (l *Linear) Sync(ctx core.SyncContext) error {
	connected, err := l.PrepareSync(ctx)
	if err != nil || !connected {
		return err
	}
	return l.FinishSync(ctx, l.LoadWorkspaceMetadata(ctx.HTTP, ctx.Integration))
}

// PrepareSync updates authorization and credentials. Commit its writes before loading the workspace.
func (l *Linear) PrepareSync(ctx core.SyncContext) (bool, error) {
	app := resolveOAuthApp(ctx.Integration)
	callbackURL := oauthCallbackURL(ctx.BaseURL, ctx.Integration.ID(), app.Hosted)

	//
	// Without app credentials, guide the user through creating the OAuth app.
	// Linear has no API for this, but its creation form accepts manifest query
	// parameters, so the form opens fully pre-filled. A hosted app skips this
	// step and authorizes SuperPlane's application.
	//
	if !app.configured() {
		ctx.Integration.NewBrowserAction(core.BrowserAction{
			OpenInNewTab: true,
			Description:  appSetupDescription,
			URL:          appCreateURL(ctx.BaseURL, callbackURL),
			Method:       "GET",
		})

		return false, nil
	}

	//
	// With credentials but no access token, ask the user to authorize the app.
	//
	accessToken, _ := findSecret(ctx.Integration, OAuthAccessToken)
	if accessToken == "" {
		return false, l.requestAuthorization(ctx, app, callbackURL)
	}

	if err := l.refreshToken(ctx, app.ClientID, app.ClientSecret); err != nil {
		ctx.Logger.Errorf("Failed to refresh token: %v", err)
		return false, err
	}
	return true, nil
}

// FinishSync applies the workspace lookup result and reconciles webhook delivery.
func (l *Linear) FinishSync(ctx core.SyncContext, lookupErr error) error {
	if lookupErr != nil {
		ctx.Integration.Error(lookupErr.Error())
		return nil
	}

	if err := l.reconcileWebhookDelivery(ctx); err != nil {
		if errors.Is(err, errNeedsAdminAuthorization) {
			return nil
		}
		return err
	}

	ctx.Integration.RemoveBrowserAction()
	ctx.Integration.Ready()
	return nil
}

// appCreateURL pre-fills Linear's OAuth application form via manifest query
// parameters, so the user only clicks Create and copies the credentials.
func appCreateURL(baseURL, callbackURL string) string {
	params := url.Values{}
	params.Set("distribution", "private")
	params.Set("developer.name", "SuperPlane")
	params.Set("oauth.client_name", "SuperPlane")
	params.Set("oauth.client_uri", baseURL)
	params.Set("oauth.redirect_uris", callbackURL)
	params.Set("webhook.enabled", "true")
	params.Set("webhook.url", AppWebhookURL(baseURL))
	for _, resourceType := range appWebhookResourceTypes {
		params.Add("webhook.resourceTypes", resourceType)
	}

	return fmt.Sprintf("%s?%s", AppsNewURL, params.Encode())
}

func (l *Linear) requestAuthorization(ctx core.SyncContext, app oauthApp, callbackURL string) error {
	if ctx.LinearOAuthSession == nil {
		ctx.Integration.Error("Authorize the Linear connection in integration settings.")
		return nil
	}

	metadata := readMetadata(ctx.Integration)
	rememberSetupReturnPath(ctx, &metadata)

	state, err := crypto.Base64String(32)
	if err != nil {
		return fmt.Errorf("failed to generate state: %v", err)
	}
	metadata.State = &state
	metadata.OAuthAccountID = ctx.LinearOAuthSession.AccountID
	metadata.OAuthSessionID = ctx.LinearOAuthSession.SessionID
	metadata.HostedOAuth = app.Hosted
	scopes := OAuthScopes(ctx.Integration)
	metadata.OAuthScopes = scopes
	ctx.Integration.SetMetadata(metadata)

	clientID := app.ClientID

	authorizeURL := fmt.Sprintf(
		"%s?client_id=%s&redirect_uri=%s&response_type=code&scope=%s&state=%s&prompt=consent&actor=user",
		AuthorizeURL,
		url.QueryEscape(clientID),
		url.QueryEscape(callbackURL),
		url.QueryEscape(scopes),
		url.QueryEscape(state),
	)

	ctx.Integration.NewBrowserAction(core.BrowserAction{
		Description: appConnectDescription,
		URL:         authorizeURL,
		Method:      "GET",
	})
	ctx.Integration.Pending()

	return nil
}

// refreshToken exchanges the stored refresh token for a fresh token pair once
// the access token is close to expiring. Linear rotates refresh tokens, so both
// secrets are replaced on success, and cleared only when the access token is
// already unusable, to route the user back to the authorize step.
func (l *Linear) refreshToken(ctx core.SyncContext, clientID, clientSecret string) error {
	refreshToken, _ := findSecret(ctx.Integration, OAuthRefreshToken)
	if refreshToken == "" {
		//
		// Linear access tokens always expire within 24 hours, so an access token
		// without a refresh token is a dead end. Clear it so the next sync sends
		// the user back to the authorize step instead of reporting ready.
		//
		_ = ctx.Integration.SetSecret(OAuthAccessToken, []byte(""))
		return fmt.Errorf("no refresh token stored - re-authorize the integration")
	}

	//
	// Connections authorized before expirations were recorded have no
	// expiration stored, so they refresh on the next sync and record one.
	//
	remaining, known := accessTokenValidity(ctx.Integration)
	if known && remaining > tokenRefreshMargin {
		ctx.Logger.Info("Linear access token is still valid, skipping refresh")
		return ctx.Integration.ScheduleResync(remaining - tokenRefreshMargin)
	}

	ctx.Logger.Info("Refreshing Linear token")
	auth := NewAuth(ctx.HTTP)
	tokenResponse, err := auth.RefreshToken(clientID, clientSecret, refreshToken)
	if err != nil {
		//
		// A refresh also fails when a concurrent sync already rotated the token,
		// and then the stored pair is the fresh one and has to survive. Keep the
		// credentials while the access token still works and retry before it
		// expires, and only give up on them once it cannot be used at all.
		//
		if known && remaining > 0 {
			ctx.Logger.Errorf("Failed to refresh token, retrying before expiration: %v", err)
			return ctx.Integration.ScheduleResync(refreshRetryInterval(remaining))
		}

		_ = ctx.Integration.SetSecret(OAuthAccessToken, []byte(""))
		_ = ctx.Integration.SetSecret(OAuthRefreshToken, []byte(""))
		return fmt.Errorf("failed to refresh token: %v", err)
	}

	if err := storeTokens(ctx.Integration, tokenResponse); err != nil {
		return err
	}

	ctx.Logger.Info("Token refreshed successfully")
	return ctx.Integration.ScheduleResync(tokenResponse.GetExpiration())
}

// accessTokenValidity reports how long the stored access token remains usable.
// The second return is false when no expiration was recorded.
func accessTokenValidity(integration core.IntegrationContext) (time.Duration, bool) {
	metadata := readMetadata(integration)
	if metadata.AccessTokenExpiresAt == "" {
		return 0, false
	}

	expiresAt, err := time.Parse(time.RFC3339, metadata.AccessTokenExpiresAt)
	if err != nil {
		return 0, false
	}

	return time.Until(expiresAt), true
}

// refreshRetryInterval spreads a few retries over what is left of the access
// token lifetime, so a transient token endpoint failure recovers on its own.
func refreshRetryInterval(remaining time.Duration) time.Duration {
	return max(remaining/4, time.Minute)
}

func readMetadata(integration core.IntegrationContext) Metadata {
	metadata := Metadata{}
	_ = mapstructure.Decode(integration.GetMetadata(), &metadata)
	return metadata
}

func storeTokens(integration core.IntegrationContext, tokenResponse *TokenResponse) error {
	if tokenResponse.AccessToken != "" {
		if err := integration.SetSecret(OAuthAccessToken, []byte(tokenResponse.AccessToken)); err != nil {
			return fmt.Errorf("failed to save access token: %v", err)
		}
	}

	if tokenResponse.RefreshToken != "" {
		if err := integration.SetSecret(OAuthRefreshToken, []byte(tokenResponse.RefreshToken)); err != nil {
			return fmt.Errorf("failed to save refresh token: %v", err)
		}
	}

	//
	// The expiration decides when the next sync refreshes, so it is recorded
	// next to the tokens rather than derived from when the sync last ran.
	//
	metadata := readMetadata(integration)
	metadata.AccessTokenExpiresAt = ""
	if expiresAt := tokenResponse.ExpiresAt(); !expiresAt.IsZero() {
		metadata.AccessTokenExpiresAt = expiresAt.Format(time.RFC3339)
	}
	integration.SetMetadata(metadata)

	return nil
}

// LoadWorkspaceMetadata reads the workspace with the stored access token.
func (l *Linear) LoadWorkspaceMetadata(httpClient core.HTTPContext, integration core.IntegrationContext) error {
	client, err := NewClient(httpClient, integration)
	if err != nil {
		return fmt.Errorf("error creating client: %v", err)
	}

	viewer, err := client.GetViewer()
	if err != nil {
		return fmt.Errorf("error verifying Linear credentials: %v", err)
	}

	teams, err := client.ListTeams()
	if err != nil {
		return fmt.Errorf("error listing teams: %v", err)
	}

	//
	// The recorded token expiration carries over, since it drives when the next
	// sync refreshes and is unrelated to the workspace data loaded here.
	//
	previous := readMetadata(integration)
	organizationID := viewer.Organization.ID
	if organizationID == "" {
		organizationID = previous.OrganizationID
	}
	integration.SetMetadata(Metadata{
		User:                 viewer.User,
		Teams:                teams,
		Organization:         viewer.Organization.Name,
		OrganizationID:       organizationID,
		URLKey:               viewer.Organization.URLKey,
		AccessTokenExpiresAt: previous.AccessTokenExpiresAt,
		HostedOAuth:          previous.HostedOAuth,
		SetupReturnPath:      previous.SetupReturnPath,
		OAuthScopes:          previous.OAuthScopes,
	})

	return nil
}

// reconcileWebhookDelivery rebuilds subscriptions when the signing secret
// appears or disappears. API webhooks need the admin scope, so a connection
// authorized with read and write must consent again before those webhooks
// can be created.
func (l *Linear) reconcileWebhookDelivery(ctx core.SyncContext) error {
	wantAppLevel := AppWebhookSigningSecret(ctx.Integration) != ""
	webhooks, err := models.ListIntegrationWebhooks(ctx.DB, ctx.Integration.ID())
	if err != nil {
		return fmt.Errorf("failed to list webhooks: %v", err)
	}

	var mismatched []models.Webhook
	for i := range webhooks {
		webhook := &webhooks[i]
		config := WebhookConfiguration{}
		if err := mapstructure.Decode(webhook.Configuration.Data(), &config); err != nil {
			return fmt.Errorf("failed to decode webhook config: %v", err)
		}

		appLevel := IsAppLevelWebhook(webhook.Metadata.Data())
		if appLevel == wantAppLevel {
			if config.AppLevel == wantAppLevel {
				continue
			}
			config.AppLevel = wantAppLevel
			if err := webhook.UpdateConfiguration(ctx.DB, config); err != nil {
				return fmt.Errorf("failed to update webhook configuration: %v", err)
			}
			continue
		}
		if !webhookCanChangeDeliveryMode(webhook.State) {
			continue
		}
		mismatched = append(mismatched, *webhook)
	}

	if !wantAppLevel && linearNeedsAdminConsent(readMetadata(ctx.Integration).OAuthScopes, len(mismatched) > 0) {
		if err := ctx.Integration.SetSecret(OAuthAccessToken, []byte("")); err != nil {
			return err
		}
		if err := ctx.Integration.SetSecret(OAuthRefreshToken, []byte("")); err != nil {
			return err
		}
		app := resolveOAuthApp(ctx.Integration)
		callbackURL := oauthCallbackURL(ctx.BaseURL, ctx.Integration.ID(), app.Hosted)
		if err := l.requestAuthorization(ctx, app, callbackURL); err != nil {
			return err
		}
		return errNeedsAdminAuthorization
	}

	if len(mismatched) == 0 {
		return nil
	}

	if wantAppLevel {
		if err := deleteLinearWebhooks(ctx, mismatched); err != nil {
			return err
		}
	}

	changed := 0
	for i := range mismatched {
		webhook := &mismatched[i]
		config := WebhookConfiguration{}
		if err := mapstructure.Decode(webhook.Configuration.Data(), &config); err != nil {
			return fmt.Errorf("failed to decode webhook config: %v", err)
		}
		config.AppLevel = wantAppLevel
		updated, err := webhook.Reprovision(ctx.DB, config)
		if err != nil {
			return fmt.Errorf("failed to reprovision webhook: %v", err)
		}
		if updated {
			changed++
		}
	}

	if ctx.Logger != nil && changed > 0 {
		ctx.Logger.Infof("Marked %d Linear webhooks for setup after a delivery mode change", changed)
	}
	return nil
}

func webhookCanChangeDeliveryMode(state string) bool {
	return state == models.WebhookStateReady || state == models.WebhookStateFailed
}

// linearNeedsAdminConsent reports whether API webhooks need a new consent.
// Recorded scopes that omit admin always need consent. Empty scopes are
// unknown, so consent is requested only when an application webhook must
// be converted. Existing connections then stay ready.
func linearNeedsAdminConsent(scopes string, convertingWebhooks bool) bool {
	if scopeIncludesAdmin(scopes) {
		return false
	}
	if strings.TrimSpace(scopes) == "" {
		return convertingWebhooks
	}
	return true
}

func deleteLinearWebhooks(ctx core.SyncContext, webhooks []models.Webhook) error {
	var ids []string
	for i := range webhooks {
		metadata := WebhookMetadata{}
		if err := mapstructure.Decode(webhooks[i].Metadata.Data(), &metadata); err != nil {
			return fmt.Errorf("failed to decode webhook metadata: %v", err)
		}
		ids = append(ids, metadata.webhookIDs()...)
	}
	if len(ids) == 0 {
		return nil
	}

	client, err := NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return fmt.Errorf("failed to create client: %v", err)
	}

	for _, id := range ids {
		if err := client.DeleteWebhook(id); err != nil && !linearWebhookMissing(err) {
			return fmt.Errorf("error deleting webhook: %v", err)
		}
	}
	return nil
}

func linearWebhookMissing(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "not found")
}

func (l *Linear) HandleRequest(ctx core.HTTPRequestContext) {
	l.HandleOAuthCallback(ctx)
}

// HandleOAuthCallback exchanges consent for tokens and queues workspace sync.
// It reports whether the caller should load workspace metadata after commit.
func (l *Linear) HandleOAuthCallback(ctx core.HTTPRequestContext) bool {
	if !strings.HasSuffix(ctx.Request.URL.Path, "/callback") {
		ctx.Response.WriteHeader(http.StatusNotFound)
		return false
	}

	metadata := readMetadata(ctx.Integration)
	app := resolveOAuthApp(ctx.Integration)
	if !app.configured() || metadata.HostedOAuth != app.Hosted {
		ctx.Response.WriteHeader(http.StatusInternalServerError)
		return false
	}

	expectedState := ""
	if metadata.State != nil {
		expectedState = *metadata.State
	}

	settingsURL := fmt.Sprintf("%s/%s/settings/integrations/%s", ctx.BaseURL, ctx.OrganizationID, ctx.Integration.ID())
	redirectURL := callbackRedirectURL(ctx, settingsURL)
	redirectURI := oauthCallbackURL(ctx.BaseURL, ctx.Integration.ID(), metadata.HostedOAuth)

	auth := NewAuth(ctx.HTTP)
	tokenResponse, err := auth.HandleCallback(ctx.Request, app.ClientID, app.ClientSecret, expectedState, redirectURI)
	if err != nil {
		ctx.Logger.Errorf("Callback error: %v", err)
		http.Redirect(ctx.Response, ctx.Request, redirectURL, http.StatusSeeOther)
		return false
	}

	if err := storeTokens(ctx.Integration, tokenResponse); err != nil {
		ctx.Response.WriteHeader(http.StatusInternalServerError)
		return false
	}

	// The worker must be able to finish setup if the browser leaves or the lookup fails.
	if err := ctx.Integration.ScheduleResync(min(time.Minute, tokenResponse.GetExpiration())); err != nil {
		ctx.Response.WriteHeader(http.StatusInternalServerError)
		return false
	}

	ctx.Integration.Pending()
	http.Redirect(ctx.Response, ctx.Request, redirectURL, http.StatusSeeOther)
	return true
}

func findSecret(integration core.IntegrationContext, name string) (string, error) {
	secrets, err := integration.GetSecrets()
	if err != nil {
		return "", err
	}

	for _, secret := range secrets {
		if secret.Name == name {
			return string(secret.Value), nil
		}
	}

	return "", nil
}

func (l *Linear) Cleanup(ctx core.IntegrationCleanupContext) error {
	return nil
}

func (l *Linear) Hooks() []core.Hook {
	return []core.Hook{}
}

func (l *Linear) HandleHook(ctx core.IntegrationHookContext) error {
	return nil
}
