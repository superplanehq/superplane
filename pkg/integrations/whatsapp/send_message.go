package whatsapp

import (
	"errors"
	"fmt"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

const (
	MessageTypeText             = "text"
	MessageTypeTemplate         = "template"
	SendMessagePayloadType      = "whatsapp.message.sent"
	defaultTemplateLanguageCode = "en_US"
)

// SendMessage sends a WhatsApp text or template message.
type SendMessage struct{}

// SendMessageConfiguration defines the action's configurable fields.
type SendMessageConfiguration struct {
	To                 string   `json:"to" mapstructure:"to"`
	MessageType        string   `json:"messageType" mapstructure:"messageType"`
	Text               string   `json:"text" mapstructure:"text"`
	TemplateName       string   `json:"templateName" mapstructure:"templateName"`
	LanguageCode       string   `json:"languageCode" mapstructure:"languageCode"`
	TemplateParameters []string `json:"templateParameters" mapstructure:"templateParameters"`
}

// SendMessageMetadata stores metadata after action setup.
type SendMessageMetadata struct {
	To          string `json:"to" mapstructure:"to"`
	MessageType string `json:"messageType" mapstructure:"messageType"`
}

func (c *SendMessage) Name() string {
	return "whatsapp.sendMessage"
}

func (c *SendMessage) Label() string {
	return "Send Message"
}

func (c *SendMessage) Description() string {
	return "Send a WhatsApp text or template message"
}

func (c *SendMessage) Documentation() string {
	return `The Send Message component sends a WhatsApp message with the WhatsApp Business Cloud API.

## Use Cases

- **Alerts**: Send operational alerts to an on-call phone number
- **Notifications**: Notify customers about orders, appointments, or incident status
- **Template updates**: Send approved template messages for out-of-session customer updates

## Configuration

- **To**: Recipient phone number in international format, digits only with the country code
- **Message Type**: ` + "`Text`" + ` or ` + "`Template`" + `
- **Text**: Message body, used when the message type is ` + "`Text`" + `
- **Template Name**: Approved template name, used when the message type is ` + "`Template`" + `
- **Language Code**: Template language code such as ` + "`en_US`" + `
- **Template Parameters**: Values for the template body variables in order, for example ` + "`{{1}}`" + `, ` + "`{{2}}`" + `

## Output

Returns the message ID, recipient phone number, message type, and the text or template name.

## Notes

- Free-form text messages are allowed only inside the 24-hour customer service window. Use an approved template for messages outside that window.
- The access token must have the ` + "`whatsapp_business_messaging`" + ` permission for the configured phone number.`
}

func (c *SendMessage) Icon() string {
	return "whatsapp"
}

func (c *SendMessage) Color() string {
	return "green"
}

func (c *SendMessage) OutputChannels(configuration any) []core.OutputChannel {
	return []core.OutputChannel{core.DefaultOutputChannel}
}

func (c *SendMessage) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:        "to",
			Label:       "To",
			Type:        configuration.FieldTypeString,
			Required:    true,
			Placeholder: "15551234567",
			Description: "Recipient phone number in international format, digits only with the country code",
		},
		{
			Name:     "messageType",
			Label:    "Message Type",
			Type:     configuration.FieldTypeSelect,
			Required: true,
			Default:  MessageTypeText,
			TypeOptions: &configuration.TypeOptions{
				Select: &configuration.SelectTypeOptions{
					Options: []configuration.FieldOption{
						{Label: "Text", Value: MessageTypeText},
						{Label: "Template", Value: MessageTypeTemplate},
					},
				},
			},
			Description: "Choose between a free-form text message and an approved template message",
		},
		{
			Name:        "text",
			Label:       "Text",
			Type:        configuration.FieldTypeText,
			Required:    false,
			Description: "Message text to send",
			VisibilityConditions: []configuration.VisibilityCondition{
				{Field: "messageType", Values: []string{MessageTypeText}},
			},
		},
		{
			Name:        "templateName",
			Label:       "Template Name",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Description: "Name of the approved WhatsApp template",
			VisibilityConditions: []configuration.VisibilityCondition{
				{Field: "messageType", Values: []string{MessageTypeTemplate}},
			},
		},
		{
			Name:        "languageCode",
			Label:       "Language Code",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Default:     defaultTemplateLanguageCode,
			Placeholder: defaultTemplateLanguageCode,
			Description: "Template language code, for example en_US",
			VisibilityConditions: []configuration.VisibilityCondition{
				{Field: "messageType", Values: []string{MessageTypeTemplate}},
			},
		},
		{
			Name:        "templateParameters",
			Label:       "Template Parameters",
			Type:        configuration.FieldTypeList,
			Required:    false,
			Description: "Values for the template body variables in order",
			VisibilityConditions: []configuration.VisibilityCondition{
				{Field: "messageType", Values: []string{MessageTypeTemplate}},
			},
			TypeOptions: &configuration.TypeOptions{
				List: &configuration.ListTypeOptions{
					ItemLabel: "Parameter",
					ItemDefinition: &configuration.ListItemDefinition{
						Type: configuration.FieldTypeString,
					},
				},
			},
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
		To:          config.To,
		MessageType: config.MessageType,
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
		return fmt.Errorf("failed to create WhatsApp client: %w", err)
	}

	request := SendMessageRequest{
		MessagingProduct: "whatsapp",
		To:               config.To,
		Type:             config.MessageType,
	}

	if config.MessageType == MessageTypeText {
		request.Text = &TextMessage{Body: config.Text}
	} else {
		template := &TemplateMessage{
			Name:     config.TemplateName,
			Language: TemplateLanguage{Code: config.LanguageCode},
		}

		if len(config.TemplateParameters) > 0 {
			parameters := make([]TemplateParameter, 0, len(config.TemplateParameters))
			for _, value := range config.TemplateParameters {
				parameters = append(parameters, TemplateParameter{
					Type: "text",
					Text: value,
				})
			}

			template.Components = []TemplateComponent{
				{Type: "body", Parameters: parameters},
			}
		}

		request.Template = template
	}

	response, err := client.SendMessage(request)
	if err != nil {
		return fmt.Errorf("failed to send WhatsApp message: %w", err)
	}

	messageID := ""
	if len(response.Messages) > 0 {
		messageID = response.Messages[0].ID
	}

	payload := map[string]any{
		"messageId": messageID,
		"to":        config.To,
		"type":      config.MessageType,
	}

	if config.MessageType == MessageTypeText {
		payload["text"] = config.Text
	} else {
		payload["templateName"] = config.TemplateName
		payload["languageCode"] = config.LanguageCode
	}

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

	config.To = strings.TrimSpace(config.To)
	config.MessageType = strings.TrimSpace(config.MessageType)
	config.TemplateName = strings.TrimSpace(config.TemplateName)
	config.LanguageCode = strings.TrimSpace(config.LanguageCode)

	if config.MessageType == "" {
		config.MessageType = MessageTypeText
	}

	if config.MessageType == MessageTypeTemplate && config.LanguageCode == "" {
		config.LanguageCode = defaultTemplateLanguageCode
	}

	return config, nil
}

func validateSendMessageConfiguration(config SendMessageConfiguration) error {
	if config.To == "" {
		return errors.New("to is required")
	}

	switch config.MessageType {
	case MessageTypeText:
		if strings.TrimSpace(config.Text) == "" {
			return errors.New("text is required")
		}
	case MessageTypeTemplate:
		if config.TemplateName == "" {
			return errors.New("templateName is required")
		}
	default:
		return fmt.Errorf("invalid messageType %q", config.MessageType)
	}

	return nil
}
