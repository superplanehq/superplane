package cloudbuild

import (
	"context"
	"fmt"
	"strings"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/gcp/common"
)

var buildSchema = common.StringFieldsSchema("GCPBuild", "id", "name", "status", "logUrl", "createTime", "finishTime", "statusDetail")

func (*GetBuild) RunnerConfiguration() []configuration.Field {
	return []configuration.Field{{Name: "buildId", Type: configuration.FieldTypeString, Required: true}, {Name: "projectId", Type: configuration.FieldTypeString}}
}

func (c *CancelBuild) Configuration() []configuration.Field { return c.GetBuild.RunnerConfiguration() }

func (c *RunTrigger) RunnerConfiguration() []configuration.Field {
	fields := c.Configuration()
	fields[1].Default = nil
	return append(fields, configuration.Field{Name: "projectId", Type: configuration.FieldTypeString})
}

func launchDefinition(description string) core.ActionCallDefinition {
	return core.ActionCallDefinition{Description: description, OutputSchema: core.ObjectCallSchema("GCPBuildLaunch", map[string]any{
		"buildId": map[string]any{"type": "string"}, "build": buildSchema,
	}, "buildId", "build")}
}

func (*CreateBuild) CallDefinition() core.ActionCallDefinition {
	return launchDefinition("Start a build. Use the returned buildId with getBuild to check its status and result.")
}

func (*RunTrigger) CallDefinition() core.ActionCallDefinition {
	return launchDefinition("Start a build from a trigger. Use the returned buildId with getBuild to check its status and result.")
}

func (*GetBuild) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{ReadOnly: true, OutputSchema: buildSchema}
}

func (*CreateBuild) Call(ctx core.ActionCallContext) (any, error) {
	config, err := decodeCreateBuildConfiguration(ctx.Configuration)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	body, err := buildRequest(config)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	client, err := getClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return nil, err
	}
	project, endpoint, err := buildCreateTarget(config.ProjectID, client.ProjectID(), body)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	location := "global"
	if repository := connectedRepositoryNameFromBuild(body); repository != "" {
		_, location, _, _ = parseCloudBuildRepositoryName(repository)
	}
	if err := common.ValidateResourceSegments(project, location); err != nil {
		return nil, err
	}
	return launchBuild(ctx.Context, client, endpoint, project, location, body)
}

func (*RunTrigger) Call(ctx core.ActionCallContext) (any, error) {
	config, err := decodeRunTriggerConfiguration(ctx.Configuration)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	client, err := getClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return nil, err
	}
	project := config.ProjectID
	if project == "" {
		project = client.ProjectID()
	}
	project, location, trigger, err := callBuildResource(project, config.TriggerID, "triggers")
	if err != nil {
		return nil, err
	}
	endpoint := buildRunTriggerURL(project, trigger)
	if location != "global" {
		endpoint = fmt.Sprintf("%s/projects/%s/locations/%s/triggers/%s:run", cloudBuildBaseURL, project, location, trigger)
	}
	return launchBuild(ctx.Context, client, endpoint, project, location, buildRunTriggerBody(config))
}

func launchBuild(ctx context.Context, client Client, endpoint, project, location string, body map[string]any) (any, error) {
	response, err := client.PostURL(ctx, endpoint, body)
	if err != nil {
		return nil, err
	}
	operation, err := common.DecodeObject(response)
	if err != nil {
		return nil, err
	}
	build := extractBuildFromOperation(operation)
	if completed, ok := operation["response"].(map[string]any); ok {
		build = completed
	}
	reference := readBuildString(build, "name")
	if reference == "" {
		id := readBuildString(build, "id")
		if err := common.ValidateResourceSegments(id); err != nil {
			return nil, fmt.Errorf("Cloud Build did not return a build reference")
		}
		reference = fmt.Sprintf("projects/%s/locations/%s/builds/%s", project, location, id)
	}
	if _, _, _, err := callBuildResource(project, reference, "builds"); err != nil {
		return nil, fmt.Errorf("Cloud Build returned an invalid build reference")
	}
	return map[string]any{"buildId": reference, "build": build}, nil
}

func callBuildResource(defaultProject, reference, collection string) (project, location, id string, err error) {
	project, location, id = defaultProject, "global", reference
	parts := strings.Split(reference, "/")
	switch {
	case len(parts) == 6 && parts[0] == "projects" && parts[2] == "locations" && parts[4] == collection:
		project, location, id = parts[1], parts[3], parts[5]
	case len(parts) == 4 && parts[0] == "projects" && parts[2] == collection:
		project, id = parts[1], parts[3]
	}
	err = common.ValidateResourceSegments(project, location, id)
	return
}

func (*GetBuild) Call(ctx core.ActionCallContext) (any, error) {
	return callBuild(ctx, false)
}

func callBuild(ctx core.ActionCallContext, cancel bool) (any, error) {
	config, err := decodeGetBuildConfiguration(ctx.Configuration)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	client, err := getClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return nil, err
	}
	project := config.ProjectID
	if project == "" {
		project = client.ProjectID()
	}
	project, location, id, err := callBuildResource(project, config.BuildID, "builds")
	if err != nil {
		return nil, err
	}
	name := fmt.Sprintf("projects/%s/locations/%s/builds/%s", project, location, id)
	var response []byte
	if cancel {
		response, err = client.PostURL(ctx.Context, buildCancelURL(project, id, name), map[string]any{})
	} else {
		response, err = client.GetURL(ctx.Context, buildGetURL(project, id, name))
	}
	if err != nil {
		return nil, err
	}
	return common.DecodeObject(response)
}

type CancelBuild struct{ GetBuild }

func (*CancelBuild) Name() string { return "gcp.cloudbuild.cancelBuild" }
func (*CancelBuild) Description() string {
	return "Request build cancellation. Use getBuild to confirm the final status."
}
func (*CancelBuild) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: buildSchema}
}
func (*CancelBuild) Call(ctx core.ActionCallContext) (any, error) { return callBuild(ctx, true) }

var _ core.CallableIntegrationAction = (*CancelBuild)(nil)
