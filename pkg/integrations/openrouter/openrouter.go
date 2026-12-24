package openrouter

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/registry"
)

const Name = "openrouter"

const connectDescription = `Connect your OpenRouter account.

You will be sent to OpenRouter to approve the connection, and an API key will be issued back to SuperPlane automatically. Nothing needs to be copied by hand.`

func init() {
	registry.RegisterIntegration(Name, &OpenRouter{})
}

const (
	ResourceTypeModel    = "model"
	ResourceTypeProvider = "provider"
)

type OpenRouter struct{}

type Configuration struct {
	ManagementKey string `json:"managementKey"`
}

func (o *OpenRouter) Name() string {
	return Name
}

func (o *OpenRouter) Label() string {
	return "OpenRouter"
}

func (o *OpenRouter) Icon() string {
	return "openrouter"
}

func (o *OpenRouter) Description() string {
	return "Run prompts across hundreds of models through OpenRouter"
}

func (o *OpenRouter) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:        "managementKey",
			Label:       "Provisioning API Key",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Sensitive:   true,
			Description: "Only needed for Get Credits. OpenRouter's OAuth cannot issue a provisioning key, so this one is entered by hand.",
		},
	}
}

func (o *OpenRouter) Actions() []core.Action {
	return []core.Action{
		&ChatCompletion{},
		&GetCredits{},
	}
}

func (o *OpenRouter) Triggers() []core.Trigger {
	return []core.Trigger{}
}

func (o *OpenRouter) Instructions() string {
	return `## Connecting

Connection to OpenRouter is done through OAuth. Clicking connect will guide you through the process.

You need an OpenRouter account with credits available. Free model variants (IDs ending in ` + "`:free`" + `) draw from a shared upstream pool and are rate limited independently of your balance.

## Provisioning API Key (optional)

Only required by the **Get Credits** component. OpenRouter's OAuth only issues keys for calling models, so this one is created and pasted by hand.

Create one at [Provisioning Keys](https://openrouter.ai/settings/provisioning-keys) and paste it below.

- Provisioning keys read account credits and manage keys, but cannot call model endpoints.
- Leave it empty if you only use Chat Completion.`
}

func (o *OpenRouter) Cleanup(ctx core.IntegrationCleanupContext) error {
	return nil
}

func (o *OpenRouter) Sync(ctx core.SyncContext) error {
	config := Configuration{}
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return fmt.Errorf("failed to decode configuration: %v", err)
	}

	//
	// Without a key, send the user through OpenRouter's OAuth consent screen.
	// The key is issued there rather than pasted in.
	//
	// A read failure must not be treated as "not connected": that would restart
	// the flow and disconnect a working integration over a transient error.
	//
	apiKey, err := findSecret(ctx.Integration, SecretAPIKey)
	if err != nil {
		return fmt.Errorf("failed to read integration secrets: %v", err)
	}

	if apiKey == "" {
		return requestAuthorization(ctx)
	}

	client, err := NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return err
	}

	if err := client.Verify(); err != nil {
		return err
	}

	// The provisioning key is only used by Get Credits, so a failed verification
	// must not block Chat Completion from becoming ready.
	if config.ManagementKey != "" {
		if err := client.VerifyManagement(); err != nil && ctx.Logger != nil {
			ctx.Logger.Warnf("provisioning key verification failed: %v", err)
		}
	}

	ctx.Integration.RemoveBrowserAction()
	ctx.Integration.Ready()
	return nil
}

