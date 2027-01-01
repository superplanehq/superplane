package zulip

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/registry"
)

const (
	setupInstructions = `
## Setup

1. **Create a Zulip bot**:
   - In Zulip, open **Personal settings → Bots** and add a new bot (or use an existing one).
   - The bot's email address and API key (found in its zuliprc file) let SuperPlane send messages through the Zulip REST API.

2. **Configure the connection**:
   - Paste the bot's email address and API key below.

3. **Enable the Message Received trigger** (optional):
   - In Zulip, add a new bot with **Bot type** set to **Outgoing webhook** and set the **Endpoint URL** to the SuperPlane webhook URL shown after you save this integration.
   - Choose the **JSON** payload format.
   - Copy the bot's **token** from its zuliprc file and paste it into the **Webhook Token** field below. The trigger uses it to authenticate incoming webhook requests.
`
	webhookInstructionsTemplate = `
## Finish Zulip Webhook Setup

1. In Zulip, open **Personal settings → Bots → Add a new bot**.
2. Set **Bot type** to **Outgoing webhook**.
3. Set **Endpoint URL** to:
` + "`%s`" + `
4. Choose the **JSON** payload format and click **Add**.
5. Copy the bot's token from its zuliprc file and paste it into the **Webhook Token** field of this integration.

Messages that mention the bot (or direct messages to it) now trigger workflows that use the **Message Received** trigger.
`
)

func init() {
	registry.RegisterIntegration("zulip", &Zulip{})
}

// Zulip implements the Zulip integration.
type Zulip struct{}

// Metadata stores details of the connected Zulip bot user.
type Metadata struct {
	UserID   int64  `json:"userId,omitempty" mapstructure:"userId,omitempty"`
	Email    string `json:"email,omitempty" mapstructure:"email,omitempty"`
	FullName string `json:"fullName,omitempty" mapstructure:"fullName,omitempty"`
	IsBot    bool   `json:"isBot,omitempty" mapstructure:"isBot,omitempty"`
}

func (z *Zulip) Name() string {
	return "zulip"
}

func (z *Zulip) Label() string {
	return "Zulip"
}

func (z *Zulip) Icon() string {
	return "zulip"
}

func (z *Zulip) Description() string {
	return "Send and receive Zulip messages"
}

func (z *Zulip) Instructions() string {
	return setupInstructions
}

func (z *Zulip) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:        "serverUrl",
			Label:       "Server URL",
			Type:        configuration.FieldTypeString,
			Required:    true,
			Placeholder: "https://acme.zulipchat.com",
			Description: "Your Zulip server URL",
		},
		{
			Name:        "botEmail",
			Label:       "Bot Email",
			Type:        configuration.FieldTypeString,
			Required:    true,
			Description: "Email address of your Zulip bot user",
		},
		{
			Name:        "apiKey",
			Label:       "API Key",
			Type:        configuration.FieldTypeString,
			Required:    true,
			Sensitive:   true,
			Description: "API key of your Zulip bot user (from its zuliprc file)",
		},
		{
			Name:        "webhookToken",
			Label:       "Webhook Token",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Sensitive:   true,
			Description: "Token of your Zulip outgoing webhook bot (from its zuliprc file). Required for the Message Received trigger; SuperPlane uses it to authenticate incoming webhook requests.",
		},
	}
}

func (z *Zulip) Actions() []core.Action {
	return []core.Action{
		&SendMessage{},
	}
}

func (z *Zulip) Triggers() []core.Trigger {
	return []core.Trigger{
		&OnMessageReceived{},
	}
}

// Configuration holds the integration connection settings.
type Configuration struct {
	ServerURL    string `json:"serverUrl" mapstructure:"serverUrl"`
	BotEmail     string `json:"botEmail" mapstructure:"botEmail"`
	APIKey       string `json:"apiKey" mapstructure:"apiKey"`
	WebhookToken string `json:"webhookToken" mapstructure:"webhookToken"`
}

