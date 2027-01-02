package telegram

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/registry"
)

const (
	// WebhookSecretName is the name of the stored secret used to authenticate
	// incoming Telegram webhook deliveries.
	WebhookSecretName = "webhookToken"
	// WebhookHeaderName is the header Telegram sets to the configured
	// secret_token on every webhook delivery.
	WebhookHeaderName = "X-Telegram-Bot-Api-Secret-Token"
)

func init() {
	registry.RegisterIntegration("telegram", &Telegram{})
}

// Telegram implements the Telegram integration.
type Telegram struct{}

// Metadata stores details of the connected Telegram bot.
type Metadata struct {
	BotID     int64  `json:"botId,omitempty" mapstructure:"botId,omitempty"`
	Username  string `json:"username,omitempty" mapstructure:"username,omitempty"`
	FirstName string `json:"firstName,omitempty" mapstructure:"firstName,omitempty"`
}

func (t *Telegram) Name() string {
	return "telegram"
}

func (t *Telegram) Label() string {
	return "Telegram"
}

func (t *Telegram) Icon() string {
	return "telegram"
}

func (t *Telegram) Description() string {
	return "Send messages and react to events via Telegram bots"
}

func (t *Telegram) Instructions() string {
	return `
## Setup

1. **Create a Telegram bot**:
   - In Telegram, open @BotFather and send /newbot. Follow the prompts to choose a name and a username.
   - Copy the bot token BotFather gives you into the field below.

2. **Receive messages in groups** (optional):
   - By default bots only see commands and mentions in groups. To receive all messages, send /setprivacy to @BotFather, select your bot, and choose Disable.
   - If the bot was already in a group before disabling privacy mode, remove it and add it again for the change to take effect.

3. **Find the target chat ID**:
   - For a user, message @userinfobot (or any bot that reports chat IDs).
   - For a group, add the bot to the group and forward a message to @userinfobot, or use getChat.
   - Channel posts use the channel's numeric ID, often prefixed with -100.

The integration registers its webhook automatically when you save it; Telegram then delivers message updates to SuperPlane.
`
}

func (t *Telegram) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:        "botToken",
			Label:       "Bot Token",
			Type:        configuration.FieldTypeString,
			Required:    true,
			Sensitive:   true,
			Placeholder: "123456789:AAExampleTokenFromBotFather",
			Description: "Telegram bot token from @BotFather",
		},
	}
}

func (t *Telegram) Actions() []core.Action {
	return []core.Action{
		&SendMessage{},
	}
}

func (t *Telegram) Triggers() []core.Trigger {
	return []core.Trigger{
		&OnMessageReceived{},
	}
}

// Configuration holds the integration connection settings.
type Configuration struct {
	BotToken string `json:"botToken" mapstructure:"botToken"`
}

func (t *Telegram) Sync(ctx core.SyncContext) error {
	cfg := Configuration{}
	if err := mapstructure.Decode(ctx.Configuration, &cfg); err != nil {
		return fmt.Errorf("failed to decode configuration: %w", err)
	}

	cfg.BotToken = strings.TrimSpace(cfg.BotToken)
	if cfg.BotToken == "" {
		return errors.New("botToken is required")
	}

	client, err := NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return err
	}

	bot, err := client.GetMe()
	if err != nil {
		return fmt.Errorf("failed to verify Telegram bot token: %w", err)
	}

	ctx.Integration.SetMetadata(Metadata{
		BotID:     bot.ID,
		Username:  bot.Username,
		FirstName: bot.FirstName,
	})

	webhookToken, err := ensureWebhookToken(ctx.Integration)
	if err != nil {
		return err
	}

	baseURL := strings.TrimSuffix(ctx.BaseURL, "/")
	if ctx.WebhooksBaseURL != "" {
		baseURL = strings.TrimSuffix(ctx.WebhooksBaseURL, "/")
	}
	webhookURL := fmt.Sprintf("%s/api/v1/integrations/%s/events", baseURL, ctx.Integration.ID())

	if err := client.SetWebhook(webhookURL, webhookToken); err != nil {
		return fmt.Errorf("failed to configure Telegram webhook: %w", err)
	}

	ctx.Integration.Ready()
	return nil
}

