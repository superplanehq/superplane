package sentry

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func runnerSentryAction(t *testing.T, name string) core.CallableIntegrationAction {
	t.Helper()
	for _, action := range (&Sentry{}).RunnerActions() {
		if action.Name() == "sentry."+name {
			return action
		}
	}
	t.Fatalf("Sentry action %s is unavailable", name)
	return nil
}

func checkSentryResultSchema(t *testing.T, action core.CallableIntegrationAction, result any) {
	t.Helper()
	decode := func(value any) any {
		data, err := json.Marshal(value)
		require.NoError(t, err)
		var document any
		require.NoError(t, json.Unmarshal(data, &document))
		return document
	}
	compiler := jsonschema.NewCompiler()
	require.NoError(t, compiler.AddResource("urn:sentry:call", decode(action.CallDefinition().OutputSchema)))
	schema, err := compiler.Compile("urn:sentry:call")
	require.NoError(t, err)
	require.NoError(t, schema.Validate(decode(result)))
}

func callTestAction(t *testing.T, action core.CallableIntegrationAction, input map[string]any, httpContext *contexts.HTTPContext) (any, error) {
	t.Helper()
	ctx, err := (core.ActionCallContext{
		Context: t.Context(), HTTP: httpContext, Configuration: input,
		Integration: &contexts.IntegrationContext{
			Configuration: map[string]any{"baseUrl": "https://sentry.io", "userToken": "test-token"},
			Metadata:      Metadata{Organization: &OrganizationSummary{Slug: "example"}},
		},
	}).Prepare(action, action.CallDefinition())
	if err != nil {
		return nil, err
	}
	return action.Call(ctx)
}

func TestCallableAlertUpdatePreservesPresenceAndProjects(t *testing.T) {
	httpContext := &contexts.HTTPContext{Responses: []*http.Response{
		sentryMockResponse(200, `{"id":"42","name":"Errors","aggregate":"count()","query":"is:unhandled","timeWindow":5,"dataset":"errors","queryType":1,"eventTypes":["error"],"projects":["api","backend"],"triggers":[{"label":"critical","alertThreshold":3,"actions":[{"type":"email","targetType":"user","targetIdentifier":"7"}]}]}`),
		sentryMockResponse(200, `{"id":"42","name":"Errors"}`),
	}}
	_, err := callTestAction(t, &UpdateAlert{}, map[string]any{
		"alertId": "42", "project": "api", "query": "", "eventTypes": []any{},
		"critical": map[string]any{"threshold": float64(0)},
	}, httpContext)
	require.NoError(t, err)
	require.Len(t, httpContext.Requests, 2)
	require.Equal(t, http.MethodPut, httpContext.Requests[1].Method)
	var body map[string]any
	require.NoError(t, json.NewDecoder(httpContext.Requests[1].Body).Decode(&body))
	require.Equal(t, "", body["query"])
	require.Equal(t, []any{}, body["eventTypes"])
	require.Equal(t, []any{"api", "backend"}, body["projects"])
	require.Equal(t, "errors", body["dataset"])
	require.Equal(t, float64(0), body["triggers"].([]any)[0].(map[string]any)["alertThreshold"])
}

func TestCallableIssuesKeepCursorWithinSelectedOrganization(t *testing.T) {
	action := runnerSentryAction(t, "listIssues")
	page := sentryMockResponse(200, `[{"id":"42","project":{"id":"9","slug":"api"}}]`)
	page.Header.Set("Link", `<https://other.example/api/0/organizations/other/issues/?cursor=1:2:0>; rel="next"; results="true"; cursor="1:2:0"`)
	httpContext := &contexts.HTTPContext{Responses: []*http.Response{page, sentryMockResponse(200, `[]`)}}
	result, err := callTestAction(t, action, map[string]any{"query": "is:unresolved"}, httpContext)
	require.NoError(t, err)
	checkSentryResultSchema(t, action, result)
	require.Equal(t, "1:2:0", result.(map[string]any)["nextCursor"])
	result, err = callTestAction(t, action, map[string]any{"cursor": "1:2:0"}, httpContext)
	require.NoError(t, err)
	require.Equal(t, "", result.(map[string]any)["nextCursor"])
	require.Equal(t, "https://sentry.io/api/0/organizations/example/issues/?cursor=1%3A2%3A0&per_page=25&query=", httpContext.Requests[1].URL.String())
	_, err = callTestAction(t, action, map[string]any{"cursor": "https://other.example/issues"}, httpContext)
	require.Error(t, err)
	require.Len(t, httpContext.Requests, 2)
}

