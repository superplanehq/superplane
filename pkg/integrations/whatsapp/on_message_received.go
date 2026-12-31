package whatsapp

import (
	"fmt"
	"net/http"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

const MessageReceivedPayloadType = "whatsapp.message.received"

// OnMessageReceived triggers when an incoming WhatsApp message is received.
type OnMessageReceived struct{}

// OnMessageReceivedMetadata stores the integration subscription after trigger setup.
type OnMessageReceivedMetadata struct {
	SubscriptionID *string `json:"subscriptionId,omitempty" mapstructure:"subscriptionId,omitempty"`
}

// SubscriptionConfiguration defines the subscription for incoming messages.
type SubscriptionConfiguration struct{}

// WebhookPayload is the webhook request body sent by the WhatsApp Cloud API.
type WebhookPayload struct {
	Object string         `json:"object"`
	Entry  []WebhookEntry `json:"entry"`
}

type WebhookEntry struct {
	ID      string          `json:"id"`
	Changes []WebhookChange `json:"changes"`
}

type WebhookChange struct {
	Field string       `json:"field"`
	Value WebhookValue `json:"value"`
}

type WebhookValue struct {
	MessagingProduct string           `json:"messaging_product"`
	Metadata         WebhookMetadata  `json:"metadata"`
	Contacts         []WebhookContact `json:"contacts"`
	Messages         []WebhookMessage `json:"messages"`
}

type WebhookMetadata struct {
	DisplayPhoneNumber string `json:"display_phone_number"`
	PhoneNumberID      string `json:"phone_number_id"`
}

type WebhookContact struct {
	Profile WebhookProfile `json:"profile"`
	WaID    string         `json:"wa_id"`
}

type WebhookProfile struct {
	Name string `json:"name"`
}

type WebhookMessage struct {
	From      string       `json:"from"`
	ID        string       `json:"id"`
	Timestamp string       `json:"timestamp"`
	Type      string       `json:"type"`
	Text      *WebhookText `json:"text,omitempty"`
}

type WebhookText struct {
	Body string `json:"body"`
}

func (t *OnMessageReceived) Name() string {
	return "whatsapp.onMessageReceived"
}

func (t *OnMessageReceived) Label() string {
	return "Message Received"
}

func (t *OnMessageReceived) Description() string {
	return "Start a workflow when a WhatsApp message is received"
}

func (t *OnMessageReceived) Documentation() string {
	return `The Message Received trigger starts a workflow execution when an incoming WhatsApp message reaches your webhook.

## Use Cases

- **Customer support**: Triage and route incoming customer messages
- **Order updates**: Process replies to order or appointment notifications
- **Lead capture**: Store new inbound inquiries in a CRM or database
- **Alerts**: Start an escalation workflow from a phone message

## Configuration

This trigger has no node configuration. The integration webhook settings control which messages reach SuperPlane.

## Setup

1. Save the WhatsApp Business integration and copy the webhook URL shown in SuperPlane.
2. In the Meta app dashboard, open **WhatsApp → Configuration**.
3. Set the callback URL to the webhook URL and the verify token to your configured **Webhook Verify Token**.
4. Subscribe to the **messages** webhook field.

## Event Data

Each event includes:
- **id**: WhatsApp message ID
- **from**: Sender phone number
- **fromName**: Sender profile name when the webhook includes it
- **type**: Message type, such as ` + "`text`" + `
- **text**: Message text for text messages
- **timestamp**: Message timestamp from WhatsApp
- **phoneNumberId**: The WhatsApp phone number ID that received the message`
}

func (t *OnMessageReceived) Icon() string {
	return "whatsapp"
}

func (t *OnMessageReceived) Color() string {
	return "green"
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

	subscriptionID, err := ctx.Integration.Subscribe(SubscriptionConfiguration{})
	if err != nil {
		return fmt.Errorf("failed to subscribe to WhatsApp messages: %w", err)
	}

	id := subscriptionID.String()
	return ctx.Metadata.Set(OnMessageReceivedMetadata{SubscriptionID: &id})
}

func (t *OnMessageReceived) OnIntegrationMessage(ctx core.IntegrationMessageContext) error {
	ctx.Logger.Infof("received WhatsApp message event")

	return ctx.Events.Emit(MessageReceivedPayloadType, ctx.Message)
}

func (t *OnMessageReceived) Hooks() []core.Hook {
	return []core.Hook{}
}

func (t *OnMessageReceived) HandleHook(ctx core.TriggerHookContext) (map[string]any, error) {
	return nil, nil
}

func (t *OnMessageReceived) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return http.StatusOK, nil, nil
}

func (t *OnMessageReceived) Cleanup(ctx core.TriggerContext) error {
	return nil
}

func extractMessageEvents(payload WebhookPayload, configuredPhoneNumberID string) []map[string]any {
	events := []map[string]any{}

	for _, entry := range payload.Entry {
		for _, change := range entry.Changes {
			if change.Field != "messages" {
				continue
			}

			phoneNumberID := change.Value.Metadata.PhoneNumberID
			if configuredPhoneNumberID != "" && phoneNumberID != "" && phoneNumberID != configuredPhoneNumberID {
				continue
			}

			contactNames := map[string]string{}
			for _, contact := range change.Value.Contacts {
				if contact.WaID != "" {
					contactNames[contact.WaID] = contact.Profile.Name
				}
			}

			for _, message := range change.Value.Messages {
				event := map[string]any{
					"id":            message.ID,
					"from":          message.From,
					"type":          message.Type,
					"timestamp":     message.Timestamp,
					"phoneNumberId": phoneNumberID,
				}

				if message.Text != nil && message.Text.Body != "" {
					event["text"] = message.Text.Body
				}

				if name := contactNames[message.From]; name != "" {
					event["fromName"] = name
				}

				events = append(events, event)
			}
		}
	}

	return events
}
