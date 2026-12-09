package floo

import (
	"fmt"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/registry"
)

func init() {
	registry.RegisterIntegration("floo", &Floo{})
}

type Floo struct{}

type Configuration struct {
	APIKey  string `json:"apiKey"`
	BaseURL string `json:"baseURL"`
}

type Metadata struct {
}

func (f *Floo) Name() string {
	return "floo"
}

func (f *Floo) Label() string {
	return "Floo"
}

func (f *Floo) Icon() string {
	return "floo"
}

func (f *Floo) Description() string {
	return "Execute code in isolated Floo sandbox environments"
}

func (f *Floo) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:        "apiKey",
			Label:       "API Key",
			Type:        configuration.FieldTypeString,
			Required:    true,
			Sensitive:   true,
			Description: "Floo API key (the value of your FLOO_KEY)",
		},
		{
			Name:        "baseURL",
			Label:       "Base URL",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Default:     defaultBaseURL,
			Description: "API base URL",
		},
	}
}

func (f *Floo) Actions() []core.Action {
	return []core.Action{
		&CreateSandbox{},
		&DeleteSandbox{},
	}
}

func (f *Floo) Triggers() []core.Trigger {
	return []core.Trigger{}
}

func (f *Floo) Instructions() string {
	return ""
}

func (f *Floo) Sync(ctx core.SyncContext) error {
	config := Configuration{}
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return fmt.Errorf("failed to decode configuration: %v", err)
	}

	if config.APIKey == "" {
		return fmt.Errorf("apiKey is required")
	}

	client, err := NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return err
	}

	if err := client.Verify(); err != nil {
		return err
	}

	ctx.Integration.SetMetadata(Metadata{})
	ctx.Integration.Ready()
	return nil
}

func (f *Floo) Cleanup(ctx core.IntegrationCleanupContext) error {
	return nil
}

func (f *Floo) HandleRequest(ctx core.HTTPRequestContext) {
	// no-op - Floo does not emit external events
}

func (f *Floo) ListResources(resourceType string, ctx core.ListResourcesContext) ([]core.IntegrationResource, error) {
	switch resourceType {
	case "sandbox":
		client, err := NewClient(ctx.HTTP, ctx.Integration)
		if err != nil {
			return nil, err
		}

		sandboxes, err := client.ListSandboxes()
		if err != nil {
			return nil, err
		}

		resources := make([]core.IntegrationResource, 0, len(sandboxes))
		for _, s := range sandboxes {
			resources = append(resources, core.IntegrationResource{
				Type: resourceType,
				Name: s.ID,
				ID:   s.ID,
			})
		}

		return resources, nil
	default:
		return []core.IntegrationResource{}, nil
	}
}

func (f *Floo) Hooks() []core.Hook {
	return []core.Hook{}
}

func (f *Floo) HandleHook(ctx core.IntegrationHookContext) error {
	return nil
}
