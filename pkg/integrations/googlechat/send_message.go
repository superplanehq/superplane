package googlechat

import (
	"errors"
	"fmt"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

// SendMessage sends a text message to a Google Chat space through the
// integration's incoming webhook.
type SendMessage struct{}

type SendMessageConfiguration struct {
	Text      string `json:"text" mapstructure:"text"`
	ThreadKey string `json:"threadKey,omitempty" mapstructure:"threadKey"`
}

func (c *SendMessage) Name() string {
	return "googlechat.sendMessage"
}

func (c *SendMessage) Label() string {
	return "Send Message"
}

func (c *SendMessage) Description() string {
	return "Send a message to a Google Chat space via incoming webhook"
}

func (c *SendMessage) Documentation() string {
	return `The Send Message component posts a text message to a Google Chat space using an incoming webhook.

## Use Cases

- **Notifications**: Send workflow status updates and alerts to a Google Chat space
- **Alerts**: Notify a team space when a workflow fails or needs attention
- **Updates**: Post progress updates from long-running workflows

## Configuration

- **Text**: The message text to send (supports expressions)
- **Thread Key**: Optional key used to group messages in a thread. Messages with the same key are posted to the same thread; Google Chat starts a new thread when the key is new.

## Output

Returns metadata about the sent message, including its resource name, text, and thread name.

## Notes

- The integration's webhook URL contains the space credentials and is stored as a secret
- Incoming webhooks only post to the space that created them`
}

func (c *SendMessage) Icon() string {
	return "googlechat"
}

func (c *SendMessage) Color() string {
	return "gray"
}

func (c *SendMessage) OutputChannels(configuration any) []core.OutputChannel {
	return []core.OutputChannel{core.DefaultOutputChannel}
}

func (c *SendMessage) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:        "text",
			Label:       "Text",
			Type:        configuration.FieldTypeText,
			Required:    true,
			Description: "Message text to send to the Google Chat space",
		},
		{
			Name:        "threadKey",
			Label:       "Thread Key",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Description: "Optional key to group messages in the same thread",
		},
	}
}

func (c *SendMessage) Setup(ctx core.SetupContext) error {
	var config SendMessageConfiguration
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return fmt.Errorf("failed to decode configuration: %w", err)
	}

	if config.Text == "" {
		return errors.New("text is required")
	}

	return nil
}

func (c *SendMessage) Execute(ctx core.ExecutionContext) error {
	var config SendMessageConfiguration
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return fmt.Errorf("failed to decode configuration: %w", err)
	}

	if config.Text == "" {
		return errors.New("text is required")
	}

	webhookURLBytes, err := ctx.Integration.GetConfig("webhookUrl")
	if err != nil {
		return errors.New("webhookUrl is required")
	}

	webhookURL := string(webhookURLBytes)
	if webhookURL == "" {
		return errors.New("webhookUrl is required")
	}

	message, err := PostMessage(ctx.HTTP, webhookURL, config.Text, config.ThreadKey)
	if err != nil {
		return fmt.Errorf("failed to send Google Chat message: %w", err)
	}

	return ctx.ExecutionState.Emit(
		core.DefaultOutputChannel.Name,
		"googlechat.message.sent",
		[]any{map[string]any{
			"name":   message.Name,
			"text":   message.Text,
			"thread": threadName(message.Thread),
		}},
	)
}

func threadName(thread *Thread) string {
	if thread == nil {
		return ""
	}
	return thread.Name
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