// requestAuthorization starts the PKCE flow: it mints a verifier, stores it, and
// points the user at OpenRouter's consent screen.
func requestAuthorization(ctx core.SyncContext) error {
	if ctx.ActorUserID == "" {
		return nil
	}

	consent, err := ReadConsent(ctx.Integration.GetMetadata())
	if err != nil {
		return fmt.Errorf("failed to read OpenRouter consent")
	}

	if consent.Pending() {
		return nil
	}

	verifier, err := newCodeVerifier()
	if err != nil {
		return fmt.Errorf("failed to generate code verifier: %w", err)
	}
	if err := ctx.Integration.SetSecret(SecretCodeVerifier, []byte(verifier)); err != nil {
		return fmt.Errorf("failed to store code verifier")
	}

	ctx.Integration.SetMetadata(Consent{AttemptID: uuid.NewString(), StartedBy: ctx.ActorUserID})
	ctx.Integration.NewBrowserAction(core.BrowserAction{
		Description: connectDescription,
		URL:         fmt.Sprintf("%s/api/v1/integrations/%s/openrouter/authorize", ctx.BaseURL, ctx.Integration.ID()),
		Method:      http.MethodGet,
	})

	return nil
}

func (o *OpenRouter) HandleRequest(ctx core.HTTPRequestContext) {
	// OpenRouter consent requires the authenticated browser handler.
	http.NotFound(ctx.Response, ctx.Request)
}

// ResourceTypeAgentModel lists models available to the connected key that support tools.
const ResourceTypeAgentModel = "agentModel"

func (o *OpenRouter) ListResources(resourceType string, ctx core.ListResourcesContext) ([]core.IntegrationResource, error) {
	switch resourceType {
	case ResourceTypeModel, ResourceTypeAgentModel:
		client, err := NewClient(ctx.HTTP, ctx.Integration)
		if err != nil {
			return nil, err
		}

		var models []Model
		if resourceType == ResourceTypeAgentModel {
			models, err = client.ListAgentModels()
		} else {
			models, err = client.ListModels()
		}
		if err != nil {
			return nil, err
		}

		resources := make([]core.IntegrationResource, 0, len(models))
		for _, model := range models {
			if model.ID == "" {
				continue
			}

			resources = append(resources, core.IntegrationResource{
				Type: resourceType,
				Name: model.ID,
				ID:   model.ID,
			})
		}
		return resources, nil

	case ResourceTypeProvider:
		client, err := NewClient(ctx.HTTP, ctx.Integration)
		if err != nil {
			return nil, err
		}

		// Narrow the list to the providers actually serving the selected model,
		// since routing to one that does not serve it fails the request.
		if model := ctx.Parameters["model"]; model != "" {
			endpoints, err := client.ListModelEndpoints(model)
			if err != nil {
				return nil, err
			}
			return providerResourcesFromEndpoints(endpoints), nil
		}

		providers, err := client.ListProviders()
		if err != nil {
			return nil, err
		}

		resources := make([]core.IntegrationResource, 0, len(providers))
		for _, provider := range providers {
			if provider.Slug == "" {
				continue
			}

			resources = append(resources, core.IntegrationResource{
				Type: resourceType,
				Name: provider.Name,
				ID:   provider.Slug,
			})
		}
		return resources, nil
	}

	return []core.IntegrationResource{}, nil
}

// providerResourcesFromEndpoints reduces a model's endpoints to the distinct
// provider slugs routing accepts. A provider can serve the same model from
// several regions, which carry a region suffix on the tag (e.g.
// "azure/swedencentral") that routing does not take.
func providerResourcesFromEndpoints(endpoints []ModelEndpoint) []core.IntegrationResource {
	resources := make([]core.IntegrationResource, 0, len(endpoints))
	seen := map[string]bool{}

	for _, endpoint := range endpoints {
		slug, _, _ := strings.Cut(endpoint.Tag, "/")
		if slug == "" || seen[slug] {
			continue
		}
		seen[slug] = true

		name := endpoint.ProviderName
		if name == "" {
			name = slug
		}

		resources = append(resources, core.IntegrationResource{
			Type: ResourceTypeProvider,
			Name: name,
			ID:   slug,
		})
	}

	return resources
}

func (o *OpenRouter) Hooks() []core.Hook {
	return []core.Hook{}
}

func (o *OpenRouter) HandleHook(ctx core.IntegrationHookContext) error {
	return nil
}
