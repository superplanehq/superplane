package ecs

import (
	"fmt"
	"slices"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/aws/common"
)

func (c *RunTask) RunnerAction() core.CallableIntegrationAction {
	fields := c.Configuration()
	fields = slices.DeleteFunc(fields, func(field configuration.Field) bool { return field.Name == "timeoutSeconds" })
	return common.RunnerAction{ID: c.Name(), Summary: "Launch ECS tasks. Use describeTask for status and stopTask to stop them.", Fields: fields,
		Definition: core.ActionCallDefinition{OutputSchema: core.ObjectCallSchema("AWSTaskLaunch", map[string]any{
			"tasks":    map[string]any{"type": "array", "items": taskCallSchema()},
			"failures": map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
		}, "tasks")},
		Invoke: func(ctx core.ActionCallContext) (any, error) {
			config, err := c.decodeAndValidateConfiguration(ctx.Configuration)
			if err != nil {
				return nil, &core.ActionInputError{Err: err}
			}
			response, err := c.runTask(ctx, config)
			if err != nil {
				return nil, err
			}
			if err := validateRunTaskResponse(response); err != nil {
				return nil, err
			}
			if len(taskARNs(response.Tasks)) == 0 {
				return nil, fmt.Errorf("AWS did not return any task ARNs")
			}
			return response, nil
		},
	}
}

func taskCallSchema() map[string]any {
	return core.ObjectCallSchema("AWSECSTask", map[string]any{
		"taskArn": map[string]any{"type": "string"}, "lastStatus": map[string]any{"type": "string"}, "desiredStatus": map[string]any{"type": "string"},
		"stoppedReason": map[string]any{"type": "string"}, "containers": map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
	}, "taskArn")
}

func (c *ExecuteCommand) RunnerAction() core.CallableIntegrationAction {
	fields := slices.DeleteFunc(c.Configuration(), func(field configuration.Field) bool { return field.Name == "interactive" })
	return common.RunnerAction{ID: c.Name(), Summary: "Start an ECS Exec session. Use getCommandSession or terminateCommandSession with its ID.", Fields: fields,
		Definition: core.ActionCallDefinition{OutputSchema: core.ObjectCallSchema("AWSCommandSession", map[string]any{
			"sessionId": map[string]any{"type": "string"}, "taskArn": map[string]any{"type": "string"}, "status": map[string]any{"type": "string"},
		}, "sessionId", "taskArn", "status")},
		Invoke: func(ctx core.ActionCallContext) (any, error) {
			config, err := c.decodeAndValidateConfiguration(ctx.Configuration)
			if err != nil {
				return nil, &core.ActionInputError{Err: err}
			}
			// AWS ECS Exec only supports the interactive session mode.
			config.Interactive = true
			response, err := executeCommand(ctx, config)
			if err != nil {
				return nil, err
			}
			if response.Session.SessionID == "" {
				return nil, fmt.Errorf("AWS did not return a session ID")
			}
			return map[string]any{"sessionId": response.Session.SessionID, "taskArn": response.TaskArn, "status": "Pending"}, nil
		},
	}
}

func (c *UpdateService) RunnerAction(schema map[string]any) core.CallableIntegrationAction {
	fields := c.Configuration()
	return common.RunnerAction{ID: c.Name(), Summary: "Update an ECS service. Omit fields to keep their values. Use describeService to check deployment status.", Fields: fields,
		Definition: core.ActionCallDefinition{PartialUpdate: true, OutputSchema: schema},
		Invoke: func(ctx core.ActionCallContext) (any, error) {
			config, err := c.decodeAndValidateConfiguration(ctx.Configuration)
			if err != nil {
				return nil, &core.ActionInputError{Err: err}
			}
			values := ctx.Configuration.(map[string]any)
			var clearLists []string
			for _, field := range fields {
				if items, ok := values[field.Name].([]any); field.Type == configuration.FieldTypeList && ok && len(items) == 0 {
					clearLists = append(clearLists, field.Name)
				}
			}
			service, err := updateService(ctx, config, clearLists)
			if err != nil {
				return nil, err
			}
			return map[string]any{"service": service}, nil
		},
	}
}
