package slack

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
)

const (
	appBootstrapDescription = `
To set up the Slack app:
1. Select **Open Slack** to open the prefilled app manifest in a new tab.
2. Select a workspace and click **Next**. Review the manifest and click **Create**.
3. In **Basic Information**, copy the **Signing Secret**.
4. In **OAuth & Permissions**, click **Install to Workspace** and authorize the app.
5. In **OAuth & Permissions**, copy the **Bot User OAuth Token**.
6. Return to SuperPlane. Enter the **Bot Token** and **Signing Secret**, then save.
`
)

const oauthInstructions = `
In [SuperPlane](https://app.superplane.com), sign in and open your
organization's **Integrations** page.

1. Select **Connect Slack**.
2. In Slack, select your workspace and click **Allow**.

Slack can ask a workspace admin to approve the app. The SuperPlane Marketplace
app requires a paid Slack workspace.

### Manual setup

If your SuperPlane instance has no OAuth app, use the manual setup below.
`

func init() {
	registry.RegisterIntegration("slack", &Slack{})
}

type Slack struct{}

var errListSlackSubscriptions = errors.New("could not list Slack event subscriptions")

type Metadata struct {
	URL    string `mapstructure:"url" json:"url"`
	TeamID string `mapstructure:"team_id" json:"team_id,omitempty"`
	Team   string `mapstructure:"team" json:"team"`
	UserID string `mapstructure:"user_id" json:"user_id"`
	User   string `mapstructure:"user" json:"user"`
	BotID  string `mapstructure:"bot_id" json:"bot_id"`

	OAuthInstalledAt  int64  `mapstructure:"oauthInstalledAt" json:"oauthInstalledAt,omitempty"`
	OAuthAppID        string `mapstructure:"oauthAppId" json:"oauthAppId,omitempty"`
	OAuthActorID      string `mapstructure:"oauthActorId" json:"oauthActorId,omitempty"`
	OAuthReturnPath   string `mapstructure:"oauthReturnPath" json:"oauthReturnPath,omitempty"`
	OAuthStateHash    string `mapstructure:"oauthStateHash" json:"oauthStateHash,omitempty"`
	OAuthStateExpires int64  `mapstructure:"oauthStateExpires" json:"oauthStateExpires,omitempty"`
}

func (s *Slack) Name() string {
	return "slack"
}

func (s *Slack) Label() string {
	return "Slack"
}

func (s *Slack) Icon() string {
	return "slack"
}

func (s *Slack) Description() string {
	return "Send and react to Slack messages and interactions"
}

func (s *Slack) Instructions() string {
	return oauthInstructions + appBootstrapDescription + `
### Create Factory tasks from Slack mentions

1. Connect Slack and invite the Slack app to the channel.
2. In the Factory, open **Backlog → Add intake → Slack mentions**. Select the Slack connection and channel.
3. Mention the app in a channel message or in a reply to an existing report.

The Slack app adds 👀 to the message or reply to confirm receipt. Task intake continues if Slack cannot add the reaction.
If the Slack app does not have the reactions:write bot scope, add it and reinstall the app in Slack.

SuperPlane creates one task per thread. The task links to the thread and includes the original message when Slack allows access. Anyone who can post in the channel can create a task. Use Backlog automations to reply in Slack.
`
}

func (s *Slack) Configuration() []configuration.Field {
	//
	// Both fields are not required, because they will only be filled in after the app is created.
	//
	return []configuration.Field{
		{
			Name:        "botToken",
			Label:       "Bot Token",
			Type:        configuration.FieldTypeString,
			Description: "The bot token for the Slack app",
			Sensitive:   true,
			Required:    false,
		},
		{
			Name:        "signingSecret",
			Label:       "Signing Secret",
			Type:        configuration.FieldTypeString,
			Description: "The signing secret for the Slack app",
			Sensitive:   true,
			Required:    false,
		},
	}
}

func (s *Slack) Actions() []core.Action {
	return []core.Action{
		&SendTextMessage{},
		&WaitForButtonClick{},
		&PrepareMention{},
	}
}

func (s *Slack) Triggers() []core.Trigger {
	return []core.Trigger{
		&OnAppMention{},
	}
}

func (s *Slack) Cleanup(ctx core.IntegrationCleanupContext) error {
	metadata := OAuthMetadata(ctx.Integration.GetMetadata())
	if metadata.OAuthAppID == "" {
		return nil
	}
	token, err := oauthToken(ctx.Integration)
	if err != nil || len(token) == 0 {
		return err
	}
	app := config.LoadSlackAppConfig()
	if app.AppID != metadata.OAuthAppID || app.ClientSecret == "" {
		return fmt.Errorf("Slack app credentials are unavailable for uninstall")
	}
	requestCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return UninstallOAuthApp(requestCtx, ctx.HTTP, app, string(token))
}

