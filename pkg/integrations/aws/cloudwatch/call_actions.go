package cloudwatch

import (
	"fmt"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/aws/common"
)

func (c *QueryLogs) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{
		Description: "Start a Logs Insights query. Use getQueryResults to check its status and stopQuery to stop it.",
		OutputSchema: core.ObjectCallSchema("AWSLogQuery", map[string]any{
			"queryId": map[string]any{"type": "string"}, "status": map[string]any{"type": "string", "enum": []string{"Scheduled"}},
		}, "queryId", "status"),
	}
}

func (c *QueryLogs) Call(ctx core.ActionCallContext) (any, error) {
	var config QueryLogsConfiguration
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	if err := validateQueryLogsConfiguration(config); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	metadata, err := startQueryLogs(common.ProtectRunnerCall(ctx), config)
	if err != nil {
		return nil, err
	}
	if metadata.QueryID == "" {
		return nil, fmt.Errorf("AWS did not return a query ID")
	}
	return map[string]any{"queryId": metadata.QueryID, "status": queryStatusScheduled}, nil
}

func QueryOperations() []core.CallableIntegrationAction {
	fields := []configuration.Field{common.CallRegionField(), common.CallStringField("queryId", "Logs Insights query ID", true)}
	return []core.CallableIntegrationAction{
		common.RunnerAction{
			ID: "aws.cloudwatch.getQueryResults", Summary: "Get Logs Insights query status and completed rows", Fields: fields,
			Definition: core.ActionCallDefinition{ReadOnly: true, OutputSchema: core.ObjectCallSchema("AWSLogQueryResult", map[string]any{
				"status": map[string]any{"type": "string"},
				"rows":   map[string]any{"type": "array", "items": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}}},
			}, "status")},
			Invoke: func(ctx core.ActionCallContext) (any, error) {
				client, id, err := queryClient(ctx)
				if err != nil {
					return nil, err
				}
				result, err := client.GetQueryResults(id)
				if err != nil {
					return nil, err
				}
				output := map[string]any{"status": result.Status}
				if result.Status == queryStatusComplete {
					output["rows"] = rowsFromResults(result.Results)
				}
				return output, nil
			},
		},
		common.RunnerAction{
			ID: "aws.cloudwatch.stopQuery", Summary: "Stop a running Logs Insights query", Fields: fields,
			Definition: core.ActionCallDefinition{OutputSchema: core.ObjectCallSchema("AWSLogQueryStop", map[string]any{"stopRequested": map[string]any{"type": "boolean"}}, "stopRequested")},
			Invoke: func(ctx core.ActionCallContext) (any, error) {
				client, id, err := queryClient(ctx)
				if err != nil {
					return nil, err
				}
				if err := client.StopQuery(id); err != nil {
					return nil, err
				}
				return map[string]any{"stopRequested": true}, nil
			},
		},
	}
}

func queryClient(ctx core.ActionCallContext) (*LogsClient, string, error) {
	values := ctx.Configuration.(map[string]any)
	id := strings.TrimSpace(values["queryId"].(string))
	if id == "" {
		return nil, "", &core.ActionInputError{Err: fmt.Errorf("queryId is required")}
	}
	credentials, err := common.CredentialsFromInstallation(ctx.Integration)
	if err != nil {
		return nil, "", err
	}
	return NewLogsClient(ctx.HTTP, credentials, values["region"].(string)), id, nil
}
