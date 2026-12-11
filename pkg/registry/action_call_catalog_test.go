package registry_test

import (
	"encoding/json"
	"strings"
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
		{"datadog.createEvent", `{"title":"Deploy","text":"Done"}`, true},
		{"datadog.updateMonitor", `{"id":"42","options":{"notify_no_data":false,"new_group_delay":0},"tags":[]}`, true},
		{"datadog.updateMonitor", `{"id":"42","options":{"notify_no_data":null}}`, false},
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

func TestDatadogCallCatalogSeparatesRunnerActionsFromCanvas(t *testing.T) {
	r, err := registry.NewRegistry(nil, registry.HTTPOptions{})
	require.NoError(t, err)
	catalog, err := r.CallableActions()
	require.NoError(t, err)
	reads, mutations := []string{}, []string{}
	for _, action := range catalog {
		if action.Provider != "datadog" {
			continue
		}
		require.True(t, strings.HasPrefix(action.ToolName, "datadog_"))
		callable, err := r.GetCallableAction(action.Name)
		require.NoError(t, err)
		if action.ReadOnly {
			reads = append(reads, action.Method)
		} else {
			mutations = append(mutations, action.Method)
		}
		if action.Method != "createEvent" {
			_, err := r.GetAction(action.Name)
			require.Error(t, err)
		}
		if strings.HasPrefix(action.Method, "update") {
			require.True(t, callable.CallDefinition().PartialUpdate)
		}
	}
	require.ElementsMatch(t, []string{"searchEvents", "getEvent", "queryMetrics", "searchLogs", "listMonitors", "getMonitor",
		"listDowntimes", "getDowntime", "listIncidents", "getIncident", "listServices", "listHosts"}, reads)
	require.ElementsMatch(t, []string{"createEvent", "createMonitor", "updateMonitor", "deleteMonitor", "muteMonitor", "unmuteMonitor",
		"createDowntime", "updateDowntime", "cancelDowntime", "createIncident", "updateIncident"}, mutations)
	_, err = r.GetCallableAction("datadog.onErrorTrackingAlert")
	require.Error(t, err)
}
