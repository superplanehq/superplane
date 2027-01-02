package zulip

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

const (
	MessageTypeStream = "stream"
	MessageTypeDirect = "direct"

	SendMessagePayloadType = "zulip.message.sent"
)

var numericRecipientPattern = regexp.MustCompile(`^\d+$`)

// SendMessage sends a Zulip message to a stream topic or as a direct message.
type SendMessage struct{}

// SendMessageConfiguration defines the action's configurable fields.
type SendMessageConfiguration struct {
	MessageType string   `json:"messageType" mapstructure:"messageType"`
	Stream      string   `json:"stream" mapstructure:"stream"`
	Topic       string   `json:"topic" mapstructure:"topic"`
	Recipients  []string `json:"recipients" mapstructure:"recipients"`
	Text        string   `json:"text" mapstructure:"text"`
}

// SendMessageMetadata stores metadata after action setup.
type SendMessageMetadata struct {
	MessageType string   `json:"messageType" mapstructure:"messageType"`
	Stream      string   `json:"stream,omitempty" mapstructure:"stream,omitempty"`
	Topic       string   `json:"topic,omitempty" mapstructure:"topic,omitempty"`
	Recipients  []string `json:"recipients,omitempty" mapstructure:"recipients,omitempty"`
}

func (c *SendMessage) Name() string {
	return "zulip.sendMessage"
}

func (c *SendMessage) Label() string {
	return "Send Message"
}

func (c *SendMessage) Description() string {
	return "Send a message to a Zulip stream or user"
}

func (c *SendMessage) Documentation() string {
	return `The Send Message component sends a message to a Zulip stream topic or as a direct message.

## Use Cases

- **Alerts**: Send operational alerts to a team stream
- **Notifications**: Notify a topic about workflow events
- **Direct messages**: Reach individual users or small groups

## Configuration

- **Message Type**: ` + "`Stream`" + ` (a stream topic) or ` + "`Direct Message`" + `
- **Stream**: Stream (channel) name or ID, used when the message type is ` + "`Stream`" + `
- **Topic**: Topic name within the stream, used when the message type is ` + "`Stream`" + `
- **Recipients**: User email addresses or user IDs, used when the message type is ` + "`Direct Message`" + `
- **Message**: Message text. Zulip-flavored markdown is supported.

## Output

Returns the message ID, the destination, and the sent text.

## Notes

- The bot user must be able to post in the target stream or direct-message the recipients.
- Recipient lists may contain email addresses or user IDs, but not both.`
}

func (c *SendMessage) Icon() string {
	return "zulip"
}

func (c *SendMessage) Color() string {
	return "blue"
}

func (c *SendMessage) OutputChannels(configuration any) []core.OutputChannel {
	return []core.OutputChannel{core.DefaultOutputChannel}
}

func (c *SendMessage) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:     "messageType",
			Label:    "Message Type",
			Type:     configuration.FieldTypeSelect,
			Required: true,
			Default:  MessageTypeStream,
			TypeOptions: &configuration.TypeOptions{
				Select: &configuration.SelectTypeOptions{
					Options: []configuration.FieldOption{
						{Label: "Stream", Value: MessageTypeStream},
						{Label: "Direct Message", Value: MessageTypeDirect},
					},
				},
			},
			Description: "Send to a stream topic or as a direct message",
		},
		{
			Name:        "stream",
			Label:       "Stream",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Description: "Stream (channel) name or ID",
			VisibilityConditions: []configuration.VisibilityCondition{
				{Field: "messageType", Values: []string{MessageTypeStream}},
			},
			RequiredConditions: []configuration.RequiredCondition{
				{Field: "messageType", Values: []string{MessageTypeStream}},
			},
		},
		{
			Name:        "topic",
			Label:       "Topic",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Description: "Topic name within the stream",
			VisibilityConditions: []configuration.VisibilityCondition{
				{Field: "messageType", Values: []string{MessageTypeStream}},
			},
			RequiredConditions: []configuration.RequiredCondition{
				{Field: "messageType", Values: []string{MessageTypeStream}},
			},
		},
		{
			Name:        "recipients",
			Label:       "Recipients",
			Type:        configuration.FieldTypeList,
			Required:    false,
			Description: "User email addresses or user IDs",
			VisibilityConditions: []configuration.VisibilityCondition{
				{Field: "messageType", Values: []string{MessageTypeDirect}},
			},
			RequiredConditions: []configuration.RequiredCondition{
				{Field: "messageType", Values: []string{MessageTypeDirect}},
			},
			TypeOptions: &configuration.TypeOptions{
				List: &configuration.ListTypeOptions{
					ItemLabel: "Recipient",
					ItemDefinition: &configuration.ListItemDefinition{
						Type: configuration.FieldTypeString,
					},
				},
			},
		},
		{
			Name:        "text",
			Label:       "Message",
			Type:        configuration.FieldTypeText,
			Required:    true,
			Description: "Message text. Zulip-flavored markdown is supported.",
		},
	}
}

