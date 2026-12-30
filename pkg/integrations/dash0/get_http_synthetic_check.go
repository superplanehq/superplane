package dash0

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

type GetHTTPSyntheticCheck struct{}

type GetHTTPSyntheticCheckSpec struct {
	SyntheticCheck string `mapstructure:"syntheticCheck"`
	Dataset        string `mapstructure:"dataset"`
}

type GetHTTPSyntheticCheckNodeMetadata struct {
	CheckName      string `json:"checkName" mapstructure:"checkName"`
	SyntheticCheck string `json:"syntheticCheck" mapstructure:"syntheticCheck"`
}

func (c *GetHTTPSyntheticCheck) Name() string {
	return "dash0.getHttpSyntheticCheck"
}

func (c *GetHTTPSyntheticCheck) Label() string {
	return "Get HTTP Synthetic Check"
}

func (c *GetHTTPSyntheticCheck) Description() string {
	return "Retrieve an HTTP synthetic check configuration and operational metrics from Dash0"
}

func (c *GetHTTPSyntheticCheck) Documentation() string {
	return `The Get HTTP Synthetic Check component retrieves configuration and operational metrics for an existing HTTP synthetic check from Dash0.

## Use Cases

- **Health dashboards**: Fetch current uptime and performance metrics for display in workflows
- **Audit and reporting**: Retrieve check configurations for compliance or documentation
- **Incident response**: Quickly gather check status and recent performance data during incidents

## Configuration

- **Check ID**: The ID of the synthetic check to retrieve (from Dash0)
- **Dataset**: The Dash0 dataset the check belongs to (defaults to "default")

## Output Channels

- **Healthy**: The check is passing — the most recent run outcome is "Healthy"
- **Degraded**: The check is degraded — the most recent run outcome is "Degraded"
- **Critical**: The check is failing — the most recent run outcome is "Critical"

## Output

Returns a combined payload with:

### Configuration
The configuration includes:
- Check ID, enabled status, and display name
- HTTP method, target URL, redirect mode, TLS validation setting, and tracing setting
- Schedule (interval, locations, strategy)
- Critical and degraded assertions (kind and operator only)
- Retry and notification settings

The output omits request headers, query parameters, and the request body. For valid HTTP or HTTPS URLs, the output includes only the scheme and host, including the port if present. The output includes only recognized assertion kinds and operators.

### Metrics
Operational metrics from the Dash0 Prometheus API:
- **Healthy Runs (24h/7d)**: Number of successful check runs
- **Critical Runs (24h/7d)**: Number of failed check runs
- **Total Runs (24h/7d)**: Total number of check runs
- **Avg Duration (24h/7d)**: Mean end-to-end response time (in milliseconds)
- **Last Outcome**: Most recent run outcome (Healthy or Critical)

Note: Metrics are fetched on a best-effort basis. If Prometheus metrics are unavailable for a check, the configuration is still returned with null metric values.`
}

func (c *GetHTTPSyntheticCheck) Icon() string {
	return "activity"
}

func (c *GetHTTPSyntheticCheck) Color() string {
	return "blue"
}

const ChannelNameHealthy = "healthy"

func (c *GetHTTPSyntheticCheck) OutputChannels(configuration any) []core.OutputChannel {
	return []core.OutputChannel{
		{Name: ChannelNameHealthy, Label: "Healthy", Description: "The check is passing"},
		{Name: ChannelNameDegraded, Label: "Degraded", Description: "The check is degraded"},
		{Name: ChannelNameCritical, Label: "Critical", Description: "The check is failing"},
	}
}

func (c *GetHTTPSyntheticCheck) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:        "syntheticCheck",
			Label:       "Synthetic Check",
			Type:        configuration.FieldTypeIntegrationResource,
			Required:    true,
			Description: "The synthetic check to retrieve",
			TypeOptions: &configuration.TypeOptions{
				Resource: &configuration.ResourceTypeOptions{
					Type: "synthetic-check",
				},
			},
		},
		{
			Name:        "dataset",
			Label:       "Dataset",
			Type:        configuration.FieldTypeString,
			Required:    true,
			Default:     "default",
			Description: "The dataset the synthetic check belongs to",
		},
	}
}