func TestCallableSentryDiscoveryReads(t *testing.T) {
	const issue = `{"id":"42","project":{"slug":"api","id":"9"}}`
	const project = `{"slug":"api","id":"9","name":"API"}`
	const event = `{"eventID":"abc","release":{"version":"api@v1"},"entries":[{"type":"request","data":{"headers":[["Authorization","private-header"],["Accept","text/plain"]],"cookies":{"session":"private-cookie"}}},{"type":"exception","data":{"values":[{"type":"Error","stacktrace":{"frames":[{"filename":"worker.go"}]}}]}}]}`
	for _, tc := range []struct {
		name  string
		input map[string]any
		paths []string
		body  []string
	}{
		{"listProjects", map[string]any{}, []string{"/api/0/organizations/example/projects/"}, []string{"[" + project + "]"}},
		{"listReleases", map[string]any{"project": "api"}, []string{"/api/0/projects/example/api/", "/api/0/organizations/example/releases/"}, []string{project, `[{"id":8,"version":"api@v1","projects":[{"slug":"api"}]}]`}},
		{"listIssueEvents", map[string]any{"issueId": "42", "project": "api"}, []string{"/api/0/organizations/example/issues/42/", "/api/0/organizations/example/issues/42/events/"}, []string{issue, `[{"eventID":"abc"}]`}},
		{"getIssueEvent", map[string]any{"issueId": "42", "eventId": "latest"}, []string{"/api/0/organizations/example/issues/42/", "/api/0/organizations/example/issues/42/events/latest/"}, []string{issue, event}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			httpContext := &contexts.HTTPContext{}
			for _, body := range tc.body {
				httpContext.Responses = append(httpContext.Responses, sentryMockResponse(200, body))
			}
			action := runnerSentryAction(t, tc.name)
			result, err := callTestAction(t, action, tc.input, httpContext)
			require.NoError(t, err)
			checkSentryResultSchema(t, action, result)
			require.Len(t, httpContext.Requests, len(tc.paths))
			for i, path := range tc.paths {
				require.Equal(t, path, httpContext.Requests[i].URL.Path)
			}
			if tc.name == "getIssueEvent" {
				encoded, err := json.Marshal(result)
				require.NoError(t, err)
				require.Contains(t, string(encoded), "worker.go")
				require.Contains(t, string(encoded), "api@v1")
				require.Contains(t, string(encoded), "text/plain")
				require.NotContains(t, string(encoded), "private-")
			}
		})
	}
}

