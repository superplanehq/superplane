package telegram

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

const (
	// SendMessagePayloadType is the event type emitted after a successful send.
	SendMessagePayloadType = "telegram.message.sent"

	// ParseModeNone disables entity parsing of the message text.
	ParseModeNone = "none"
	// ParseModeMarkdownV2 formats the message text with MarkdownV2.
	ParseModeMarkdownV2 = "MarkdownV2"
	// ParseModeHTML formats the message text with HTML.
	ParseModeHTML = "HTML"

	// MaxMessageTextLength is the Telegram limit for message text length.
	MaxMessageTextLength = 4096
)

// SendMessage sends a text message to a Telegram chat.
type SendMessage struct{}

// SendMessageConfiguration defines the action's configurable fields.
type SendMessageConfiguration struct {
	ChatID             string `json:"chatId" mapstructure:"chatId"`
	Text               string `json:"text" mapstructure:"text"`
	ParseMode          string `json:"parseMode" mapstructure:"parseMode"`
	DisableLinkPreview bool   `json:"disableLinkPreview" mapstructure:"disableLinkPreview"`
}

// SendMessageMetadata stores metadata after action setup.
type SendMessageMetadata struct {
	ChatID    string `json:"chatId" mapstructure:"chatId"`
	Text      string `json:"text" mapstructure:"text"`
	ParseMode string `json:"parseMode" mapstructure:"parseMode"`
}

func (c *SendMessage) Name() string {
	return "telegram.sendMessage"
}

func (c *SendMessage) Label() string {
	return "Send Message"
}

func (c *SendMessage) Description() string {
	return "Send a text message to a Telegram chat"
}

func (c *SendMessage) Documentation() string {
	return `The Send Message component sends a text message to a Telegram chat through a Telegram bot.

## Use Cases

- **Alerts**: Send operational alerts to a group or channel when a workflow detects a problem
- **Notifications**: Notify a chat about deployment or incident status
- **Bot interactions**: Send automated responses or follow-up messages to users

## Configuration

- **Chat ID**: Target chat (user, group, or channel). Message @userinfobot on Telegram to find a chat ID; group and channel IDs are often negative (channels use the -100 prefix).
- **Text**: Message text to send, up to ` + "`4096`" + ` characters
- **Parse Mode**: Optional formatting mode: ` + "`None`" + `, ` + "`MarkdownV2`" + `, or ` + "`HTML`" + `
- **Disable Link Preview**: Hide the link preview when the text contains URLs

## Output

Returns the message ID, chat ID, chat type, sent text, and timestamp.

## Notes

- The bot must be a member of the target chat and have permission to post there.
- With ` + "`MarkdownV2`" + ` or ` + "`HTML`" + `, malformed markup makes the Telegram API reject the message; the API error is surfaced on the action.`
}

func (c *SendMessage) Icon() string {
	return "telegram"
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
			Name:        "chatId",
			Label:       "Chat ID",
			Type:        configuration.FieldTypeString,
			Required:    true,
			Placeholder: "-1001234567890",
			Description: "Target chat ID (user, group, or channel). Message @userinfobot on Telegram to find it.",
		},
		{
			Name:        "text",
			Label:       "Text",
			Type:        configuration.FieldTypeText,
			Required:    true,
			Description: "Message text to send, up to 4096 characters",
		},
		{
			Name:     "parseMode",
			Label:    "Parse Mode",
			Type:     configuration.FieldTypeSelect,
			Required: false,
			Default:  ParseModeNone,
			TypeOptions: &configuration.TypeOptions{
				Select: &configuration.SelectTypeOptions{
					Options: []configuration.FieldOption{
						{Label: "None", Value: ParseModeNone},
						{Label: "MarkdownV2", Value: ParseModeMarkdownV2},
						{Label: "HTML", Value: ParseModeHTML},
					},
				},
			},
			Description: "Message formatting mode",
		},
		{
			Name:        "disableLinkPreview",
			Label:       "Disable Link Preview",
			Type:        configuration.FieldTypeBool,
			Required:    false,
			Default:     false,
			Description: "Hide the link preview when the text contains URLs",
		},
	}
}

func (c *SendMessage) ExampleOutput() map[string]any {
	return exampleOutputSendMessageJSON()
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
		ChatID:    config.ChatID,
		Text:      config.Text,
		ParseMode: config.ParseMode,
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
		return fmt.Errorf("failed to create Telegram client: %w", err)
	}

	request := SendMessageRequest{
		ChatID: config.ChatID,
		Text:   config.Text,
	}

	if config.ParseMode != "" && config.ParseMode != ParseModeNone {
		request.ParseMode = config.ParseMode
	}

	if config.DisableLinkPreview {
		request.LinkPreviewOptions = &LinkPreviewOptions{IsDisabled: true}
	}

	message, err := client.SendMessage(request)
	if err != nil {
		return fmt.Errorf("failed to send message: %w", err)
	}

	return ctx.ExecutionState.Emit(
		core.DefaultOutputChannel.Name,
		SendMessagePayloadType,
		[]any{map[string]any{
			"messageId": message.MessageID,
			"chatId":    message.Chat.ID,
			"chatType":  message.Chat.Type,
			"text":      message.Text,
			"timestamp": message.Date,
		}},
	)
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

func decodeSendMessageConfiguration(configuration any) (SendMessageConfiguration, error) {
	config := SendMessageConfiguration{}
	if err := mapstructure.Decode(configuration, &config); err != nil {
		return config, fmt.Errorf("failed to decode configuration: %w", err)
	}

	config.ChatID = strings.TrimSpace(config.ChatID)
	config.Text = strings.TrimSpace(config.Text)
	config.ParseMode = strings.TrimSpace(config.ParseMode)
	if config.ParseMode == "" {
		config.ParseMode = ParseModeNone
	}

	return config, nil
}

func validateSendMessageConfiguration(config SendMessageConfiguration) error {
	if config.ChatID == "" {
		return errors.New("chatId is required")
	}

	if config.Text == "" {
		return errors.New("text is required")
	}

	if utf8.RuneCountInString(config.Text) > MaxMessageTextLength {
		return fmt.Errorf("text must be at most %d characters, got %d", MaxMessageTextLength, utf8.RuneCountInString(config.Text))
	}

	switch config.ParseMode {
	case ParseModeNone, ParseModeMarkdownV2, ParseModeHTML:
	default:
		return fmt.Errorf("invalid parseMode %q: must be none, MarkdownV2, or HTML", config.ParseMode)
	}

	return nil
}
