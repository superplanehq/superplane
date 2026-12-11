package floo

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

const (
	SandboxPayloadType        = "floo.sandbox"
	CreateSandboxPollInterval = 5 * time.Second
	CreateSandboxTimeout      = 5 * time.Minute
)

type CreateSandbox struct{}

type CreateSandboxSpec struct {
	Name    string        `json:"name,omitempty"`
	Timeout int           `json:"timeout,omitempty"`
	Env     []EnvVariable `json:"env,omitempty"`
}

type CreateSandboxMetadata struct {
	SandboxID string `json:"sandboxId" mapstructure:"sandboxId"`
	StartedAt int64  `json:"startedAt" mapstructure:"startedAt"`
}

type EnvVariable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

func (c *CreateSandbox) Name() string {
	return "floo.createSandbox"
}

func (c *CreateSandbox) Label() string {
	return "Create Sandbox"
}

func (c *CreateSandbox) Description() string {
	return "Create an isolated sandbox environment for code execution"
}

func (c *CreateSandbox) Documentation() string {
	return `The Create Sandbox component creates an isolated Floo environment for executing code safely.

## Use Cases

- **AI code execution**: Run AI-generated code in a secure sandbox
- **Code testing**: Test untrusted code without affecting your infrastructure
- **Development environments**: Create ephemeral development environments

## Common Pattern

1. Add a **Create Sandbox** node. Its output includes the sandbox ID that downstream nodes need:
` + "```json" + `
{
  "data": {
    "id": "sandbox-abc123def456",
    "state": "started"
  },
  "type": "floo.sandbox"
}
` + "```" + `

2. Run commands in the sandbox through your agent tooling, referencing the sandbox by ID:
` + "```text" + `
{{ previous().data.id }}
` + "```" + `

3. Add **Delete Sandbox** at the end of the flow and use the same sandbox reference:
` + "```text" + `
{{ $["Create Sandbox"].data.id }}
` + "```" + `

## Configuration

- **Name**: Name for the sandbox (optional)
- **Timeout**: Time in seconds before the sandbox ends (optional)
- **Environment Variables**: Key-value pairs to set as environment variables in the sandbox

## Output

Returns the sandbox information including:
- **id**: The unique sandbox identifier (use this in subsequent delete operations)
- **state**: The current state of the sandbox (e.g., "started")

## Notes

- The component polls the sandbox state until it reaches "started"
- Each sandbox is fully isolated
- Remember to delete sandboxes when done to free resources`
}

func (c *CreateSandbox) Icon() string {
	return "floo"
}

func (c *CreateSandbox) Color() string {
	return "orange"
}

func (c *CreateSandbox) ExampleOutput() map[string]any {
	return map[string]any{
		"type": SandboxPayloadType,
		"data": map[string]any{
			"id":    "sandbox-abc123def456",
			"state": "started",
		},
	}
}

func (c *CreateSandbox) OutputChannels(configuration any) []core.OutputChannel {
	return []core.OutputChannel{core.DefaultOutputChannel}
}

func (c *CreateSandbox) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:        "name",
			Label:       "Name",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Description: "Name for the sandbox",
		},
		{
			Name:        "timeout",
			Label:       "Timeout",
			Type:        configuration.FieldTypeNumber,
			Required:    false,
			Description: "Time in seconds before the sandbox ends",
			Default:     300,
		},
		{
			Name:  "env",
			Label: "Environment Variables",
			Type:  configuration.FieldTypeList,
			TypeOptions: &configuration.TypeOptions{
				List: &configuration.ListTypeOptions{
					ItemLabel: "Variable",
					ItemDefinition: &configuration.ListItemDefinition{
						Type: configuration.FieldTypeObject,
						Schema: []configuration.Field{
							{
								Name:     "name",
								Label:    "Name",
								Type:     configuration.FieldTypeString,
								Required: true,
							},
							{
								Name:     "value",
								Label:    "Value",
								Type:     configuration.FieldTypeString,
								Required: true,
							},
						},
					},
				},
			},
			Required:    false,
			Description: "Environment variables to set in the sandbox",
		},
	}
}