func TestCallableSentryBaselineReads(t *testing.T) {
	const alert = `{"id":"24","name":"Errors","projects":["api"]}`
	const issue = `{"id":"42","title":"API failure","status":"unresolved","project":{"id":"9","slug":"api"}}`
	for _, tc := range []struct {
		action core.CallableIntegrationAction
		input  map[string]any
		paths  []string
		bodies []string
		result string
	}{
		{&GetAlert{}, map[string]any{"alertId": "24", "project": "api"},
			[]string{"/api/0/organizations/example/alert-rules/24/"}, []string{alert}, "Errors"},
		{&ListAlerts{}, map[string]any{"project": "api"},
			[]string{"/api/0/organizations/example/alert-rules/"}, []string{`[{"id":"17","name":"Frontend","projects":["frontend"]},` + alert + `]`}, "Errors"},
		{&GetIssue{}, map[string]any{"issueId": "42"},
			[]string{"/api/0/organizations/example/issues/42/", "/api/0/organizations/example/issues/42/events/"}, []string{issue, `[{"eventID":"recent-event"}]`}, "recent-event"},
	} {
		t.Run(tc.action.Name(), func(t *testing.T) {
			httpContext := &contexts.HTTPContext{}
			for _, body := range tc.bodies {
				httpContext.Responses = append(httpContext.Responses, sentryMockResponse(200, body))
			}
			result, err := callTestAction(t, tc.action, tc.input, httpContext)
			require.NoError(t, err)
			checkSentryResultSchema(t, tc.action, result)
			require.Len(t, httpContext.Requests, len(tc.paths))
			for i, path := range tc.paths {
				require.Equal(t, path, httpContext.Requests[i].URL.Path)
			}
			encoded, err := json.Marshal(result)
			require.NoError(t, err)
			require.Contains(t, string(encoded), tc.result)
			require.NotContains(t, string(encoded), "Frontend")
		})
	}
}

func TestCallableSentryEnrichmentKeepsIssueWhenEventReadFails(t *testing.T) {
	httpContext := &contexts.HTTPContext{Responses: []*http.Response{
		sentryMockResponse(200, `{"id":"42","title":"API failure","project":{"slug":"api","id":"9"}}`),
		sentryMockResponse(403, `private provider error`), sentryMockResponse(404, `private event error`),
	}}
	action := &EnrichIssue{}
	result, err := callTestAction(t, action, map[string]any{"issueId": "42"}, httpContext)
	require.NoError(t, err)
	checkSentryResultSchema(t, action, result)
	output := result.(map[string]any)
	require.Nil(t, output["event"])
	require.NotEmpty(t, output["warnings"])
	require.Contains(t, output["description"], "API failure")
	require.NotContains(t, output["description"], "private")
}

func TestCallableIssueUpdateSendsOnlySuppliedFields(t *testing.T) {
	const issue = `{"id":"42","status":"ignored","project":{"slug":"api","id":"9"}}`
	httpContext := &contexts.HTTPContext{Responses: []*http.Response{
		sentryMockResponse(200, issue), sentryMockResponse(200, issue),
	}}
	action := &UpdateIssue{}
	result, err := callTestAction(t, action, map[string]any{
		"issueId": "42", "project": "api", "assignedTo": "", "isSubscribed": false,
	}, httpContext)
	require.NoError(t, err)
	checkSentryResultSchema(t, action, result)
	require.Len(t, httpContext.Requests, 2)
	request := httpContext.Requests[1]
	require.Equal(t, http.MethodPut, request.Method)
	require.Equal(t, "/api/0/organizations/example/issues/42/", request.URL.Path)
	var body map[string]any
	require.NoError(t, json.NewDecoder(request.Body).Decode(&body))
	require.Equal(t, map[string]any{"assignedTo": "", "isSubscribed": false}, body)
}

