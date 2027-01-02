package zulip

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

const MessageReceivedPayloadType = "zulip.message.received"

// OnMessageReceived triggers when a Zulip message mentions the bot or is sent
// to it as a direct message, delivered through a Zulip outgoing webhook.
type OnMessageReceived struct{}

// OnMessageReceivedMetadata stores the integration subscription after trigger setup.
type OnMessageReceivedMetadata struct {
	SubscriptionID *string `json:"subscriptionId,omitempty" mapstructure:"subscriptionId,omitempty"`
}

// SubscriptionConfiguration defines the subscription for incoming messages.
type SubscriptionConfiguration struct{}

// ZulipWebhookPayload is the webhook request body sent by Zulip outgoing webhooks.
type ZulipWebhookPayload struct {
	Token       string              `json:"token"`
	BotEmail    string              `json:"bot_email"`
	BotFullName string              `json:"bot_full_name"`
	Data        string              `json:"data"`
	Trigger     string              `json:"trigger"`
	Message     ZulipWebhookMessage `json:"message"`
}

// ZulipWebhookMessage is the message that triggered the webhook, in the format
// used by GET /messages.
type ZulipWebhookMessage struct {
	ID               int64           `json:"id"`
	SenderEmail      string          `json:"sender_email"`
	SenderFullName   string          `json:"sender_full_name"`
	SenderID         int64           `json:"sender_id"`
	Subject          string          `json:"subject"`
	DisplayRecipient json.RawMessage `json:"display_recipient"`
	StreamID         int64           `json:"stream_id"`
	Timestamp        int64           `json:"timestamp"`
	Type             string          `json:"type"`
	Content          string          `json:"content"`
	Client           string          `json:"client"`
}

func (t *OnMessageReceived) Name() string {
	return "zulip.onMessageReceived"
}

func (t *OnMessageReceived) Label() string {
	return "Message Received"
}

func (t *OnMessageReceived) Description() string {
	return "Start a workflow when a Zulip message mentions the bot"
}

func (t *OnMessageReceived) Documentation() string {
	return `The Message Received trigger starts a workflow execution when a Zulip message mentions the bot or is sent to it as a direct message, through a Zulip outgoing webhook.

## Use Cases

- **Chat-driven intake**: Start workflows from messages that mention the bot
- **Triage**: Route support questions to the right team
- **Automation**: React to bot mentions in project streams

## Setup

1. Save the Zulip integration and copy the webhook URL shown in SuperPlane.
2. In Zulip, create an outgoing webhook bot (**Personal settings → Bots → Add a new bot**, bot type **Outgoing webhook**) with that URL as the **Endpoint URL** and the **JSON** payload format.
3. Paste the bot's token (from its zuliprc file) into the integration's **Webhook Token** field.

## Event Data

Each event includes:
- **id**: Zulip message ID
- **senderEmail**: Email address of the sender
- **senderFullName**: Full name of the sender
- **stream**: Stream (channel) name, for channel messages
- **topic**: Topic name, for channel messages
- **text**: Message text (Zulip-flavored markdown)
- **timestamp**: Unix timestamp of the message
- **trigger**: What triggered the webhook (` + "`mention`" + ` or ` + "`direct_message`" + `)`
}

func (t *OnMessageReceived) Icon() string {
	return "zulip"
}

func (t *OnMessageReceived) Color() string {
	return "blue"
}

func (t *OnMessageReceived) ExampleData() map[string]any {
	return onMessageReceivedExampleData()
}

func (t *OnMessageReceived) Configuration() []configuration.Field {
	return []configuration.Field{}
}

func (t *OnMessageReceived) Setup(ctx core.TriggerContext) error {
	var metadata OnMessageReceivedMetadata
	if err := mapstructure.Decode(ctx.Metadata.Get(), &metadata); err != nil {
		return fmt.Errorf("failed to decode metadata: %w", err)
	}

	if metadata.SubscriptionID != nil {
		return nil
	}

	webhookToken, err := ctx.Integration.GetConfig("webhookToken")
	if err != nil || strings.TrimSpace(string(webhookToken)) == "" {
		return fmt.Errorf("the Zulip integration's webhook token is not configured: add your outgoing webhook bot's token (from its zuliprc file) in the integration settings before adding this trigger")
	}

	subscriptionID, err := ctx.Integration.Subscribe(SubscriptionConfiguration{})
	if err != nil {
		return fmt.Errorf("failed to subscribe to Zulip messages: %w", err)
	}

	id := subscriptionID.String()
	return ctx.Metadata.Set(OnMessageReceivedMetadata{SubscriptionID: &id})
}

func (t *OnMessageReceived) OnIntegrationMessage(ctx core.IntegrationMessageContext) error {
	ctx.Logger.Infof("received Zulip message event")

	return ctx.Events.Emit(MessageReceivedPayloadType, ctx.Message)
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

func extractMessageEvents(payload ZulipWebhookPayload) []map[string]any {
	if payload.Message.ID == 0 {
		return nil
	}

	text := payload.Message.Content
	if text == "" {
		text = payload.Data
	}

	event := map[string]any{
		"id":             payload.Message.ID,
		"senderEmail":    payload.Message.SenderEmail,
		"senderFullName": payload.Message.SenderFullName,
		"stream":         displayRecipientStream(payload.Message.DisplayRecipient),
		"topic":          payload.Message.Subject,
		"text":           text,
		"timestamp":      payload.Message.Timestamp,
		"trigger":        payload.Trigger,
	}

	return []map[string]any{event}
}

// displayRecipientStream returns the stream name when display_recipient is a
// plain stream name. For direct messages it is a list of recipients and there
// is no stream.
func displayRecipientStream(displayRecipient json.RawMessage) string {
	if len(displayRecipient) == 0 {
		return ""
	}

	var stream string
	if err := json.Unmarshal(displayRecipient, &stream); err != nil {
		return ""
	}

	return stream
}