func (s *Slack) Sync(ctx core.SyncContext) error {
	metadata := Metadata{}
	err := mapstructure.Decode(ctx.Integration.GetMetadata(), &metadata)
	if err != nil {
		return fmt.Errorf("failed to decode metadata: %v", err)
	}

	settings, _ := ctx.Configuration.(map[string]any)
	if useOAuth, _ := settings[oauthSetupKey].(bool); metadata.OAuthAppID != "" || useOAuth {
		return s.syncOAuth(ctx, metadata)
	}

	//
	// If metadata is already set, nothing to do.
	//
	if metadata.URL != "" {
		return nil
	}

	botToken, _ := ctx.Integration.GetConfig("botToken")
	signingSecret, _ := ctx.Integration.GetConfig("signingSecret")

	//
	// If tokens are configured, verify if the auth is working,
	// by using the bot token to send a message to the channel.
	//
	if botToken != nil && signingSecret != nil {
		client, err := NewClient(context.Background(), ctx.Integration, ctx.HTTP)
		if err != nil {
			return err
		}

		result, err := client.AuthTest()
		if err != nil {
			return fmt.Errorf("error verifying slack auth: %v", err)
		}

		ctx.Integration.SetMetadata(Metadata{
			URL:    result.URL,
			TeamID: result.TeamID,
			Team:   result.Team,
			UserID: result.UserID,
			User:   result.User,
			BotID:  result.BotID,
		})

		ctx.Integration.RemoveBrowserAction()
		ctx.Integration.Ready()
		return nil
	}

	return s.createAppCreationPrompt(ctx)
}

func (s *Slack) createAppCreationPrompt(ctx core.SyncContext) error {
	manifestJSON, err := s.appManifest(ctx)
	if err != nil {
		return fmt.Errorf("failed to create manifest: %v", err)
	}

	encodedManifest := url.QueryEscape(string(manifestJSON))
	manifestURL := fmt.Sprintf("https://api.slack.com/apps?new_app=1&manifest_json=%s", encodedManifest)

	ctx.Integration.NewBrowserAction(core.BrowserAction{
		OpenInNewTab: true,
		Description:  appBootstrapDescription,
		URL:          manifestURL,
		Method:       "GET",
	})
	return nil
}

func (s *Slack) appManifest(ctx core.SyncContext) ([]byte, error) {
	appURL := ctx.WebhooksBaseURL
	if appURL == "" {
		appURL = ctx.BaseURL
	}

	//
	// TODO: a few other options to consider here:
	// features.app_home.*
	// settings.interactivity.optionsLoadURL
	// Verify if we want incoming webhooks and if it's possible to include that in the manifest here.
	//

	// "token_rotation_enabled": true

	manifest := map[string]any{
		"_metadata": map[string]int{
			"major_version": 1,
			"minor_version": 2,
		},
		"display_information": map[string]string{
			"name":             "SuperPlane Integration",
			"description":      "Integration with SuperPlane",
			"background_color": "#2E2D2D",
		},
		"features": map[string]any{
			"bot_user": map[string]any{
				"display_name":  "SuperPlane Bot",
				"always_online": false,
			},
			"app_home": map[string]any{
				"home_tab_enabled":               false,
				"messages_tab_enabled":           true,
				"messages_tab_read_only_enabled": true,
			},
		},
		"oauth_config": map[string]any{
			"scopes": map[string]any{
				"bot": []string{
					"app_mentions:read",
					"chat:write",
					"chat:write.public",
					"channels:history",
					"groups:history",
					"im:history",
					"mpim:history",
					"reactions:write",
					"reactions:read",
					"usergroups:write",
					"usergroups:read",
					"channels:manage",
					"groups:write",
					"channels:read",
					"groups:read",
					"users:read",
					"users:read.email",
					"im:read",
					"mpim:read",
					"files:read",
					"files:write",
				},
			},
		},
		"settings": map[string]any{
			"event_subscriptions": map[string]any{
				"request_url": fmt.Sprintf("%s/api/v1/integrations/%s/events", appURL, ctx.Integration.ID().String()),
				"bot_events": []string{
					"app_mention",
					"reaction_added",
					"reaction_removed",
					"message.channels",
					"message.groups",
					"message.im",
					"message.mpim",
				},
			},
			"interactivity": map[string]any{
				"is_enabled":  true,
				"request_url": fmt.Sprintf("%s/api/v1/integrations/%s/interactions", appURL, ctx.Integration.ID().String()),
			},
			"org_deploy_enabled":  false,
			"socket_mode_enabled": false,
		},
	}

	return json.Marshal(manifest)
}