func (z *Zulip) Sync(ctx core.SyncContext) error {
	cfg := Configuration{}
	if err := mapstructure.Decode(ctx.Configuration, &cfg); err != nil {
		return fmt.Errorf("failed to decode configuration: %w", err)
	}

	cfg.ServerURL = strings.TrimSpace(cfg.ServerURL)
	cfg.BotEmail = strings.TrimSpace(cfg.BotEmail)
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)

	if cfg.ServerURL == "" {
		return errors.New("serverUrl is required")
	}
	if cfg.BotEmail == "" {
		return errors.New("botEmail is required")
	}
	if cfg.APIKey == "" {
		return errors.New("apiKey is required")
	}

	parsed, err := url.Parse(cfg.ServerURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return errors.New("serverUrl must be a valid http(s) URL, e.g. https://acme.zulipchat.com")
	}

	client, err := NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return err
	}

	user, err := client.GetOwnUser()
	if err != nil {
		return fmt.Errorf("failed to verify Zulip credentials: %w", err)
	}

	ctx.Integration.SetMetadata(Metadata{
		UserID:   user.UserID,
		Email:    user.Email,
		FullName: user.FullName,
		IsBot:    user.IsBot,
	})

	if ctx.WebhooksBaseURL != "" {
		webhookURL := fmt.Sprintf("%s/api/v1/integrations/%s/events", strings.TrimSuffix(ctx.WebhooksBaseURL, "/"), ctx.Integration.ID())
		ctx.Integration.NewBrowserAction(core.BrowserAction{
			OpenInNewTab: true,
			Description:  fmt.Sprintf(webhookInstructionsTemplate, webhookURL),
			URL:          "https://zulip.com/help/outgoing-webhooks",
			Method:       http.MethodGet,
		})
	}

	ctx.Integration.Ready()
	return nil
}

func (z *Zulip) Cleanup(ctx core.IntegrationCleanupContext) error {
	return nil
}

func (z *Zulip) HandleRequest(ctx core.HTTPRequestContext) {
	if ctx.Request.Method != http.MethodPost {
		ctx.Response.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(ctx.Response, ctx.Request.Body, config.MaxWebhookPayloadSize))
	if err != nil {
		ctx.Logger.Errorf("error reading request body: %v", err)
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			ctx.Response.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		ctx.Response.WriteHeader(http.StatusBadRequest)
		return
	}

	payload := ZulipWebhookPayload{}
	if err := json.Unmarshal(body, &payload); err != nil {
		ctx.Logger.Errorf("error parsing webhook payload: %v", err)
		ctx.Response.WriteHeader(http.StatusBadRequest)
		return
	}

	webhookToken := ""
	if value, err := ctx.Integration.GetConfig("webhookToken"); err == nil {
		webhookToken = strings.TrimSpace(string(value))
	}

	if webhookToken == "" {
		ctx.Logger.Errorf("zulip webhook token is not configured; set it in the integration settings to accept webhook requests")
		ctx.Response.WriteHeader(http.StatusForbidden)
		return
	}

	if subtle.ConstantTimeCompare([]byte(payload.Token), []byte(webhookToken)) != 1 {
		ctx.Logger.Errorf("zulip webhook token mismatch")
		ctx.Response.WriteHeader(http.StatusForbidden)
		return
	}

	events := extractMessageEvents(payload)
	if len(events) == 0 {
		writeWebhookResponse(ctx.Response)
		return
	}

	subscriptions, err := ctx.Integration.ListSubscriptions()
	if err != nil {
		ctx.Logger.Errorf("error listing subscriptions: %v", err)
		ctx.Response.WriteHeader(http.StatusInternalServerError)
		return
	}

	for _, event := range events {
		for _, subscription := range subscriptions {
			if err := subscription.SendMessage(event); err != nil {
				ctx.Logger.Errorf("error sending message to subscription: %v", err)
			}
		}
	}

	writeWebhookResponse(ctx.Response)
}

// writeWebhookResponse answers the Zulip outgoing webhook with the documented
// "no reply" payload so Zulip does not treat the delivery as failed.
func writeWebhookResponse(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"response_not_required": true}`))
}

func (z *Zulip) ListResources(resourceType string, ctx core.ListResourcesContext) ([]core.IntegrationResource, error) {
	return []core.IntegrationResource{}, nil
}

func (z *Zulip) Hooks() []core.Hook {
	return []core.Hook{}
}

func (z *Zulip) HandleHook(ctx core.IntegrationHookContext) error {
	return nil
}