func (t *Telegram) HandleRequest(ctx core.HTTPRequestContext) {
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

	expectedToken, err := webhookToken(ctx.Integration)
	if err != nil {
		ctx.Logger.Errorf("error reading webhook token: %v", err)
		ctx.Response.WriteHeader(http.StatusInternalServerError)
		return
	}

	receivedToken := strings.TrimSpace(ctx.Request.Header.Get(WebhookHeaderName))
	if expectedToken == "" {
		ctx.Logger.Errorf("telegram webhook token is not configured; re-save the integration to register the webhook")
		ctx.Response.WriteHeader(http.StatusForbidden)
		return
	}

	if subtle.ConstantTimeCompare([]byte(receivedToken), []byte(expectedToken)) != 1 {
		ctx.Logger.Errorf("telegram webhook token mismatch")
		ctx.Response.WriteHeader(http.StatusForbidden)
		return
	}

	update := Update{}
	if err := json.Unmarshal(body, &update); err != nil {
		ctx.Logger.Errorf("error parsing webhook payload: %v", err)
		ctx.Response.WriteHeader(http.StatusBadRequest)
		return
	}

	// Telegram delivers many update kinds (edited messages, callbacks, channel
	// posts, ...); this integration only reacts to plain messages.
	if update.Message == nil {
		ctx.Response.WriteHeader(http.StatusOK)
		return
	}

	subscriptions, err := ctx.Integration.ListSubscriptions()
	if err != nil {
		ctx.Logger.Errorf("error listing subscriptions: %v", err)
		ctx.Response.WriteHeader(http.StatusInternalServerError)
		return
	}

	event := extractMessageEvent(*update.Message)
	for _, subscription := range subscriptions {
		if err := subscription.SendMessage(event); err != nil {
			ctx.Logger.Errorf("error sending message to subscription: %v", err)
		}
	}

	ctx.Response.WriteHeader(http.StatusOK)
}

// extractMessageEvent converts a Telegram message into the event payload
// emitted by the Message Received trigger.
func extractMessageEvent(message TelegramMessage) map[string]any {
	event := map[string]any{
		"messageId": message.MessageID,
		"chatId":    message.Chat.ID,
		"chatType":  message.Chat.Type,
		"chatTitle": message.Chat.Title,
		"text":      message.Text,
		"timestamp": message.Date,
	}

	if message.From != nil {
		event["senderId"] = message.From.ID
		event["senderFirstName"] = message.From.FirstName
		event["senderUsername"] = message.From.Username
	}

	return event
}

func (t *Telegram) Cleanup(ctx core.IntegrationCleanupContext) error {
	return nil
}

func (t *Telegram) ListResources(resourceType string, ctx core.ListResourcesContext) ([]core.IntegrationResource, error) {
	return []core.IntegrationResource{}, nil
}

func (t *Telegram) Hooks() []core.Hook {
	return []core.Hook{}
}

func (t *Telegram) HandleHook(ctx core.IntegrationHookContext) error {
	return nil
}

// Update is a Telegram Bot API update object.
type Update struct {
	UpdateID int64            `json:"update_id"`
	Message  *TelegramMessage `json:"message,omitempty"`
}

// webhookToken returns the stored webhook secret, or an empty string when the
// integration has not registered one yet.
func webhookToken(integration core.IntegrationContext) (string, error) {
	secrets, err := integration.GetSecrets()
	if err != nil {
		return "", err
	}

	for _, secret := range secrets {
		if secret.Name == WebhookSecretName {
			return strings.TrimSpace(string(secret.Value)), nil
		}
	}

	return "", nil
}

// ensureWebhookToken returns the integration's webhook secret, generating and
// storing one on first use. Telegram echoes it back in the
// X-Telegram-Bot-Api-Secret-Token header, which authenticates deliveries.
func ensureWebhookToken(integration core.IntegrationContext) (string, error) {
	token, err := webhookToken(integration)
	if err != nil {
		return "", err
	}
	if token != "" {
		return token, nil
	}

	token, err = crypto.Base64String(32)
	if err != nil {
		return "", fmt.Errorf("failed to generate webhook token: %w", err)
	}

	if err := integration.SetSecret(WebhookSecretName, []byte(token)); err != nil {
		return "", fmt.Errorf("failed to store webhook token: %w", err)
	}

	return token, nil
}