func TestCallableIssueUpdateAcceptsAssigneesOnLaterPages(t *testing.T) {
	const issue = `{"id":"42","project":{"slug":"api","id":"9"}}`
	for _, tc := range []struct {
		assignee string
		resource string
		matches  string
	}{
		{"user:7", "members", `[{"user":{"id":"7","name":"Developer"}}]`},
		{"team:7", "teams", `[{"id":"7","name":"API"}]`},
	} {
		t.Run(tc.assignee, func(t *testing.T) {
			firstPage := sentryMockResponse(200, `[]`)
			firstPage.Header.Set("Link", `<https://other.example/unrelated/?cursor=1:2:0>; rel="next"; results="true"; cursor="1:2:0"`)
			lastPage := sentryMockResponse(200, tc.matches)
			lastPage.Header.Set("Link", `<https://other.example/unrelated/?cursor=1:3:0>; rel="next"; results="false"; cursor="1:3:0"`)
			httpContext := &contexts.HTTPContext{Responses: []*http.Response{sentryMockResponse(200, issue)}}
			for _, resource := range []string{"members", "teams"} {
				if resource == tc.resource {
					httpContext.Responses = append(httpContext.Responses, firstPage, lastPage)
				} else {
					httpContext.Responses = append(httpContext.Responses, sentryMockResponse(200, `[]`))
				}
			}
			httpContext.Responses = append(httpContext.Responses, sentryMockResponse(200, issue))

			_, err := callTestAction(t, &UpdateIssue{}, map[string]any{"issueId": "42", "assignedTo": tc.assignee}, httpContext)
			require.NoError(t, err)
			require.Len(t, httpContext.Requests, 5)
			var pageURLs []string
			for _, request := range httpContext.Requests {
				if request.URL.Query().Get("cursor") != "" {
					pageURLs = append(pageURLs, request.URL.String())
				}
			}
			require.Equal(t, []string{"https://sentry.io/api/0/projects/example/api/" + tc.resource + "/?cursor=1%3A2%3A0"}, pageURLs)
			write := httpContext.Requests[4]
			require.Equal(t, http.MethodPut, write.Method)
			var body map[string]any
			require.NoError(t, json.NewDecoder(write.Body).Decode(&body))
			require.Equal(t, tc.assignee, body["assignedTo"])
		})
	}
}

func TestCallableSentryMutationBoundaries(t *testing.T) {
	const issue = `{"id":"42","project":{"slug":"api","id":"9"}}`
	const rule = `{"id":"24","name":"Errors","projects":["api"]}`
	t.Run("alert deletion", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{Responses: []*http.Response{
			sentryMockResponse(200, rule), sentryMockResponse(200, rule), sentryMockResponse(204, ""),
		}}
		action := &DeleteAlert{}
		_, err := callTestAction(t, action, map[string]any{"alertId": "24", "project": "frontend"}, httpContext)
		require.Error(t, err)
		require.Len(t, httpContext.Requests, 1)
		result, err := callTestAction(t, action, map[string]any{"alertId": "24", "project": "api"}, httpContext)
		require.NoError(t, err)
		checkSentryResultSchema(t, action, result)
		require.Equal(t, DeleteAlertOutput{ID: "24", Name: "Errors", Deleted: true}, result)
		require.Len(t, httpContext.Requests, 3)
		require.Equal(t, http.MethodDelete, httpContext.Requests[2].Method)
	})
	t.Run("assignee from another project", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{Responses: []*http.Response{
			sentryMockResponse(200, issue), sentryMockResponse(200, `[]`), sentryMockResponse(200, `[{"id":"8","name":"API"}]`),
		}}
		_, err := callTestAction(t, &UpdateIssue{}, map[string]any{"issueId": "42", "assignedTo": "team:7"}, httpContext)
		require.Error(t, err)
		require.Len(t, httpContext.Requests, 3)
		for _, request := range httpContext.Requests {
			require.Equal(t, http.MethodGet, request.Method)
		}
	})
	t.Run("repository outside the selected GitHub installation", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{Responses: []*http.Response{
			sentryMockResponse(200, issue), sentryMockResponse(200, `{"id":"8","status":"active","provider":{"key":"github"}}`),
			sentryMockResponse(200, `{"repos":[{"identifier":"acme/other"}]}`),
		}}
		_, err := callTestAction(t, &LinkGitHubIssue{}, map[string]any{
			"issueId": "42", "githubIntegrationId": "8", "repo": "acme/api", "externalIssue": "2",
		}, httpContext)
		require.Error(t, err)
		require.Len(t, httpContext.Requests, 3)
		require.Equal(t, "/api/0/organizations/example/integrations/8/repos/", httpContext.Requests[2].URL.Path)
		require.Equal(t, "true", httpContext.Requests[2].URL.Query().Get("accessibleOnly"))
		require.Equal(t, http.MethodGet, httpContext.Requests[2].Method)
	})
}

