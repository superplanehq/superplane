package registry_test

import (
	"encoding/json"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/registry"
	_ "github.com/superplanehq/superplane/pkg/registryimports"
)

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
		{"pagerduty.listIncidents", `{"services":["P123"],"offset":0,"total":false}`, true},
		{"pagerduty.updateIncident", `{"incidentId":"P123","assignees":[],"description":""}`, true},
		{"pagerduty.updateIncident", `{"incidentId":"P123","description":null}`, false},
		{"pagerduty.requestResponders", `{"incidentId":"P123","requesterId":"PU1","message":"Help","targets":[{"id":"PU2","type":"user_reference"}]}`, true},
		{"pagerduty.requestResponders", `{"incidentId":"P123","requesterId":"PU1","message":"Help","targets":[{"id":"PU2"}]}`, false},
		{"pagerduty.getResponderRequest", `{"incidentId":"P123","responderRequestId":"PREQ"}`, true},
		{"pagerduty.getResponderRequest", `{"incidentId":"P123","requestedAt":"2026-12-11T18:17:00Z"}`, true},
		{"pagerduty.getResponderRequest", `{"incidentId":"P123"}`, false},
		{"pagerduty.getResponderRequest", `{"incidentId":"P123","responderRequestId":"PREQ","requestedAt":"2026-12-11T18:17:00Z"}`, false},
		{"pagerduty.getResponderRequest", `{"incidentId":"P123","requestedAt":""}`, false},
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
