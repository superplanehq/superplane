package grafana

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

type CreateHTTPSyntheticCheck struct{}

type CreateHTTPSyntheticCheckSpec struct {
	SyntheticCheckSpecBase `mapstructure:",squash"`
}

func (c *CreateHTTPSyntheticCheck) Name() string {
	return "grafana.createHttpSyntheticCheck"
}

func (c *CreateHTTPSyntheticCheck) Label() string {
	return "Create HTTP Synthetic Check"
}

func (c *CreateHTTPSyntheticCheck) Description() string {
	return "Create a Grafana Synthetic Monitoring HTTP check"
}

func (c *CreateHTTPSyntheticCheck) Documentation() string {
	return `The Create HTTP Synthetic Check component creates an HTTP synthetic check in Grafana Synthetic Monitoring.

## Use Cases

- **Availability monitoring**: create checks for API and website uptime
- **Deployment verification**: validate a service immediately after deployment
- **Operational automation**: provision consistent HTTP checks from workflows

## Configuration

Fields are grouped like other synthetic check components:

- **Job** and **Labels**: Check display name and optional key/value labels
- **Request**: URL, HTTP method, headers, body, redirects, basic auth, and bearer token
- **Schedule**: Whether the check is enabled, frequency (seconds), timeout (ms), and probe locations
- **Response validation**: SSL expectations, accepted status codes, and body/header regex rules (optional)
- **Per-Check Alerts**: Optional Grafana synthetic monitoring alerts configured after check creation

## Replace a saved credential

Create a new password or token for the endpoint that Grafana checks. Store it as an organization secret. In **Request**, select its key in **Basic Auth** > **Password** or **Bearer Token**. Publish the canvas.

Prefer a secret reference for credentials. If you use an expression, SuperPlane stores its evaluated value in execution history even though the API masks it. Old canvas versions, execution history, and backups can still contain plaintext. Keep access and retention controls in place. Revoke the old credential after in-flight runs and existing checks no longer need it.

## Output

Returns the created check in **check**, including its ID, status, and safe settings.
The output omits authentication settings, request headers, the request body, and TLS certificates and keys.
The target includes only the scheme and host. An invalid target appears as an empty string.
Alerts include the name, threshold, and period. The output omits runbook URLs.`
}

func (c *CreateHTTPSyntheticCheck) Icon() string {
	return "activity"
}

func (c *CreateHTTPSyntheticCheck) Color() string {
	return "green"
}

func (c *CreateHTTPSyntheticCheck) OutputChannels(configuration any) []core.OutputChannel {
	return []core.OutputChannel{core.DefaultOutputChannel}
}

func (c *CreateHTTPSyntheticCheck) Configuration() []configuration.Field {
	return syntheticCheckSharedFields()
}

func (c *CreateHTTPSyntheticCheck) Setup(ctx core.SetupContext) error {
	spec := CreateHTTPSyntheticCheckSpec{}
	if err := decodeSyntheticCheckSpec(ctx.Configuration, &spec); err != nil {
		return err
	}
	if err := validateSyntheticCheckBase(spec.SyntheticCheckSpecBase); err != nil {
		return err
	}
	return resolveSyntheticProbeSummaryMetadata(ctx, spec.Probes, nil)
}

func (c *CreateHTTPSyntheticCheck) Execute(ctx core.ExecutionContext) error {
	spec := CreateHTTPSyntheticCheckSpec{}
	if err := decodeSyntheticCheckSpec(ctx.Configuration, &spec); err != nil {
		return err
	}
	if err := validateSyntheticCheckBase(spec.SyntheticCheckSpecBase); err != nil {
		return err
	}

	payload, err := buildSyntheticCheckPayload(spec.SyntheticCheckSpecBase, ctx.Secrets)
	if err != nil {
		return err
	}

	client, err := NewSyntheticsClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return fmt.Errorf("error creating grafana synthetics client: %w", err)
	}

	created, err := client.CreateCheck(payload)
	if err != nil {
		return fmt.Errorf("error creating synthetic check: %w", err)
	}

	alerts := buildSyntheticAlertDrafts(spec.Alerts)
	if len(alerts) > 0 {
		if err := client.UpdateCheckAlerts(created.IDString(), alerts); err != nil {
			if _, cleanupErr := client.DeleteCheck(created.IDString()); cleanupErr != nil {
				return errors.Join(
					fmt.Errorf("error configuring synthetic check alerts: %w", err),
					fmt.Errorf("error deleting synthetic check after alert configuration failure: %w", cleanupErr),
				)
			}
			return fmt.Errorf("error configuring synthetic check alerts: %w", err)
		}
		created.Alerts = alerts
	}

	checkOutput := projectSyntheticCheck(created)
	output := map[string]any{
		"check":    checkOutput,
		"checkUrl": buildSyntheticCheckWebURL(ctx.Integration, created.ID),
		"alerts":   checkOutput.Alerts,
	}

	return ctx.ExecutionState.Emit(
		core.DefaultOutputChannel.Name,
		"grafana.syntheticCheck.created",
		[]any{output},
	)
}

func (c *CreateHTTPSyntheticCheck) Cancel(ctx core.ExecutionContext) error {
	return nil
}

func (c *CreateHTTPSyntheticCheck) Hooks() []core.Hook {
	return []core.Hook{}
}

func (c *CreateHTTPSyntheticCheck) HandleHook(ctx core.ActionHookContext) error {
	return nil
}

func (c *CreateHTTPSyntheticCheck) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return http.StatusOK, nil, nil
}

func (c *CreateHTTPSyntheticCheck) Cleanup(ctx core.SetupContext) error {
	return nil
}
