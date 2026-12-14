package registry_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/gitlab"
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

func TestGitLabCallCatalogIncludesCanvasAndRunnerActions(t *testing.T) {
	r, err := registry.NewRegistry(nil, registry.HTTPOptions{})
	require.NoError(t, err)
	catalog, err := r.CallableActions()
	require.NoError(t, err)
	var discovered []string
	for _, action := range catalog {
		if action.Provider == "gitlab" {
			discovered = append(discovered, action.Name)
			_, err := r.GetCallableAction(action.Name)
			require.NoError(t, err)
		}
	}
	companions := []string{
		"gitlab.getMergeRequest", "gitlab.listMergeRequests", "gitlab.getMergeRequestDiffs", "gitlab.listMergeRequestDiscussions",
		"gitlab.listIssues", "gitlab.listPipelines", "gitlab.retryPipeline", "gitlab.cancelPipeline", "gitlab.getJob",
		"gitlab.listPipelineJobs", "gitlab.getJobLogs", "gitlab.getJobArtifacts", "gitlab.retryJob", "gitlab.cancelJob", "gitlab.getDeployment",
	}
	baseline := (&gitlab.GitLab{}).Actions()
	require.Len(t, baseline, 28)
	for _, action := range baseline {
		companions = append(companions, action.Name())
	}
	require.ElementsMatch(t, companions, discovered)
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
		{"gitlab.runPipeline", `{"project":"42","ref":"refs/heads/main","inputs":[{"name":"env","value":"test"}]}`, true},
		{"gitlab.updateIssue", `{"project":"42","issueIid":"7","body":"","assignees":[]}`, true},
		{"gitlab.updateIssue", `{"project":"42","issueIid":"7","assignees":"3"}`, false},
		{"gitlab.updateRelease", `{"project":"42","tagName":"v1","milestones":[]}`, true},
		{"gitlab.updateRelease", `{"project":"42","milestones":[]}`, false},
		{"sentry.createAlert", `{"project":"api","name":"Errors","critical":{"threshold":0,"notification":{"targetType":"team","targetIdentifier":"7"}}}`, true},
		{"sentry.enrichIssue", `{"issueId":"42","project":"api"}`, true},
		{"sentry.enrichIssue", `{"issue":{"id":"42"}}`, false},
		{"sentry.updateIssue", `{"issueId":"42","assignedTo":"","isSubscribed":false}`, true},
		{"sentry.listIssues", `{"limit":101}`, false},
		{"linear.updateIssue", `{"team":"t1","issue":"ENG-42","priority":"0","labels":[],"assignee":""}`, true},
		{"linear.updateIssue", `{"team":"t1","issue":"ENG-42","labels":"l1"}`, false},
		{"linear.updateIssue", `{"team":"t1","issue":"ENG-42","assignee":null}`, false},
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

func TestSentryCatalogIncludesCanvasActionsAndDiagnosticReads(t *testing.T) {
	r, err := registry.NewRegistry(nil, registry.HTTPOptions{})
	require.NoError(t, err)
	provider, err := r.GetIntegration("sentry")
	require.NoError(t, err)
	catalog, err := r.CallableActions()
	require.NoError(t, err)
	discovered := map[string]registry.ActionCall{}
	for _, call := range catalog {
		if call.Provider == "sentry" {
			discovered[call.Name] = call
			require.True(t, strings.HasPrefix(call.ToolName, "sentry_"))
			_, err := r.GetCallableAction(call.Name)
			require.NoError(t, err)
		}
	}
	for _, canvasAction := range provider.Actions() {
		require.Contains(t, discovered, canvasAction.Name())
	}
	for _, name := range []string{"listIssues", "listIssueEvents", "getIssueEvent", "listProjects", "listReleases"} {
		require.True(t, discovered["sentry."+name].ReadOnly, name)
	}
	require.NotContains(t, discovered, "sentry.onIssue")
}
