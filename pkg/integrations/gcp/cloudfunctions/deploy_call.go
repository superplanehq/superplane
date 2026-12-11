package cloudfunctions

import (
	"fmt"
	"net/url"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/gcp/common"
)

// DeployFunction starts a new function from an existing Cloud Storage source.
type DeployFunction struct{}

func (*DeployFunction) Name() string { return "gcp.cloudfunctions.deployFunction" }
func (*DeployFunction) Description() string {
	return "Start deploying a new function from Cloud Storage. Use getOperation to check the result."
}

func (*DeployFunction) Configuration() []configuration.Field {
	fields := []configuration.Field{{Name: "projectId", Type: configuration.FieldTypeString}}
	for _, name := range []string{"location", "function", "runtime", "entryPoint", "sourceBucket", "sourceObject"} {
		fields = append(fields, configuration.Field{Name: name, Type: configuration.FieldTypeString, Required: true})
	}
	return fields
}

func (*DeployFunction) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: core.ObjectCallSchema("GCPFunctionDeployment", map[string]any{
		"operation": map[string]any{"type": "string"}, "projectId": map[string]any{"type": "string"}, "location": map[string]any{"type": "string"},
	}, "operation", "projectId", "location")}
}

func (*DeployFunction) Call(ctx core.ActionCallContext) (any, error) {
	client, err := getClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return nil, err
	}
	input := ctx.Configuration.(map[string]any)
	project, _ := input["projectId"].(string)
	if project == "" {
		project = client.ProjectID()
	}
	location, function := input["location"].(string), input["function"].(string)
	if err := common.ValidateResourceSegments(project, location, function, input["sourceBucket"].(string)); err != nil {
		return nil, err
	}
	parent := fmt.Sprintf("projects/%s/locations/%s", project, location)
	query := url.Values{"functionId": {function}}
	body, err := client.PostURL(ctx.Context, cloudFunctionsBaseURL+"/v2/"+parent+"/functions?"+query.Encode(), map[string]any{
		"name":        parent + "/functions/" + function,
		"environment": "GEN_2",
		"buildConfig": map[string]any{"runtime": input["runtime"], "entryPoint": input["entryPoint"], "source": map[string]any{
			"storageSource": map[string]any{"bucket": input["sourceBucket"], "object": input["sourceObject"]},
		}},
	})
	if err != nil {
		return nil, err
	}
	operation, err := common.DecodeObject(body)
	if err != nil {
		return nil, err
	}
	name, _ := operation["name"].(string)
	prefix := parent + "/operations/"
	if len(name) <= len(prefix) || name[:len(prefix)] != prefix || common.ValidateResourceSegments(name[len(prefix):]) != nil {
		return nil, fmt.Errorf("Cloud Functions did not return an operation reference")
	}
	return map[string]any{"operation": name[len(prefix):], "projectId": project, "location": location}, nil
}
