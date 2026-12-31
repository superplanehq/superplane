package ntfy

import (
	"fmt"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/registry"
)

const defaultServerURL = "https://ntfy.sh"

func init() {
	registry.RegisterIntegration("ntfy", &NTFY{})
}

type NTFY struct{}

type Configuration struct {
	ServerURL   string `json:"serverURL" mapstructure:"serverURL"`
	AccessToken string `json:"accessToken" mapstructure:"accessToken"`
}

func (n *NTFY) Name() string {
	return "ntfy"
}

func (n *NTFY) Label() string {
	return "ntfy"
}

func (n *NTFY) Icon() string {
	return "bell"
}

func (n *NTFY) Description() string {
	return "Send push notifications with ntfy"
}

func (n *NTFY) Instructions() string {
	return `
To connect an ntfy server to SuperPlane:

1. Use **https://ntfy.sh** or enter the URL of your self-hosted ntfy server.
2. If your server requires authentication, create an access token and paste it into the **Access Token** field.
3. Click **Connect** to test the server URL and access token.
`
}

func (n *NTFY) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:        "serverURL",
			Label:       "Server URL",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Default:     defaultServerURL,
			Placeholder: defaultServerURL,
			Description: "ntfy server URL. Use https://ntfy.sh or the URL of a self-hosted ntfy server.",
		},
		{
			Name:        "accessToken",
			Label:       "Access Token",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Sensitive:   true,
			Description: "Optional access token for protected topics.",
		},
	}
}

func (n *NTFY) Actions() []core.Action {
	return []core.Action{
		&SendNotification{},
	}
}

func (n *NTFY) Triggers() []core.Trigger {
	return []core.Trigger{}
}

func (n *NTFY) Sync(ctx core.SyncContext) error {
	configuration := Configuration{}
	if err := mapstructure.Decode(ctx.Configuration, &configuration); err != nil {
		return fmt.Errorf("failed to decode configuration: %w", err)
	}

	serverURL := strings.TrimSpace(configuration.ServerURL)
	if serverURL == "" {
		serverURL = defaultServerURL
	}

	if err := validateServerURL(serverURL); err != nil {
		return err
	}

	client, err := NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return fmt.Errorf("failed to create ntfy client: %w", err)
	}

	if err := client.VerifyConnection(); err != nil {
		return fmt.Errorf("ntfy connection test failed: %w", err)
	}

	ctx.Integration.Ready()
	return nil
}

func (n *NTFY) Cleanup(ctx core.IntegrationCleanupContext) error {
	return nil
}

func (n *NTFY) HandleRequest(ctx core.HTTPRequestContext) {}

func (n *NTFY) ListResources(resourceType string, ctx core.ListResourcesContext) ([]core.IntegrationResource, error) {
	return []core.IntegrationResource{}, nil
}

func (n *NTFY) Hooks() []core.Hook {
	return []core.Hook{}
}

func (n *NTFY) HandleHook(ctx core.IntegrationHookContext) error {
	return nil
}
