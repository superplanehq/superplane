package googlechat

import (
	"fmt"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/registry"
)

const setupInstructions = `## Setup

1. Open the Google Chat space you want to post to
2. Go to **Space settings** → **Apps & integrations** → **Webhooks**
3. Click **Add webhook**, give it a name and an optional avatar URL
4. Copy the webhook URL (` + "`https://chat.googleapis.com/v1/spaces/.../messages?key=...&token=...`" + `)
5. Paste the URL into the **Webhook URL** field below

The webhook URL contains the credentials for the space and is stored as a secret.
`

func init() {
	registry.RegisterIntegration("googlechat", &GoogleChat{})
}

type GoogleChat struct{}

type Configuration struct {
	WebhookURL string `json:"webhookUrl" mapstructure:"webhookUrl"`
}

func (g *GoogleChat) Name() string {
	return "googlechat"
}

func (g *GoogleChat) Label() string {
	return "Google Chat"
}

func (g *GoogleChat) Icon() string {
	return "googlechat"
}

func (g *GoogleChat) Description() string {
	return "Send messages to Google Chat spaces via incoming webhooks"
}

func (g *GoogleChat) Instructions() string {
	return setupInstructions
}

func (g *GoogleChat) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:        "webhookUrl",
			Label:       "Webhook URL",
			Type:        configuration.FieldTypeString,
			Required:    true,
			Sensitive:   true,
			Description: "Incoming webhook URL from the Google Chat space (Space settings → Apps & integrations → Webhooks)",
		},
	}
}

func (g *GoogleChat) Actions() []core.Action {
	return []core.Action{
		&SendMessage{},
	}
}

func (g *GoogleChat) Triggers() []core.Trigger {
	return []core.Trigger{}
}

func (g *GoogleChat) Sync(ctx core.SyncContext) error {
	config := Configuration{}
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return fmt.Errorf("failed to decode configuration: %w", err)
	}

	if config.WebhookURL == "" {
		return fmt.Errorf("webhookUrl is required")
	}

	if err := ValidateWebhookURL(config.WebhookURL); err != nil {
		return err
	}

	ctx.Integration.Ready()
	return nil
}

func (g *GoogleChat) Cleanup(ctx core.IntegrationCleanupContext) error {
	return nil
}

func (g *GoogleChat) HandleRequest(ctx core.HTTPRequestContext) {
	// Google Chat incoming webhooks are outbound only; there are no incoming events.
}

func (g *GoogleChat) ListResources(resourceType string, ctx core.ListResourcesContext) ([]core.IntegrationResource, error) {
	return []core.IntegrationResource{}, nil
}

func (g *GoogleChat) Hooks() []core.Hook {
	return []core.Hook{}
}

func (g *GoogleChat) HandleHook(ctx core.IntegrationHookContext) error {
	return nil
}
