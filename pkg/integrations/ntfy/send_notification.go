package ntfy

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

type SendNotification struct{}

type SendNotificationConfiguration struct {
	Topic    string `json:"topic" mapstructure:"topic"`
	Message  string `json:"message" mapstructure:"message"`
	Title    string `json:"title" mapstructure:"title"`
	Priority string `json:"priority" mapstructure:"priority"`
	Tags     string `json:"tags" mapstructure:"tags"`
	ClickURL string `json:"clickURL" mapstructure:"clickURL"`
}

func (s *SendNotification) Name() string {
	return "ntfy.sendNotification"
}

func (s *SendNotification) Label() string {
	return "Send Notification"
}

func (s *SendNotification) Description() string {
	return "Send a push notification to an ntfy topic"
}

func (s *SendNotification) Documentation() string {
	return `The Send Notification component publishes a push notification to an ntfy topic.

## Use Cases

- **CI alerts**: Notify a phone when a workflow run fails
- **Cron monitoring**: Send an alert when a scheduled job does not complete
- **Homelab monitoring**: Send status messages to a self-hosted ntfy server
- **Workflow updates**: Send short status updates to a team topic

## Configuration

- **Topic**: ntfy topic to publish the notification to (supports expressions)
- **Message**: Notification body text (required, supports expressions)
- **Title**: Optional notification title
- **Priority**: Optional priority from 1 (minimum) to 5 (urgent). The default is 3
- **Tags**: Optional comma-separated list of ntfy tags
- **Click URL**: Optional URL opened when the notification is clicked

## Headers

The component maps configuration values to ntfy publish headers:

- **Title** header from the Title field
- **Priority** header from the Priority field
- **Tags** header from the Tags field
- **Click** header from the Click URL field

## Output

Returns the notification details and the ntfy publish response, including the notification ID when the server returns one.`
}

func (s *SendNotification) Icon() string {
	return "bell"
}

func (s *SendNotification) Color() string {
	return "blue"
}

func (s *SendNotification) OutputChannels(configuration any) []core.OutputChannel {
	return []core.OutputChannel{core.DefaultOutputChannel}
}

func (s *SendNotification) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:        "topic",
			Label:       "Topic",
			Type:        configuration.FieldTypeString,
			Required:    true,
			Description: "ntfy topic to publish the notification to",
		},
		{
			Name:        "message",
			Label:       "Message",
			Type:        configuration.FieldTypeText,
			Required:    true,
			Description: "Notification body text",
		},
		{
			Name:        "title",
			Label:       "Title",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Description: "Optional notification title",
		},
		{
			Name:     "priority",
			Label:    "Priority",
			Type:     configuration.FieldTypeSelect,
			Required: false,
			Default:  "3",
			TypeOptions: &configuration.TypeOptions{
				Select: &configuration.SelectTypeOptions{
					Options: []configuration.FieldOption{
						{Label: "1 - Minimum", Value: "1"},
						{Label: "2 - Low", Value: "2"},
						{Label: "3 - Default", Value: "3"},
						{Label: "4 - High", Value: "4"},
						{Label: "5 - Urgent", Value: "5"},
					},
				},
			},
			Description: "Notification priority from 1 (minimum) to 5 (urgent)",
		},
		{
			Name:        "tags",
			Label:       "Tags",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Description: "Optional comma-separated list of ntfy tags, such as warning,rotating_light",
		},
		{
			Name:        "clickURL",
			Label:       "Click URL",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Description: "Optional URL opened when the notification is clicked",
		},
	}
}

func (s *SendNotification) Setup(ctx core.SetupContext) error {
	spec := SendNotificationConfiguration{}
	if err := mapstructure.Decode(ctx.Configuration, &spec); err != nil {
		return fmt.Errorf("failed to decode configuration: %w", err)
	}

	if strings.TrimSpace(spec.Topic) == "" {
		return fmt.Errorf("topic is required")
	}

	if strings.TrimSpace(spec.Message) == "" {
		return fmt.Errorf("message is required")
	}

	if spec.Priority != "" && parsePriority(spec.Priority) == 0 {
		return fmt.Errorf("priority must be between 1 and 5")
	}

	return nil
}

func (s *SendNotification) Execute(ctx core.ExecutionContext) error {
	spec := SendNotificationConfiguration{}
	if err := mapstructure.Decode(ctx.Configuration, &spec); err != nil {
		return fmt.Errorf("failed to decode configuration: %w", err)
	}

	if strings.TrimSpace(spec.Topic) == "" {
		return fmt.Errorf("topic is required")
	}

	if strings.TrimSpace(spec.Message) == "" {
		return fmt.Errorf("message is required")
	}

	client, err := NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return fmt.Errorf("failed to create ntfy client: %w", err)
	}

	result, err := client.Publish(Notification{
		Topic:    spec.Topic,
		Message:  spec.Message,
		Title:    spec.Title,
		Priority: spec.Priority,
		Tags:     spec.Tags,
		ClickURL: spec.ClickURL,
	})
	if err != nil {
		return fmt.Errorf("failed to send notification: %w", err)
	}

	payload := map[string]any{
		"topic":   spec.Topic,
		"message": spec.Message,
	}
	if spec.Title != "" {
		payload["title"] = spec.Title
	}
	if spec.Priority != "" {
		payload["priority"] = spec.Priority
	}
	if spec.Tags != "" {
		payload["tags"] = spec.Tags
	}
	if spec.ClickURL != "" {
		payload["clickURL"] = spec.ClickURL
	}
	if result != nil {
		if result.ID != "" {
			payload["id"] = result.ID
		}
		if result.Time != 0 {
			payload["time"] = result.Time
		}
		if result.Event != "" {
			payload["event"] = result.Event
		}
	}

	return ctx.ExecutionState.Emit(
		core.DefaultOutputChannel.Name,
		"ntfy.notification.sent",
		[]any{payload},
	)
}

func (s *SendNotification) Cancel(ctx core.ExecutionContext) error {
	return nil
}

func (s *SendNotification) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return http.StatusOK, nil, nil
}

func (s *SendNotification) Cleanup(ctx core.SetupContext) error {
	return nil
}

func (s *SendNotification) Hooks() []core.Hook {
	return []core.Hook{}
}

func (s *SendNotification) HandleHook(ctx core.ActionHookContext) error {
	return nil
}