func (c *GetHTTPSyntheticCheck) Setup(ctx core.SetupContext) error {
	spec := GetHTTPSyntheticCheckSpec{}
	err := mapstructure.Decode(ctx.Configuration, &spec)
	if err != nil {
		return fmt.Errorf("error decoding configuration: %v", err)
	}

	if strings.TrimSpace(spec.SyntheticCheck) == "" {
		return errors.New("syntheticCheck is required")
	}
	if strings.TrimSpace(spec.Dataset) == "" {
		return errors.New("dataset is required")
	}

	// If the syntheticCheck is an expression placeholder, skip metadata resolution
	if strings.Contains(spec.SyntheticCheck, "{{") {
		return nil
	}
	// If metadata is already set, skip the API call.
	var nodeMetadata GetHTTPSyntheticCheckNodeMetadata
	err = mapstructure.Decode(ctx.Metadata.Get(), &nodeMetadata)
	if err != nil {
		return fmt.Errorf("error decoding metadata: %v", err)
	}
	if nodeMetadata.CheckName != "" && nodeMetadata.SyntheticCheck == spec.SyntheticCheck {
		return nil
	}

	client, err := NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return fmt.Errorf("error creating client during setup: %v", err)
	}

	checkConfig, err := client.GetSyntheticCheck(spec.SyntheticCheck, spec.Dataset)
	if err != nil {
		return fmt.Errorf("failed to get synthetic check during setup: %v", err)
	}

	checkName := checkConfig.Spec.Display.Name
	if checkName == "" {
		checkName = checkConfig.Metadata.Name
	}

	return ctx.Metadata.Set(GetHTTPSyntheticCheckNodeMetadata{
		CheckName:      checkName,
		SyntheticCheck: spec.SyntheticCheck,
	})
}

func (c *GetHTTPSyntheticCheck) Execute(ctx core.ExecutionContext) error {
	spec := GetHTTPSyntheticCheckSpec{}
	err := mapstructure.Decode(ctx.Configuration, &spec)
	if err != nil {
		return fmt.Errorf("error decoding configuration: %v", err)
	}

	client, err := NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return fmt.Errorf("error creating client: %v", err)
	}

	dataset := spec.Dataset
	if dataset == "" {
		dataset = "default"
	}

	// Fetch the check configuration from the Dash0 API.
	checkConfig, err := client.GetSyntheticCheck(spec.SyntheticCheck, dataset)
	if err != nil {
		return fmt.Errorf("failed to get synthetic check: %v", err)
	}

	// Use the same JSON field names and request projection as Create and Update.
	encoded, err := json.Marshal(checkConfig)
	if err != nil {
		return fmt.Errorf("failed to encode synthetic check configuration: %w", err)
	}
	var checkOutput map[string]any
	if err := json.Unmarshal(encoded, &checkOutput); err != nil {
		return fmt.Errorf("failed to decode synthetic check configuration: %w", err)
	}
	sanitizeSyntheticCheckOutput(checkOutput)

	// Fetch operational metrics from Prometheus (best-effort).
	metrics := FetchSyntheticCheckMetrics(ctx, client, dataset, spec.SyntheticCheck)

	// Determine the output channel from the last run outcome.
	channel := outcomeToChannel(metrics.LastOutcome)

	output := map[string]any{
		"configuration": checkOutput,
		"metrics":       metrics,
	}

	return ctx.ExecutionState.Emit(
		channel,
		"dash0.syntheticCheck.fetched",
		[]any{output},
	)
}

// outcomeToChannel maps a dash0.synthetic_check.outcome value to an output channel name.
// Returns an empty string if the outcome is not recognized or empty.
func outcomeToChannel(outcome string) string {
	switch outcome {
	case "Healthy":
		return ChannelNameHealthy
	case "Degraded":
		return ChannelNameDegraded
	case "Critical":
		return ChannelNameCritical
	default:
		return ""
	}
}

func (c *GetHTTPSyntheticCheck) Cancel(ctx core.ExecutionContext) error {
	return nil
}

func (c *GetHTTPSyntheticCheck) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return http.StatusOK, nil, nil
}

func (c *GetHTTPSyntheticCheck) Cleanup(ctx core.SetupContext) error {
	return nil
}

func (c *GetHTTPSyntheticCheck) Hooks() []core.Hook {
	return []core.Hook{}
}

func (c *GetHTTPSyntheticCheck) HandleHook(ctx core.ActionHookContext) error {
	return nil
}
