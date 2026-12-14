package datadog

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

type CreateEvent struct{}

type CreateEventSpec struct {
	Title     string `json:"title"`
	Text      string `json:"text"`
	AlertType string `json:"alertType"`
	Priority  string `json:"priority"`
	Tags      string `json:"tags"`
}

func (c *CreateEvent) Name() string {
	return "datadog.createEvent"
}

func (c *CreateEvent) Label() string {
	return "Create Event"
}

func (c *CreateEvent) Description() string {
	return "Create a new event in Datadog"
}

func (c *CreateEvent) Icon() string {
	return "chart-bar"
}

func (c *CreateEvent) Color() string {
	return "gray"
}

func (c *CreateEvent) Documentation() string {
	return `The Create Event component creates a new event in Datadog.

## Use Cases

- **Deployment tracking**: Log deployment events to correlate with metrics
- **Incident annotation**: Add context to incidents with custom events
- **Workflow notifications**: Create events to track workflow execution milestones

## Outputs

The component emits an event containing:
- ` + "`id`" + `: The unique identifier of the created event
- ` + "`title`" + `: The event title
- ` + "`text`" + `: The event body
- ` + "`date_happened`" + `: Unix timestamp when the event occurred
- ` + "`alert_type`" + `: The severity level (info, warning, error, success)
- ` + "`priority`" + `: Event priority (normal, low)
- ` + "`tags`" + `: Array of tags attached to the event
- ` + "`url`" + `: Link to view the event in Datadog
`
}

func (c *CreateEvent) OutputChannels(configuration any) []core.OutputChannel {
	return []core.OutputChannel{core.DefaultOutputChannel}
}

func (c *CreateEvent) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:        "title",
			Label:       "Event Title",
			Type:        configuration.FieldTypeString,
			Required:    true,
			Description: "The title of the event (max 100 characters)",
		},
		{
			Name:        "text",
			Label:       "Event Text",
			Type:        configuration.FieldTypeText,
			Required:    true,
			Description: "The body of the event (supports markdown)",
		},
		{
			Name:     "alertType",
			Label:    "Alert Type",
			Type:     configuration.FieldTypeSelect,
			Required: false,
			Default:  "info",
			TypeOptions: &configuration.TypeOptions{
				Select: &configuration.SelectTypeOptions{
					Options: []configuration.FieldOption{
						{Label: "Info", Value: "info"},
						{Label: "Warning", Value: "warning"},
						{Label: "Error", Value: "error"},
						{Label: "Success", Value: "success"},
					},
				},
			},
		},
		{
			Name:     "priority",
			Label:    "Priority",
			Type:     configuration.FieldTypeSelect,
			Required: false,
			Default:  "normal",
			TypeOptions: &configuration.TypeOptions{
				Select: &configuration.SelectTypeOptions{
					Options: []configuration.FieldOption{
						{Label: "Normal", Value: "normal"},
						{Label: "Low", Value: "low"},
					},
				},
			},
		},
		{
			Name:        "tags",
			Label:       "Tags",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Description: "Comma-separated list of tags (e.g., env:prod,service:web)",
			Placeholder: "env:prod,service:web",
		},
	}
}

func (c *CreateEvent) Setup(ctx core.SetupContext) error {
	spec := CreateEventSpec{}
	err := mapstructure.Decode(ctx.Configuration, &spec)
	if err != nil {
		return fmt.Errorf("error decoding configuration: %v", err)
	}

	if spec.Title == "" {
		return errors.New("title is required")
	}

	if spec.Text == "" {
		return errors.New("text is required")
	}

	return nil
}

func (c *CreateEvent) Execute(ctx core.ExecutionContext) error {
	req, err := eventRequest(ctx.Configuration)
	if err != nil {
		return err
	}
	client, err := NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return fmt.Errorf("error creating client: %w", err)
	}
	event, err := client.CreateEvent(req)
	if err != nil {
		return fmt.Errorf("failed to create event: %w", err)
	}
	return ctx.ExecutionState.Emit(core.DefaultOutputChannel.Name, "datadog.event", []any{eventToMap(event)})
}

func (*CreateEvent) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{Description: "Submit an event to Datadog. Use getEvent to check when it is available.",
		OutputSchema: core.ObjectCallSchema("DatadogEventReceipt", object{"id": stringSchema, "accepted": boolSchema}, "id", "accepted")}
}

func (*CreateEvent) Call(ctx core.ActionCallContext) (any, error) {
	req, err := eventRequest(ctx.Configuration)
	if err != nil {
		return nil, err
	}
	if utf8.RuneCountInString(req.Title) > 100 || utf8.RuneCountInString(req.Text) > 4000 {
		return nil, invalidInput("Use at most 100 characters for the title and 4000 for the text.")
	}
	if len(req.Tags) > 100 {
		return nil, invalidInput("Supply at most 100 event tags.")
	}
	for _, tag := range req.Tags {
		if utf8.RuneCountInString(tag) > 200 {
			return nil, invalidInput("Use at most 200 characters per event tag.")
		}
	}
	client, err := newRunnerClient(ctx)
	if err != nil {
		return nil, err
	}
	return client.submitEvent(req)
}

func eventRequest(configuration any) (CreateEventRequest, error) {
	spec := CreateEventSpec{}
	err := mapstructure.Decode(configuration, &spec)
	if err != nil {
		return CreateEventRequest{}, fmt.Errorf("error decoding configuration: %w", err)
	}
	return CreateEventRequest{
		Title:     spec.Title,
		Text:      spec.Text,
		AlertType: spec.AlertType,
		Priority:  spec.Priority,
		Tags:      parseTags(spec.Tags),
	}, nil
}

func (c *CreateEvent) Cancel(ctx core.ExecutionContext) error {
	return nil
}

func (c *CreateEvent) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return http.StatusOK, nil, nil
}

func eventToMap(event *Event) map[string]any {
	return map[string]any{
		"id":            event.ID,
		"title":         event.Title,
		"text":          event.Text,
		"date_happened": event.DateHappened,
		"alert_type":    event.AlertType,
		"priority":      event.Priority,
		"tags":          event.Tags,
		"url":           event.URL,
	}
}

func parseTags(tags string) []string {
	var result []string
	for _, tag := range strings.Split(tags, ",") {
		trimmed := strings.TrimSpace(tag)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

func (c *CreateEvent) Cleanup(ctx core.SetupContext) error {
	return nil
}

func (c *CreateEvent) Hooks() []core.Hook {
	return []core.Hook{}
}

func (c *CreateEvent) HandleHook(ctx core.ActionHookContext) error {
	return nil
}