func (s *Slack) HandleRequest(ctx core.HTTPRequestContext) {
	if OAuthMetadata(ctx.Integration.GetMetadata()).OAuthAppID != "" {
		ctx.Response.WriteHeader(http.StatusNotFound)
		return
	}
	body, err := s.readAndVerify(ctx)
	if err != nil {
		ctx.Logger.Errorf("error verifying slack request: %v", err)
		ctx.Response.WriteHeader(400)
		return
	}

	if strings.HasSuffix(ctx.Request.URL.Path, "/events") {
		s.handleEvent(ctx, body)
		return
	}

	if strings.HasSuffix(ctx.Request.URL.Path, "/interactions") {
		s.handleInteractivity(ctx, body)
		return
	}

	ctx.Logger.Warnf("unknown path: %s", ctx.Request.URL.Path)
	ctx.Response.WriteHeader(http.StatusNotFound)
}

type EventPayload struct {
	Type      string         `json:"type"`
	Event     map[string]any `json:"event"`
	Challenge string         `json:"challenge"`
}

func (s *Slack) handleEvent(ctx core.HTTPRequestContext, body []byte) {
	payload := EventPayload{}
	err := json.Unmarshal(body, &payload)
	if err != nil {
		ctx.Logger.Errorf("error unmarshaling event payload: %v", err)
		ctx.Response.WriteHeader(400)
		return
	}

	if payload.Type == "url_verification" {
		s.handleChallenge(ctx, payload)
		return
	}

	if payload.Type != "event_callback" {
		ctx.Logger.Warnf("ignoring event type: %s", payload.Type)
		return
	}

	eventType, event, err := s.parseEventCallback(payload)
	if err != nil {
		ctx.Logger.Errorf("error parsing event callback: %v", err)
		ctx.Response.WriteHeader(400)
		return
	}

	if err := s.DispatchEvent(ctx, eventType, event); err != nil {
		ctx.Logger.Errorf("error sending Slack event: %v", err)
		if errors.Is(err, errListSlackSubscriptions) {
			ctx.Response.WriteHeader(http.StatusInternalServerError)
		}
	}
}

// DispatchEvent sends an authenticated event to the integration's subscriptions.
func (s *Slack) DispatchEvent(ctx core.HTTPRequestContext, eventType string, event any) error {
	subscriptions, err := ctx.Integration.ListSubscriptions()
	if err != nil {
		return fmt.Errorf("%w: %w", errListSlackSubscriptions, err)
	}
	var deliveryErrors []error
	for _, subscription := range subscriptions {
		if s.subscriptionApplies(ctx, subscription, eventType) {
			deliveryErrors = append(deliveryErrors, subscription.SendMessage(event))
		}
	}
	return errors.Join(deliveryErrors...)
}

func (s *Slack) handleChallenge(ctx core.HTTPRequestContext, payload EventPayload) {
	if payload.Challenge == "" {
		ctx.Logger.Errorf("missing challenge in event payload")
		ctx.Response.WriteHeader(http.StatusBadRequest)
		return
	}

	challenge := payload.Challenge
	_, err := ctx.Response.Write([]byte(challenge))
	if err != nil {
		ctx.Logger.Errorf("error writing challenge: %v", err)
		return
	}
}

type InteractionPayload struct {
	Type        string              `json:"type"`
	User        map[string]any      `json:"user"`
	Container   map[string]any      `json:"container"`
	Actions     []InteractionAction `json:"actions"`
	ResponseURL string              `json:"response_url"`
	Message     map[string]any      `json:"message"`
	Channel     map[string]any      `json:"channel"`
	State       map[string]any      `json:"state"`
	Token       string              `json:"token"`
	APIAppID    string              `json:"api_app_id"`
	Team        map[string]any      `json:"team"`
}

type InteractionAction struct {
	Type     string         `json:"type"`
	ActionID string         `json:"action_id"`
	Value    string         `json:"value"`
	Text     map[string]any `json:"text"`
}

