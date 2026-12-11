package registry_test

import (
	"encoding/json"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/issues"
	"github.com/superplanehq/superplane/pkg/registry"
	_ "github.com/superplanehq/superplane/pkg/registryimports"
)

type catalogIntegration struct {
	core.Integration
	actions []core.Action
}

func (i catalogIntegration) Actions() []core.Action { return i.actions }

type catalogAction struct {
	issues.GetIssue
	name string
}

func (a *catalogAction) Name() string { return a.name }

func catalogForActions(provider string, names ...string) ([]registry.ActionCall, error) {
	integration := catalogIntegration{}
	for _, name := range names {
		integration.actions = append(integration.actions, &catalogAction{name: name})
	}
	r := registry.Registry{Integrations: map[string]core.Integration{provider: integration}}
	return r.CallableActions()
}

func TestCallableCatalogServiceQualifiedNames(t *testing.T) {
	calls, err := catalogForActions("aws", "aws.getRegion", "aws.ec2.getInstance", "aws.codeArtifact.packageVersions.getLatest")
	require.NoError(t, err)
	require.Len(t, calls, 3)
	for i, want := range []struct{ name, method, tool string }{
		{"aws.codeArtifact.packageVersions.getLatest", "codeArtifact.packageVersions.getLatest", "aws_code_artifact_package_versions_get_latest"},
		{"aws.ec2.getInstance", "ec2.getInstance", "aws_ec2_get_instance"},
		{"aws.getRegion", "getRegion", "aws_get_region"},
	} {
		require.Equal(t, want.name, calls[i].Name)
		require.Equal(t, want.method, calls[i].Method)
		require.Equal(t, want.tool, calls[i].ToolName)
	}
}

func TestCallableCatalogRejectsInvalidPaths(t *testing.T) {
	for _, tc := range []struct{ provider, name string }{
		{"other", "aws.ec2.getInstance"},
		{"aws", "aws"},
		{"aws", "aws..ec2"},
		{"aws", "aws.ec2..getInstance"},
		{"aws", "aws.ec2."},
		{"aws", "aws.2ec.getInstance"},
		{"aws", "aws.ec2.get-instance"},
		{"aws", "aws.ec2/getInstance"},
		{"aws", "aws.ec2.__proto__.getInstance"},
		{"aws", "aws.constructor.getInstance"},
		{"aws", "aws.ec2.prototype.getInstance"},
		{"aws", "aws.ec2.getInstance.then"},
		{"aws", "aws.ec2.toString"},
		{"then", "then.ec2.getInstance"},
		{"tasks", "tasks.ec2.getInstance"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := catalogForActions(tc.provider, tc.name)
			require.ErrorContains(t, err, "invalid callable action name")
		})
	}
}

func TestCallableCatalogRejectsConflictingPaths(t *testing.T) {
	for _, tc := range []struct{ first, second, failure string }{
		{"aws.ec2.getInstance", "aws.ec2.getInstance", "duplicate callable action"},
		{"aws.ec2", "aws.ec2.getInstance", "namespace conflict"},
		{"aws.ec2.getInstance", "aws.ec2", "namespace conflict"},
		{"aws.codeArtifact.getVersion", "aws.code.artifact.getVersion", "duplicate call tool aws_code_artifact_get_version"},
	} {
		t.Run(tc.first+"/"+tc.second, func(t *testing.T) {
			_, err := catalogForActions("aws", tc.first, tc.second)
			require.ErrorContains(t, err, tc.failure)
		})
	}
}

func compileCallSchema(t *testing.T, value map[string]any) *jsonschema.Schema {
	t.Helper()
	data, err := json.Marshal(value)
	require.NoError(t, err)
	var document any
	require.NoError(t, json.Unmarshal(data, &document))
	compiler := jsonschema.NewCompiler()
	require.NoError(t, compiler.AddResource("urn:call", document))
	schema, err := compiler.Compile("urn:call")
	require.NoError(t, err)
	return schema
}

func TestCallCatalogSchemasMatchInputPreparation(t *testing.T) {
	r, err := registry.NewRegistry(nil, registry.HTTPOptions{})
	require.NoError(t, err)
	calls, err := r.CallableActions()
	require.NoError(t, err)
	inputs := map[string]*jsonschema.Schema{}
	for _, call := range calls {
		t.Run(call.Name, func(t *testing.T) {
			inputs[call.Name] = compileCallSchema(t, call.InputSchema)
			compileCallSchema(t, call.OutputSchema)
		})
	}
	for _, tc := range []struct {
		name, input string
		valid       bool
	}{
		{"github.createRelease", `{"repository":"acme/api","tagName":"v1"}`, true},
		{"github.createRelease", `{"repository":"acme/api"}`, false},
		{"github.updateRelease", `{"repository":"acme/api","tagName":"v1","draft":false}`, true},
		{"github.createPullRequest", `{"repository":"acme/api","head":"topic","title":"Ship"}`, true},
		{"github.addIssueLabel", `{"repository":"acme/api","issueNumber":"42","labels":["ready"]}`, true},
		{"github.addIssueLabel", `{"repository":"acme/api","issueNumber":"42","labels":null}`, false},
		{"jira.updateIssue", `{"project":"ENG","issueKey":"ENG-1","labels":[],"notifyUsers":false}`, true},
		{"jira.getIssue", `{"project":"ENG","issueKey":"ENG-1","token":"secret"}`, false},
		{"aws.cloudwatch.queryLogs", `{"logGroups":["/app"],"queryString":"fields @message"}`, true},
		{"aws.cloudwatch.queryLogs", `{"logGroups":"/app","queryString":"fields @message"}`, false},
		{"aws.cloudwatch.queryLogs", `{"logGroups":["/app"],"queryString":"fields @message","limit":"100"}`, false},
		{"aws.lambda.runFunction", `{"functionArn":"arn:aws:lambda:us-east-1:123456789012:function:example","payload":{"enabled":false,"items":[]}}`, true},
	} {
		var input map[string]any
		require.NoError(t, json.Unmarshal([]byte(tc.input), &input))
		require.Equal(t, tc.valid, inputs[tc.name].Validate(input) == nil, tc.name, tc.input)
		callable, err := r.GetCallableAction(tc.name)
		require.NoError(t, err)
		_, err = (core.ActionCallContext{Configuration: input}).Prepare(callable, callable.CallDefinition())
		require.Equal(t, tc.valid, err == nil, tc.name, tc.input, err)
	}
}
