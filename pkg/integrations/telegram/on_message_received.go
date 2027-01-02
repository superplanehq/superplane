package telegram

import (
	"fmt"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

const MessageReceivedPayloadType = "telegram.message.received"

// OnMessageReceived triggers when a message is sent to a chat the bot can see,
// delivered through the Telegram Bot API webhook.
type OnMessageReceived struct{}

// OnMessageReceivedMetadata stores the integration subscription after trigger setup.
type OnMessageReceivedMetadata struct {
	SubscriptionID *string `json:"subscriptionId,omitempty" mapstructure:"subscriptionId,omitempty"`
}

// SubscriptionConfiguration defines the subscription for incoming messages.
type SubscriptionConfiguration struct{}

// TriggerConfiguration defines the trigger's optional filters.
type TriggerConfiguration struct {
	ChatID     string `json:"chatId" mapstructure:"chatId"`
	TextPrefix string `json:"textPrefix" mapstructure:"textPrefix"`
}

func (t *OnMessageReceived) Name() string {
	return "telegram.onMessageReceived"
}

func (t *OnMessageReceived) Label() string {
	return "Message Received"
}

func (t *OnMessageReceived) Description() string {
	return "Start a workflow when the bot receives a message"
}

func (t *OnMessageReceived) Documentation() string {
	return `The Message Received trigger starts a workflow execution when a message is sent to a chat the bot can see. The bot receives group messages when privacy mode is disabled, plus all direct messages and channel posts.

## Use Cases

- **Chat-driven intake**: Start workflows from commands like ` + "`/task ...`" + ` sent to the bot
- **Triage**: Route messages from a specific support group into an approval flow
- **Broadcast reactions**: React to posts in a channel the bot administers

## Setup

1. Create a bot with @BotFather and save the Telegram integration with its token.
2. To receive group messages (not just commands and mentions), disable privacy mode: send /setprivacy to @BotFather, select your bot, and choose Disable. If the bot was already in the group, remove and re-add it.
3. Add this trigger to your canvas and optionally filter it by chat ID or text prefix.

## Event Data

Each event includes:
- **messageId**: Telegram message ID
- **chatId**: Numeric ID of the chat the message was sent to
- **chatType**: Chat type: ` + "`private`" + `, ` + "`group`" + `, ` + "`supergroup`" + `, or ` + "`channel`" + `
- **chatTitle**: Chat title, for groups and channels
- **senderId**: Numeric ID of the sender
- **senderFirstName**: First name of the sender
- **senderUsername**: Username of the sender, when set
- **text**: Message text
- **timestamp**: Unix timestamp of the message`
}

func (t *OnMessageReceived) Icon() string {
	return "telegram"
}

func (t *OnMessageReceived) Color() string {
	return "blue"
}

func (t *OnMessageReceived) ExampleData() map[string]any {
	return onMessageReceivedExampleData()
}

func (t *OnMessageReceived) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:        "chatId",
			Label:       "Chat ID",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Description: "Only trigger for messages from this chat. Leave empty to trigger for all chats the bot can see.",
		},
		{
			Name:        "textPrefix",
			Label:       "Text Prefix",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Description: "Only trigger for messages whose text starts with this prefix, e.g. /task. Leave empty to trigger for all messages.",
		},
	}
}

func (t *OnMessageReceived) Setup(ctx core.TriggerContext) error {
	var metadata OnMessageReceivedMetadata
	if err := mapstructure.Decode(ctx.Metadata.Get(), &metadata); err != nil {
		return fmt.Errorf("failed to decode metadata: %w", err)
	}

	if metadata.SubscriptionID != nil {
		return nil
	}

	subscriptionID, err := ctx.Integration.Subscribe(SubscriptionConfiguration{})
	if err != nil {
		return fmt.Errorf("failed to subscribe to Telegram messages: %w", err)
	}

	id := subscriptionID.String()
	return ctx.Metadata.Set(OnMessageReceivedMetadata{SubscriptionID: &id})
}

func (t *OnMessageReceived) OnIntegrationMessage(ctx core.IntegrationMessageContext) error {
	cfg := TriggerConfiguration{}
	if err := mapstructure.Decode(ctx.Configuration, &cfg); err != nil {
		return fmt.Errorf("failed to decode trigger configuration: %w", err)
	}

	cfg.ChatID = strings.TrimSpace(cfg.ChatID)
	cfg.TextPrefix = strings.TrimSpace(cfg.TextPrefix)

	if !matchesFilters(cfg, ctx.Message) {
		ctx.Logger.Debugf("telegram message filtered out (chatId=%q, textPrefix=%q)", cfg.ChatID, cfg.TextPrefix)
		return nil
	}

	ctx.Logger.Infof("received Telegram message event")

	return ctx.Events.Emit(MessageReceivedPayloadType, ctx.Message)
}

// matchesFilters reports whether the event passes the trigger's optional
// chat ID and text prefix filters.
func matchesFilters(cfg TriggerConfiguration, message any) bool {
	event, ok := message.(map[string]any)
	if !ok {
		return false
	}

	if cfg.ChatID != "" && fmt.Sprintf("%v", event["chatId"]) != cfg.ChatID {
		return false
	}

	if cfg.TextPrefix != "" {
		text, _ := event["text"].(string)
		if !strings.HasPrefix(text, cfg.TextPrefix) {
			return false
		}
	}

	return true
}

func (t *OnMessageReceived) Hooks() []core.Hook {
	return []core.Hook{}
}

func (t *OnMessageReceived) HandleHook(ctx core.TriggerHookContext) (map[string]any, error) {
	return nil, nil
}

func (t *OnMessageReceived) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return 200, nil, nil
}

func (t *OnMessageReceived) Cleanup(ctx core.TriggerContext) error {
	return nil
}