func (s *Slack) handleInteractivity(ctx core.HTTPRequestContext, body []byte) {
	payload, err := DecodeInteraction(body)
	if err != nil {
		ctx.Logger.Errorf("invalid Slack interaction: %v", err)
		ctx.Response.WriteHeader(http.StatusBadRequest)
		return
	}
	s.DispatchInteraction(ctx, payload)
}

func DecodeInteraction(body []byte) (InteractionPayload, error) {
	var payload InteractionPayload
	values, err := url.ParseQuery(string(body))
	if err != nil {
		return payload, err
	}
	err = json.Unmarshal([]byte(values.Get("payload")), &payload)
	return payload, err
}

func (s *Slack) DispatchInteraction(ctx core.HTTPRequestContext, payload InteractionPayload) {
	if payload.Type != "block_actions" {
		ctx.Logger.Infof("ignoring interaction type: %s", payload.Type)
		ctx.Response.WriteHeader(http.StatusOK)
		return
	}

	if len(payload.Actions) == 0 {
		ctx.Logger.Errorf("no actions in payload")
		ctx.Response.WriteHeader(http.StatusBadRequest)
		return
	}

	action := payload.Actions[0]
	if action.Type != "button" {
		ctx.Logger.Infof("ignoring action type: %s", action.Type)
		ctx.Response.WriteHeader(http.StatusOK)
		return
	}

	messageTS, ok := payload.Container["message_ts"].(string)
	if !ok {
		ctx.Logger.Errorf("message_ts not found in container")
		ctx.Response.WriteHeader(http.StatusBadRequest)
		return
	}

	channelID, ok := payload.Channel["id"].(string)
	if !ok {
		ctx.Logger.Errorf("channel id not found in payload")
		ctx.Response.WriteHeader(http.StatusBadRequest)
		return
	}
	if strings.HasPrefix(action.ActionID, buttonPrefix) {
		user, _ := payload.User["id"].(string)
		click := buttonClick{Channel: channelID, TS: messageTS, Value: action.Value, User: user, At: time.Now().UTC().Format(time.RFC3339Nano)}
		if err := completeRunnerInteraction(ctx, action, click); err != nil {
			ctx.Logger.Error("could not save Slack interaction result")
			ctx.Response.WriteHeader(http.StatusInternalServerError)
			return
		}
		ctx.Response.WriteHeader(http.StatusOK)
		return
	}

	subscription, err := ctx.Integration.FindSubscription(func(sub core.IntegrationSubscriptionContext) bool {
		config, ok := sub.Configuration().(map[string]any)
		if !ok {
			return false
		}

		subscriptionType, ok := config["type"].(string)
		if !ok {
			return false
		}
		subscriptionMessageTS, ok := config["message_ts"].(string)
		if !ok {
			return false
		}
		subscriptionChannelID, ok := config["channel_id"].(string)
		if !ok {
			return false
		}

		return subscriptionType == "button_click" &&
			subscriptionMessageTS == messageTS &&
			subscriptionChannelID == channelID
	})
	if err != nil {
		ctx.Logger.Errorf("error finding subscription: %v", err)
		ctx.Response.WriteHeader(http.StatusInternalServerError)
		return
	}

	if subscription == nil {
		ctx.Logger.Warnf("no subscription found for message_ts %s", messageTS)
		ctx.Response.WriteHeader(http.StatusOK)
		return
	}

	config := subscription.Configuration()
	configMap, ok := config.(map[string]any)
	if !ok {
		ctx.Logger.Errorf("invalid subscription configuration")
		ctx.Response.WriteHeader(http.StatusInternalServerError)
		return
	}

	executionIDStr, ok := configMap["execution_id"].(string)
	if !ok {
		ctx.Logger.Errorf("execution_id not found in subscription configuration")
		ctx.Response.WriteHeader(http.StatusInternalServerError)
		return
	}

	executionID, err := uuid.Parse(executionIDStr)
	if err != nil {
		ctx.Logger.Errorf("invalid execution_id in subscription: %v", err)
		ctx.Response.WriteHeader(http.StatusInternalServerError)
		return
	}

	clickedBy := map[string]any{}
	if userID, ok := payload.User["id"].(string); ok && userID != "" {
		clickedBy["id"] = userID
	}
	if username, ok := payload.User["username"].(string); ok && username != "" {
		clickedBy["username"] = username
	}
	if name, ok := payload.User["name"].(string); ok && name != "" {
		clickedBy["name"] = name
	}
	if realName, ok := payload.User["real_name"].(string); ok && realName != "" {
		clickedBy["real_name"] = realName
	}

	err = s.createButtonClickAction(executionID, action.Value, clickedBy)
	if err != nil {
		ctx.Logger.Errorf("error creating button click action: %v", err)
		ctx.Response.WriteHeader(http.StatusInternalServerError)
		return
	}

	ctx.Response.WriteHeader(http.StatusOK)
}