func (c *CreateSandbox) Setup(ctx core.SetupContext) error {
	spec := CreateSandboxSpec{}
	if err := mapstructure.Decode(ctx.Configuration, &spec); err != nil {
		return fmt.Errorf("failed to decode configuration: %v", err)
	}

	if spec.Name != "" && strings.TrimSpace(spec.Name) == "" {
		return fmt.Errorf("name must not be empty if provided")
	}

	if spec.Timeout < 0 {
		return fmt.Errorf("timeout cannot be negative")
	}

	return nil
}

func (c *CreateSandbox) Execute(ctx core.ExecutionContext) error {
	spec := CreateSandboxSpec{}
	if err := mapstructure.Decode(ctx.Configuration, &spec); err != nil {
		return fmt.Errorf("failed to decode configuration: %v", err)
	}

	client, err := NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return fmt.Errorf("failed to create client: %v", err)
	}

	var envMap map[string]string
	if len(spec.Env) > 0 {
		envMap = make(map[string]string, len(spec.Env))
		for _, e := range spec.Env {
			envMap[e.Name] = e.Value
		}
	}

	req := &CreateSandboxRequest{
		Name:    spec.Name,
		Timeout: spec.Timeout,
		Env:     envMap,
	}

	sandbox, err := client.CreateSandbox(req)
	if err != nil {
		return fmt.Errorf("failed to create sandbox: %v", err)
	}

	metadata := CreateSandboxMetadata{
		SandboxID: sandbox.ID,
		StartedAt: time.Now().UnixNano(),
	}

	if err := ctx.Metadata.Set(metadata); err != nil {
		return err
	}

	return ctx.Requests.ScheduleActionCall("poll", map[string]any{}, CreateSandboxPollInterval)
}

func (c *CreateSandbox) Cancel(ctx core.ExecutionContext) error {
	return nil
}

func (c *CreateSandbox) Hooks() []core.Hook {
	return []core.Hook{
		{Name: "poll", Type: core.HookTypeInternal},
	}
}

func (c *CreateSandbox) HandleHook(ctx core.ActionHookContext) error {
	if ctx.Name == "poll" {
		return c.poll(ctx)
	}
	return fmt.Errorf("unknown action: %s", ctx.Name)
}

func (c *CreateSandbox) poll(ctx core.ActionHookContext) error {
	if ctx.ExecutionState.IsFinished() {
		return nil
	}

	var metadata CreateSandboxMetadata
	if err := mapstructure.Decode(ctx.Metadata.Get(), &metadata); err != nil {
		return fmt.Errorf("failed to decode metadata: %v", err)
	}

	if time.Since(time.Unix(0, metadata.StartedAt)) > CreateSandboxTimeout {
		return fmt.Errorf("sandbox %s timed out waiting to start", metadata.SandboxID)
	}

	client, err := NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return err
	}

	sandbox, err := client.GetSandbox(metadata.SandboxID)
	if err != nil {
		return ctx.Requests.ScheduleActionCall("poll", map[string]any{}, CreateSandboxPollInterval)
	}

	switch sandbox.State {
	case "", "started", "running", "ready":
		return ctx.ExecutionState.Emit(
			core.DefaultOutputChannel.Name,
			SandboxPayloadType,
			[]any{sandbox},
		)
	case "error", "failed":
		return fmt.Errorf("sandbox %s failed to start", metadata.SandboxID)
	default:
		return ctx.Requests.ScheduleActionCall("poll", map[string]any{}, CreateSandboxPollInterval)
	}
}

func (c *CreateSandbox) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return http.StatusOK, nil, nil
}

func (c *CreateSandbox) Cleanup(ctx core.SetupContext) error {
	return nil
}
