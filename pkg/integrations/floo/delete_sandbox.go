package floo

import (
	"fmt"
	"net/http"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

const DeleteSandboxPayloadType = "floo.delete.response"

type DeleteSandbox struct{}

type DeleteSandboxSpec struct {
	Sandbox string `json:"sandbox"`
}

type DeleteSandboxPayload struct {
	Deleted bool   `json:"deleted"`
	ID      string `json:"id"`
}

func (d *DeleteSandbox) Name() string {
	return "floo.deleteSandbox"
}

func (d *DeleteSandbox) Label() string {
	return "Delete Sandbox"
}

func (d *DeleteSandbox) Description() string {
	return "Delete a sandbox environment"
}

func (d *DeleteSandbox) Documentation() string {
	return `The Delete Sandbox component removes an existing Floo sandbox.

## Use Cases

- **Resource cleanup**: Delete sandboxes after code execution is complete
- **Cost management**: Remove unused sandboxes to free resources
- **Workflow cleanup**: Clean up sandboxes at the end of automation workflows

## Configuration

- **Sandbox**: The ID of the sandbox to delete. If this node runs immediately after **Create Sandbox**, use ` + "`" + `{{ previous().data.id }}` + "`" + `. If it runs later in the flow, use ` + "`" + `{{ $["Create Sandbox"].data.id }}` + "`" + ` so the cleanup step still points to the original sandbox.

## Output

Returns deletion confirmation including:
- **deleted**: Boolean indicating successful deletion
- **id**: The ID of the deleted sandbox

## Notes

- Always delete sandboxes when they are no longer needed
- Sandboxes end after the configured timeout, but explicit deletion frees resources immediately`
}

func (d *DeleteSandbox) Icon() string {
	return "floo"
}

func (d *DeleteSandbox) Color() string {
	return "orange"
}

func (d *DeleteSandbox) ExampleOutput() map[string]any {
	return map[string]any{
		"type": DeleteSandboxPayloadType,
		"data": map[string]any{
			"deleted": true,
			"id":      "sandbox-abc123def456",
		},
	}
}

func (d *DeleteSandbox) OutputChannels(configuration any) []core.OutputChannel {
	return []core.OutputChannel{core.DefaultOutputChannel}
}

func (d *DeleteSandbox) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:        "sandbox",
			Label:       "Sandbox",
			Type:        configuration.FieldTypeIntegrationResource,
			Required:    true,
			Description: "The ID of the sandbox to delete",
			TypeOptions: &configuration.TypeOptions{
				Resource: &configuration.ResourceTypeOptions{
					Type: "sandbox",
				},
			},
		},
	}
}

func (d *DeleteSandbox) Setup(ctx core.SetupContext) error {
	spec := DeleteSandboxSpec{}
	if err := mapstructure.Decode(ctx.Configuration, &spec); err != nil {
		return fmt.Errorf("failed to decode configuration: %v", err)
	}

	if spec.Sandbox == "" {
		return fmt.Errorf("sandbox is required")
	}

	return nil
}

func (d *DeleteSandbox) Execute(ctx core.ExecutionContext) error {
	spec := DeleteSandboxSpec{}
	if err := mapstructure.Decode(ctx.Configuration, &spec); err != nil {
		return fmt.Errorf("failed to decode configuration: %v", err)
	}

	client, err := NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return fmt.Errorf("failed to create client: %v", err)
	}

	err = client.DeleteSandbox(spec.Sandbox)
	if err != nil {
		return fmt.Errorf("failed to delete sandbox: %v", err)
	}

	payload := DeleteSandboxPayload{
		Deleted: true,
		ID:      spec.Sandbox,
	}

	return ctx.ExecutionState.Emit(
		core.DefaultOutputChannel.Name,
		DeleteSandboxPayloadType,
		[]any{payload},
	)
}

func (d *DeleteSandbox) Cancel(ctx core.ExecutionContext) error {
	return nil
}

func (d *DeleteSandbox) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return http.StatusOK, nil, nil
}

func (d *DeleteSandbox) Cleanup(ctx core.SetupContext) error {
	return nil
}

func (d *DeleteSandbox) Hooks() []core.Hook {
	return []core.Hook{}
}

func (d *DeleteSandbox) HandleHook(ctx core.ActionHookContext) error {
	return nil
}