func (c *SendMessage) Setup(ctx core.SetupContext) error {
	config, err := decodeSendMessageConfiguration(ctx.Configuration)
	if err != nil {
		return err
	}

	if err := validateSendMessageConfiguration(config); err != nil {
		return err
	}

	return ctx.Metadata.Set(SendMessageMetadata{
		MessageType: config.MessageType,
		Stream:      config.Stream,
		Topic:       config.Topic,
		Recipients:  config.Recipients,
	})
}

func (c *SendMessage) Execute(ctx core.ExecutionContext) error {
	config, err := decodeSendMessageConfiguration(ctx.Configuration)
	if err != nil {
		return err
	}

	if err := validateSendMessageConfiguration(config); err != nil {
		return err
	}

	client, err := NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return fmt.Errorf("failed to create Zulip client: %w", err)
	}

	request := SendMessageRequest{Content: config.Text}

	payload := map[string]any{
		"messageType": config.MessageType,
		"text":        config.Text,
	}

	if config.MessageType == MessageTypeStream {
		request.Type = MessageTypeStream
		request.To = config.Stream
		request.Topic = config.Topic

		payload["stream"] = config.Stream
		payload["topic"] = config.Topic
	} else {
		to, err := encodeRecipients(config.Recipients)
		if err != nil {
			return err
		}

		request.Type = "private"
		request.To = to

		payload["recipients"] = config.Recipients
	}

	response, err := client.SendMessage(request)
	if err != nil {
		return fmt.Errorf("failed to send Zulip message: %w", err)
	}

	payload["messageId"] = response.ID

	return ctx.ExecutionState.Emit(core.DefaultOutputChannel.Name, SendMessagePayloadType, []any{payload})
}

func (c *SendMessage) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return 200, nil, nil
}

func (c *SendMessage) Cancel(ctx core.ExecutionContext) error {
	return nil
}

func (c *SendMessage) Cleanup(ctx core.SetupContext) error {
	return nil
}

func (c *SendMessage) Hooks() []core.Hook {
	return []core.Hook{}
}

func (c *SendMessage) HandleHook(ctx core.ActionHookContext) error {
	return nil
}

func decodeSendMessageConfiguration(raw any) (SendMessageConfiguration, error) {
	config := SendMessageConfiguration{}
	if err := mapstructure.Decode(raw, &config); err != nil {
		return config, fmt.Errorf("failed to decode configuration: %w", err)
	}

	config.MessageType = strings.TrimSpace(config.MessageType)
	config.Stream = strings.TrimSpace(config.Stream)
	config.Topic = strings.TrimSpace(config.Topic)
	config.Text = strings.TrimSpace(config.Text)

	recipients := make([]string, 0, len(config.Recipients))
	for _, recipient := range config.Recipients {
		recipient = strings.TrimSpace(recipient)
		if recipient != "" {
			recipients = append(recipients, recipient)
		}
	}
	config.Recipients = recipients

	if config.MessageType == "" {
		config.MessageType = MessageTypeStream
	}

	return config, nil
}

func validateSendMessageConfiguration(config SendMessageConfiguration) error {
	switch config.MessageType {
	case MessageTypeStream:
		if config.Stream == "" {
			return errors.New("stream is required")
		}
		if config.Topic == "" {
			return errors.New("topic is required")
		}
	case MessageTypeDirect:
		if len(config.Recipients) == 0 {
			return errors.New("recipients are required")
		}
	default:
		return fmt.Errorf("invalid messageType %q", config.MessageType)
	}

	if config.Text == "" {
		return errors.New("text is required")
	}

	return nil
}

// encodeRecipients renders the recipient list for the Zulip API. Numeric
// entries are sent as user IDs, everything else as email addresses; mixing
// both is rejected, mirroring the Zulip API.
func encodeRecipients(recipients []string) (string, error) {
	values := make([]any, 0, len(recipients))

	emails := 0
	userIDs := 0
	for _, recipient := range recipients {
		if numericRecipientPattern.MatchString(recipient) {
			userID, err := strconv.ParseInt(recipient, 10, 64)
			if err != nil {
				return "", fmt.Errorf("invalid recipient %q: %w", recipient, err)
			}
			values = append(values, userID)
			userIDs++
		} else {
			values = append(values, recipient)
			emails++
		}
	}

	if emails > 0 && userIDs > 0 {
		return "", errors.New("recipients may contain email addresses or user IDs, but not both")
	}

	encoded, err := json.Marshal(values)
	if err != nil {
		return "", fmt.Errorf("failed to encode recipients: %w", err)
	}

	return string(encoded), nil
}