func TestCallableSentryWrites(t *testing.T) {
	const project = `{"id":"9","slug":"api","name":"API"}`
	const issue = `{"id":"42","project":{"id":"9","slug":"api"}}`
	const release = `{"id":8,"version":"api@v1","projects":[{"slug":"api"}]}`
	start := time.Now().UTC().Truncate(time.Second).Add(123 * time.Millisecond)
	started := start.Format(time.RFC3339Nano)
	finished := start.Add(time.Minute).In(time.FixedZone("UTC-05", -5*60*60)).Format(time.RFC3339)
	for _, tc := range []struct {
		action    core.CallableIntegrationAction
		input     map[string]any
		responses []string
		method    string
		path      string
		body      string
	}{
		{&CreateAlert{}, map[string]any{"project": "api", "name": "Errors", "critical": map[string]any{
			"threshold": 0, "notification": map[string]any{"targetType": "team", "targetIdentifier": "7"},
		}}, []string{project, `[]`, `[{"id":"7","name":"API"}]`, `{"id":"24","name":"Errors","projects":["api"]}`},
			http.MethodPost, "/api/0/organizations/example/alert-rules/", `{"name":"Errors","aggregate":"count()","timeWindow":60,"projects":["api"],"query":"","thresholdType":0,"triggers":[{"label":"critical","alertThreshold":0,"actions":[{"type":"email","targetType":"team","targetIdentifier":"7"}]}],"dataset":"events","queryType":0,"eventTypes":["default","error"]}`},
		{&CreateRelease{}, map[string]any{"project": "api", "version": "api@v1", "commits": []any{map[string]any{"id": "abc123", "timestamp": started}}}, []string{project, release},
			http.MethodPost, "/api/0/organizations/example/releases/", fmt.Sprintf(`{"version":"api@v1","projects":["api"],"commits":[{"id":"abc123","timestamp":%q}]}`, started)},
		{&CreateDeploy{}, map[string]any{"project": "api", "releaseVersion": "api@v1", "environment": "test", "dateStarted": started, "dateFinished": finished}, []string{project, release, `{"id":"11","environment":"test"}`},
			http.MethodPost, "/api/0/organizations/example/releases/api@v1/deploys/", fmt.Sprintf(`{"projects":["api"],"environment":"test","dateStarted":%q,"dateFinished":%q}`, started, finished)},
		{&LinkGitHubIssue{}, map[string]any{"issueId": "42", "githubIntegrationId": "8", "repo": "acme/api", "externalIssue": "2"},
			[]string{issue, `{"id":"8","status":"active","provider":{"key":"github"}}`, `{"repos":[{"identifier":"acme/api"}]}`, `{"key":"2","url":"https://github.com/acme/api/issues/2"}`},
			http.MethodPut, "/api/0/organizations/example/issues/42/integrations/8/", `{"repo":"acme/api","externalIssue":2}`},
	} {
		t.Run(tc.action.Name(), func(t *testing.T) {
			httpContext := &contexts.HTTPContext{}
			for _, response := range tc.responses {
				httpContext.Responses = append(httpContext.Responses, sentryMockResponse(200, response))
			}
			result, err := callTestAction(t, tc.action, tc.input, httpContext)
			require.NoError(t, err)
			checkSentryResultSchema(t, tc.action, result)
			require.Len(t, httpContext.Requests, len(tc.responses))
			for _, read := range httpContext.Requests[:len(tc.responses)-1] {
				require.Equal(t, http.MethodGet, read.Method)
			}
			write := httpContext.Requests[len(tc.responses)-1]
			require.Equal(t, tc.method, write.Method)
			require.Equal(t, tc.path, write.URL.Path)
			var body json.RawMessage
			require.NoError(t, json.NewDecoder(write.Body).Decode(&body))
			require.JSONEq(t, tc.body, string(body))
		})
	}
}