func (s *Slack) createButtonClickAction(executionID uuid.UUID, buttonValue string, clickedBy map[string]any) error {
	var execution models.CanvasNodeExecution
	err := database.Conn().Where("id = ?", executionID).First(&execution).Error
	if err != nil {
		return fmt.Errorf("failed to find execution: %w", err)
	}

	parameters := map[string]any{
		"value": buttonValue,
	}
	if len(clickedBy) > 0 {
		parameters["clicked_by"] = clickedBy
	}

	runAt := time.Now()
	return execution.CreateRequest(database.Conn(), models.NodeRequestTypeInvokeAction, models.NodeExecutionRequestSpec{
		InvokeAction: &models.InvokeAction{
			ActionName: ActionButtonClick,
			Parameters: parameters,
		},
	}, &runAt)
}

func (s *Slack) parseEventCallback(eventPayload EventPayload) (string, any, error) {
	t, ok := eventPayload.Event["type"]
	if !ok {
		return "", nil, fmt.Errorf("type not found in event")
	}

	eventType, ok := t.(string)
	if !ok {
		return "", nil, fmt.Errorf("type is of type %T: %v", t, t)
	}

	return eventType, eventPayload.Event, nil
}

type SubscriptionConfiguration struct {
	EventTypes []string `json:"eventTypes"`
}

func (s *Slack) subscriptionApplies(ctx core.HTTPRequestContext, subscription core.IntegrationSubscriptionContext, eventType string) bool {
	c := SubscriptionConfiguration{}
	err := mapstructure.Decode(subscription.Configuration(), &c)
	if err != nil {
		ctx.Logger.Errorf("error decoding subscription configuration: %v", err)
		return false
	}

	return slices.ContainsFunc(c.EventTypes, func(t string) bool {
		return t == eventType
	})
}

func (s *Slack) readAndVerify(ctx core.HTTPRequestContext) ([]byte, error) {
	signingSecret, err := ctx.Integration.GetConfig("signingSecret")
	if err != nil {
		return nil, fmt.Errorf("error finding signing secret: %v", err)
	}

	if signingSecret == nil {
		return nil, fmt.Errorf("signing secret not configured")
	}

	body, err := io.ReadAll(http.MaxBytesReader(ctx.Response, ctx.Request.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("error reading request body: %v", err)
	}

	if err := VerifyRequestSignature(ctx.Request.Header, body, signingSecret); err != nil {
		return nil, err
	}
	return body, nil
}

func VerifyRequestSignature(headers http.Header, body, signingSecret []byte) error {
	if len(signingSecret) == 0 {
		return fmt.Errorf("signing secret not configured")
	}
	timestampHeader := headers.Get("X-Slack-Request-Timestamp")
	if timestampHeader == "" {
		return fmt.Errorf("missing X-Slack-Request-Timestamp header")
	}

	signatureHeader := headers.Get("X-Slack-Signature")
	if signatureHeader == "" {
		return fmt.Errorf("missing X-Slack-Signature header")
	}

	timestamp, err := strconv.ParseInt(timestampHeader, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid timestamp format: %v", err)
	}

	// Validate timestamp to prevent replay attacks (within 5 minutes)
	requestTime := time.Unix(timestamp, 0)
	timeDiff := time.Since(requestTime)
	if timeDiff < 0 {
		timeDiff = -timeDiff
	}
	if timeDiff > 5*time.Minute {
		return fmt.Errorf("request timestamp too old: %v", timeDiff)
	}

	// Create the signature base string: v0:{timestamp}:{body}
	sigBaseString := fmt.Sprintf("v0:%s:%s", timestampHeader, string(body))

	// Compute HMAC-SHA256
	h := hmac.New(sha256.New, signingSecret)
	h.Write([]byte(sigBaseString))
	computedSignature := fmt.Sprintf("v0=%s", hex.EncodeToString(h.Sum(nil)))

	// Compare signatures using constant-time comparison
	if !hmac.Equal([]byte(computedSignature), []byte(signatureHeader)) {
		return fmt.Errorf("invalid signature")
	}

	return nil
}

func (s *Slack) Hooks() []core.Hook {
	return []core.Hook{}
}

func (s *Slack) HandleHook(ctx core.IntegrationHookContext) error {
	return nil
}
