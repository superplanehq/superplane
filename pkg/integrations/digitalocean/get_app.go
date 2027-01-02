package digitalocean

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

type GetApp struct{}

type GetAppSpec struct {
	App string `json:"app" mapstructure:"app"`
}

func (g *GetApp) Name() string {
	return "digitalocean.getApp"
}

func (g *GetApp) Label() string {
	return "Get App"
}

func (g *GetApp) Description() string {
	return "Fetch details of a DigitalOcean App Platform application by ID"
}

func (g *GetApp) Documentation() string {
	return `The Get App component retrieves detailed information about a specific DigitalOcean App Platform application.

## Use Cases

- **Status checks**: Verify app state and deployment status before performing operations
- **Information retrieval**: Get current app configuration, URLs, and deployment details
- **Pre-flight validation**: Check app exists before operations like update or delete
- **Monitoring**: Track app configuration, active deployments, and ingress URLs
- **Integration workflows**: Retrieve app details for use in downstream workflow steps

## Configuration

- **App ID**: The unique identifier of the app to retrieve (required)

## Output

Returns the app object including:
- **id**: The unique app ID
- **spec.name**: The app name
- **default_ingress**: The default ingress URL
- **live_url**: The live URL for the app
- **region**: The region where the app is deployed
- **active_deployment**: Information about the active deployment
- **in_progress_deployment**: Information about any in-progress deployment
- **spec**: App specification with services, workers, jobs, static sites, databases, and configuration

The output omits environment variable values from the app and deployment specifications.
It keeps each variable's name, scope, and type when present.

## Notes

- The app ID can be obtained from the output of the Create App component or from the DigitalOcean dashboard
- The component returns the current state of the app, including all deployed components
- Use this component to verify deployment status before performing updates or other operations`
}

func (g *GetApp) Icon() string {
	return "info"
}

func (g *GetApp) Color() string {
	return "gray"
}

func (g *GetApp) OutputChannels(configuration any) []core.OutputChannel {
	return []core.OutputChannel{core.DefaultOutputChannel}
}

func (g *GetApp) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:        "app",
			Label:       "App",
			Type:        configuration.FieldTypeIntegrationResource,
			Required:    true,
			Description: "The ID of the app to retrieve",
			Placeholder: "Select app",
			TypeOptions: &configuration.TypeOptions{
				Resource: &configuration.ResourceTypeOptions{
					Type:           "app",
					UseNameAsValue: false,
				},
			},
		},
	}
}

func (g *GetApp) Setup(ctx core.SetupContext) error {
	spec := GetAppSpec{}
	err := mapstructure.Decode(ctx.Configuration, &spec)
	if err != nil {
		return fmt.Errorf("error decoding configuration: %v", err)
	}

	if spec.App == "" {
		return errors.New("app ID is required")
	}

	err = resolveAppMetadata(ctx, spec.App)
	if err != nil {
		return fmt.Errorf("error resolving app metadata: %v", err)
	}

	return nil
}

func (g *GetApp) Execute(ctx core.ExecutionContext) error {
	spec := GetAppSpec{}
	err := mapstructure.Decode(ctx.Configuration, &spec)
	if err != nil {
		return fmt.Errorf("error decoding configuration: %v", err)
	}

	client, err := NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return fmt.Errorf("error creating client: %v", err)
	}

	app, err := client.GetApp(spec.App)
	if err != nil {
		return fmt.Errorf("failed to get app: %v", err)
	}

	output, err := sanitizedAppOutput(app)
	if err != nil {
		return err
	}

	return ctx.ExecutionState.Emit(
		core.DefaultOutputChannel.Name,
		"digitalocean.app.fetched",
		[]any{output},
	)
}

func sanitizedAppOutput(app *App) (map[string]any, error) {
	// Keep the provider model intact for operations that write the spec back.
	encoded, err := json.Marshal(app)
	if err != nil {
		return nil, fmt.Errorf("failed to encode app output: %w", err)
	}

	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	var output map[string]any
	if err := decoder.Decode(&output); err != nil {
		return nil, fmt.Errorf("failed to decode app output: %w", err)
	}
	removeAppEnvValues(output)
	return output, nil
}

func removeAppEnvValues(node any) {
	switch node := node.(type) {
	case map[string]any:
		if envs, ok := node["envs"].([]any); ok {
			for _, env := range envs {
				if variable, ok := env.(map[string]any); ok {
					delete(variable, "value")
				}
			}
		}
		for _, child := range node {
			removeAppEnvValues(child)
		}
	case []any:
		for _, child := range node {
			removeAppEnvValues(child)
		}
	}
}

func (g *GetApp) Cancel(ctx core.ExecutionContext) error {
	return nil
}

func (g *GetApp) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return http.StatusOK, nil, nil
}

func (g *GetApp) Cleanup(ctx core.SetupContext) error {
	return nil
}

func (g *GetApp) Hooks() []core.Hook {
	return []core.Hook{}
}

func (g *GetApp) HandleHook(ctx core.ActionHookContext) error {
	return nil
}
