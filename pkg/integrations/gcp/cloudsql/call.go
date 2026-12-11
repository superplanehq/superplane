package cloudsql

import (
	"fmt"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/gcp/common"
)

type CancelOperation struct{}

func (*CancelOperation) Name() string { return "gcp.cloudsql.cancelOperation" }
func (*CancelOperation) Description() string {
	return "Request cancellation of a supported Cloud SQL operation. Check getOperation for the final status."
}
func (*CancelOperation) Configuration() []configuration.Field {
	return []configuration.Field{{Name: "operation", Type: configuration.FieldTypeString, Required: true}, {Name: "projectId", Type: configuration.FieldTypeString}}
}
func (*CancelOperation) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: core.ObjectCallSchema("GCPSQLCancellation", map[string]any{"requested": map[string]any{"type": "boolean"}}, "requested")}
}
func (*CancelOperation) Call(ctx core.ActionCallContext) (any, error) {
	client, values, err := callSQLClient(ctx, "operation")
	if err != nil {
		return nil, err
	}
	project, _ := ctx.Configuration.(map[string]any)["projectId"].(string)
	if project == "" {
		project = values[0]
	}
	if err := common.ValidateResourceSegments(project); err != nil {
		return nil, err
	}
	if _, err := client.PostURL(ctx.Context, operationURL(project, values[1])+"/cancel", nil); err != nil {
		return nil, err
	}
	return map[string]any{"requested": true}, nil
}

func sqlOperationDefinition(description string) core.ActionCallDefinition {
	return core.ActionCallDefinition{Description: description + " Use getOperation to check completion.", OutputSchema: core.ObjectCallSchema("GCPSQLOperationReference", map[string]any{
		"operation": map[string]any{"type": "string"}, "projectId": map[string]any{"type": "string"}, "status": map[string]any{"type": "string"},
	}, "operation", "projectId", "status")}
}

func sqlReference(project string, op *operation, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	if op == nil || common.ValidateResourceSegments(op.Name) != nil || op.Status == "" {
		return nil, fmt.Errorf("Cloud SQL did not return an operation reference")
	}
	return map[string]any{"operation": op.Name, "projectId": project, "status": op.Status}, nil
}

func (*CreateInstance) CallDefinition() core.ActionCallDefinition {
	return sqlOperationDefinition("Start creating a Cloud SQL instance.")
}
func (*DeleteInstance) CallDefinition() core.ActionCallDefinition {
	return sqlOperationDefinition("Start deleting a Cloud SQL instance.")
}
func (*CreateDatabase) CallDefinition() core.ActionCallDefinition {
	return sqlOperationDefinition("Start creating a Cloud SQL database.")
}
func (*DeleteDatabase) CallDefinition() core.ActionCallDefinition {
	return sqlOperationDefinition("Start deleting a Cloud SQL database.")
}
func (*GetDatabase) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{ReadOnly: true, OutputSchema: common.StringFieldsSchema("GCPSQLDatabase", "name", "instance", "project", "charset", "collation", "selfLink")}
}
func (*GetInstance) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{ReadOnly: true, OutputSchema: common.StringFieldsSchema("GCPSQLInstance", "name", "state", "region", "databaseVersion", "connectionName", "selfLink")}
}

func callSQLClient(ctx core.ActionCallContext, keys ...string) (Client, []string, error) {
	client, err := getClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return nil, nil, err
	}
	values := []string{client.ProjectID()}
	for _, key := range keys {
		value, _ := ctx.Configuration.(map[string]any)[key].(string)
		values = append(values, value)
	}
	return client, values, common.ValidateResourceSegments(values...)
}

func (*CreateInstance) Call(ctx core.ActionCallContext) (any, error) {
	var spec CreateInstanceSpec
	if err := mapstructure.Decode(ctx.Configuration, &spec); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	client, values, err := callSQLClient(ctx, "name", "region")
	if err != nil {
		return nil, err
	}
	body := instanceRequest(spec)
	if spec.AutomatedBackups != nil {
		body["settings"].(map[string]any)["backupConfiguration"] = map[string]any{"enabled": *spec.AutomatedBackups}
	}
	op, err := createInstance(ctx.Context, client, values[0], body)
	return sqlReference(values[0], op, err)
}

func (*DeleteInstance) Call(ctx core.ActionCallContext) (any, error) {
	client, values, err := callSQLClient(ctx, "instance")
	if err != nil {
		return nil, err
	}
	op, err := deleteInstance(ctx.Context, client, values[0], values[1])
	return sqlReference(values[0], op, err)
}

func (*CreateDatabase) Call(ctx core.ActionCallContext) (any, error) {
	client, values, err := callSQLClient(ctx, "instance", "name")
	if err != nil {
		return nil, err
	}
	project, instance, name := values[0], values[1], values[2]
	body, err := client.PostURL(ctx.Context, databasesURL(project, instance), map[string]any{"name": name, "project": project, "instance": instance})
	if err != nil {
		return nil, err
	}
	op, err := parseOperation(body)
	return sqlReference(project, op, err)
}

func (*DeleteDatabase) Call(ctx core.ActionCallContext) (any, error) {
	client, values, err := callSQLClient(ctx, "instance", "database")
	if err != nil {
		return nil, err
	}
	body, err := client.DeleteURL(ctx.Context, databaseURL(values[0], values[1], values[2]))
	if err != nil {
		return nil, err
	}
	op, err := parseOperation(body)
	return sqlReference(values[0], op, err)
}

func (*GetDatabase) Call(ctx core.ActionCallContext) (any, error) {
	client, values, err := callSQLClient(ctx, "instance", "database")
	if err != nil {
		return nil, err
	}
	database, err := getDatabase(ctx.Context, client, values[0], values[1], values[2])
	if err != nil {
		return nil, err
	}
	return databasePayload(database), nil
}

func (*GetInstance) Call(ctx core.ActionCallContext) (any, error) {
	client, values, err := callSQLClient(ctx, "instance")
	if err != nil {
		return nil, err
	}
	instance, err := getInstance(ctx.Context, client, values[0], values[1])
	if err != nil {
		return nil, err
	}
	return instancePayload(instance), nil
}
