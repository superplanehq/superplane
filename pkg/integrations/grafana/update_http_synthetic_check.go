package grafana

import (
	"fmt"
	"net/http"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

type UpdateHTTPSyntheticCheck struct{}

func (c *UpdateHTTPSyntheticCheck) Name() string {
	return "grafana.updateHttpSyntheticCheck"
}

func (c *UpdateHTTPSyntheticCheck) Label() string {
	return "Update HTTP Synthetic Check"
}

func (c *UpdateHTTPSyntheticCheck) Description() string {
	return "Update a Grafana Synthetic Monitoring HTTP check"
}

func (c *UpdateHTTPSyntheticCheck) Documentation() string {
	return `The Update HTTP Synthetic Check component updates an existing Grafana Synthetic Monitoring HTTP check.

## Configuration

- **Synthetic Check**: The synthetic check to update (required)
- **Job**, **Labels**, **Request**, **Schedule**, **Response validation**, and **Per-Check Alerts** are **togglable**. Enable a section only when you want to change it; disabled sections keep the values currently stored in Grafana.

## Replace a saved credential

Create a new password or token for the endpoint that Grafana checks. Store it as an organization secret. Select its key in **Basic Auth** > **Password** or **Bearer Token** and publish the canvas. To remove authentication from the check, clear **Basic Auth** or **Bearer Token**. If you omit either setting, Grafana keeps its current value.

Prefer a secret reference for credentials. If you use an expression, SuperPlane stores its evaluated value in execution history even though the API masks it. Old canvas versions, execution history, and backups can still contain plaintext. Keep access and retention controls in place. Revoke the old credential after in-flight runs and existing checks no longer need it.

## Output

Returns the updated check in **check**, including its ID, status, and safe settings.
The output omits authentication settings, request headers, the request body, and TLS certificates and keys.
The target includes only the scheme and host. An invalid target appears as an empty string.
Alerts include the name, threshold, and period. The output omits runbook URLs.`
}

func (c *UpdateHTTPSyntheticCheck) Icon() string {
	return "activity"
}

func (c *UpdateHTTPSyntheticCheck) Color() string {
	return "blue"
}

func (c *UpdateHTTPSyntheticCheck) OutputChannels(configuration any) []core.OutputChannel {
	return []core.OutputChannel{core.DefaultOutputChannel}
}

func (c *UpdateHTTPSyntheticCheck) Configuration() []configuration.Field {
	return append([]configuration.Field{
		{
			Name:        "syntheticCheck",
			Label:       "Synthetic Check",
			Type:        configuration.FieldTypeIntegrationResource,
			Required:    true,
			Description: "The synthetic check to update",
			TypeOptions: &configuration.TypeOptions{
				Resource: &configuration.ResourceTypeOptions{
					Type: resourceTypeSyntheticCheck,
				},
			},
		},
	}, syntheticCheckUpdateSharedFields()...)
}

func (c *UpdateHTTPSyntheticCheck) Setup(ctx core.SetupContext) error {
	merged, id, _, existing, client, err := prepareSyntheticCheckUpdate(ctx.HTTP, ctx.Integration, ctx.Configuration, true)
	if err != nil {
		return err
	}
	if err := resolveSyntheticCheckNodeMetadata(ctx, id, existing); err != nil {
		return err
	}
	return resolveSyntheticProbeSummaryMetadata(ctx, merged.Probes, client)
}

func (c *UpdateHTTPSyntheticCheck) Execute(ctx core.ExecutionContext) error {
	merged, id, raw, existing, client, err := prepareSyntheticCheckUpdate(ctx.HTTP, ctx.Integration, ctx.Configuration, false)
	if err != nil {
		return err
	}

	payload, err := buildSyntheticCheckPayload(merged, ctx.Secrets)
	if err != nil {
		return err
	}
	if existing != nil {
		payload.ID = existing.ID
		payload.TenantID = existing.TenantID
		if existing.Settings.HTTP != nil && existing.Settings.HTTP.TLSConfig != nil && payload.Settings.HTTP != nil {
			payload.Settings.HTTP.TLSConfig = existing.Settings.HTTP.TLSConfig
		}
	}

	updated, err := client.UpdateCheck(payload)
	if err != nil {
		return fmt.Errorf("error updating synthetic check: %w", err)
	}

	var alerts []SyntheticCheckAlert
	if syntheticCheckUpdateSectionPresent(raw, "alerts") {
		alerts = buildSyntheticAlertDrafts(merged.Alerts)
		if err := client.UpdateCheckAlerts(id, alerts); err != nil {
			return fmt.Errorf("error configuring synthetic check alerts: %w", err)
		}
	} else if existing != nil {
		alerts, err = client.ListCheckAlerts(id)
		if err != nil {
			return fmt.Errorf("error loading synthetic check alerts: %w", err)
		}
	}
	updated.Alerts = alerts

	checkOutput := projectSyntheticCheck(updated)
	output := map[string]any{
		"check":    checkOutput,
		"checkUrl": buildSyntheticCheckWebURL(ctx.Integration, updated.ID),
		"alerts":   checkOutput.Alerts,
	}

	return ctx.ExecutionState.Emit(
		core.DefaultOutputChannel.Name,
		"grafana.syntheticCheck.updated",
		[]any{output},
	)
}

func (c *UpdateHTTPSyntheticCheck) Cancel(ctx core.ExecutionContext) error {
	return nil
}

func (c *UpdateHTTPSyntheticCheck) Hooks() []core.Hook {
	return []core.Hook{}
}

func (c *UpdateHTTPSyntheticCheck) HandleHook(ctx core.ActionHookContext) error {
	return nil
}

func (c *UpdateHTTPSyntheticCheck) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return http.StatusOK, nil, nil
}

func (c *UpdateHTTPSyntheticCheck) Cleanup(ctx core.SetupContext) error {
	return nil
}
