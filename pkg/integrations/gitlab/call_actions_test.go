package gitlab

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func gitLabCallContext(t *testing.T, input map[string]any, responses ...*http.Response) (core.ActionCallContext, *contexts.HTTPContext) {
	t.Helper()
	transport := &contexts.HTTPContext{Responses: responses}
	input["project"] = "42"
	return core.ActionCallContext{
		Context: t.Context(), HTTP: transport, Configuration: input,
		Integration: &contexts.IntegrationContext{
			Configuration: map[string]any{"authType": AuthTypePersonalAccessToken, "accessToken": "connection-token"},
			Metadata:      Metadata{Projects: []ProjectMetadata{{ID: 42}}},
		},
	}, transport
}

func TestGitLabCallableCompanions(t *testing.T) {
	const issue = `{"id":10,"iid":7,"title":"Check release"}`
	const mergeRequest = `{"id":11,"iid":7,"state":"opened"}`
	const failedPipeline = `{"id":8,"status":"failed"}`
	const pendingPipeline = `{"id":8,"status":"pending"}`
	const canceledPipeline = `{"id":8,"status":"canceled"}`
	const job = `{"id":9,"name":"test","status":"failed"}`
	const retriedJob = `{"id":10,"name":"test","status":"pending"}`
	const cancelingJob = `{"id":9,"name":"test","status":"canceling"}`
	for _, tc := range []struct {
		name, method, path string
		input              map[string]any
		response           string
		field              string
		value              any
	}{
		{"getMergeRequest", "GET", "/merge_requests/7", map[string]any{"mergeRequestIid": "7"}, mergeRequest, "state", "opened"},
		{"listMergeRequests", "GET", "/merge_requests?page=1&per_page=20&state=opened", map[string]any{"state": "opened"}, "[" + mergeRequest + "]", "items.0.iid", float64(7)},
		{"getMergeRequestDiffs", "GET", "/merge_requests/7/diffs?page=1&per_page=20", map[string]any{"mergeRequestIid": "7"}, `[{"new_path":"app.go","too_large":true}]`, "items.0.too_large", true},
		{"listMergeRequestDiscussions", "GET", "/merge_requests/7/discussions?page=1&per_page=20", map[string]any{"mergeRequestIid": "7"}, `[{"id":"discussion","notes":[{"body":"A note"}]}]`, "items.0.notes.0.body", "A note"},
		{"listIssues", "GET", "/issues?page=2&per_page=5&search=release+%26+test", map[string]any{"page": 2, "perPage": 5, "search": "release & test"}, "[" + issue + "]", "items.0.title", "Check release"},
		{"listPipelines", "GET", "/pipelines?page=1&per_page=20&ref=main", map[string]any{"ref": "main"}, "[" + failedPipeline + "]", "items.0.status", "failed"},
		{"retryPipeline", "POST", "/pipelines/8/retry", map[string]any{"pipeline": "8"}, pendingPipeline, "status", "pending"},
		{"cancelPipeline", "POST", "/pipelines/8/cancel", map[string]any{"pipeline": "8"}, canceledPipeline, "status", "canceled"},
		{"getJob", "GET", "/jobs/9", map[string]any{"jobId": "9"}, job, "status", "failed"},
		{"listPipelineJobs", "GET", "/pipelines/8/jobs?page=1&per_page=20", map[string]any{"pipeline": "8"}, "[" + job + "]", "items.0.name", "test"},
		{"getJobLogs", "GET", "/jobs/9/trace", map[string]any{"jobId": "9"}, strings.Repeat("x", maxJobLogBytes+1), "truncated", true},
		{"getJobArtifacts", "GET", "/jobs/9/artifacts", map[string]any{"jobId": "9"}, "content", "base64", "Y29udGVudA=="},
		{"retryJob", "POST", "/jobs/9/retry", map[string]any{"jobId": "9"}, retriedJob, "id", float64(10)},
		{"cancelJob", "POST", "/jobs/9/cancel", map[string]any{"jobId": "9"}, cancelingJob, "status", "canceling"},
		{"getDeployment", "GET", "/deployments/4", map[string]any{"deploymentId": "4"}, `{"id":4,"status":"blocked"}`, "status", "blocked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := GitlabMockResponse(http.StatusOK, tc.response)
			response.Header = http.Header{"Link": {`<https://example.invalid/private?page=3>; rel="next"`}}
			responses := []*http.Response{response}
			if tc.name == "cancelPipeline" {
				responses = append([]*http.Response{GitlabMockResponse(http.StatusAccepted, "")}, responses...)
			}
			ctx, transport := gitLabCallContext(t, tc.input, responses...)
			var action core.CallableIntegrationAction
			for _, candidate := range (&GitLab{}).RunnerActions() {
				if candidate.Name() == "gitlab."+tc.name {
					action = candidate
					break
				}
			}
			require.NotNil(t, action)
			result, err := action.Call(ctx)
			require.NoError(t, err)
			require.Len(t, transport.Requests, len(responses))
			require.Equal(t, tc.method, transport.Requests[0].Method)
			require.Equal(t, "/api/v4/projects/42"+tc.path, transport.Requests[0].URL.RequestURI())
			require.Equal(t, "connection-token", transport.Requests[0].Header.Get("Private-Token"))
			if tc.name == "cancelPipeline" {
				require.Equal(t, "GET", transport.Requests[1].Method)
				require.Equal(t, "/api/v4/projects/42/pipelines/8", transport.Requests[1].URL.Path)
			}
			encoded, err := json.Marshal(result)
			require.NoError(t, err)
			var body map[string]any
			require.NoError(t, json.Unmarshal(encoded, &body))
			var field any = body
			for _, key := range strings.Split(tc.field, ".") {
				if key == "0" {
					field = field.([]any)[0]
				} else {
					field = field.(map[string]any)[key]
				}
			}
			require.Equal(t, tc.value, field)
			if strings.HasPrefix(tc.field, "items.") {
				require.Equal(t, float64(3), body["nextPage"])
				require.NotContains(t, string(encoded), "example.invalid")
			}
			if tc.name == "getJobLogs" {
				require.Len(t, body["content"].(string), maxJobLogBytes)
			}
		})
	}
}

func TestGitLabCallablePartialWrites(t *testing.T) {
	for _, tc := range []struct {
		action                          core.CallableIntegrationAction
		input                           map[string]any
		method, path, request, response string
	}{
		{&UpdateIssue{}, map[string]any{"issueIid": "7", "body": "", "assignees": []any{}, "milestone": "0"}, "PUT", "/issues/7", `{"description":"","assignee_ids":[],"milestone_id":0}`, `{"iid":7}`},
		{&UpdateMergeRequest{}, map[string]any{"mergeRequestIid": "7", "labels": []any{"ready"}, "assignees": []any{}}, "PUT", "/merge_requests/7", `{"add_labels":"ready","assignee_ids":[]}`, `{"iid":7}`},
		{&UpdateRelease{}, map[string]any{"tagName": "v1", "milestones": []any{}, "description": ""}, "PUT", "/releases/v1", `{"description":"","milestones":[]}`, `{"tag_name":"v1"}`},
		{&AcceptMergeRequest{}, map[string]any{"mergeRequestIid": "7", "sha": "head", "squash": false, "shouldRemoveSourceBranch": false}, "PUT", "/merge_requests/7/merge", `{"sha":"head","squash":false,"should_remove_source_branch":false}`, `{"iid":7,"state":"merged"}`},
	} {
		t.Run(tc.action.Name(), func(t *testing.T) {
			ctx, transport := gitLabCallContext(t, tc.input, GitlabMockResponse(http.StatusOK, tc.response))
			_, err := tc.action.Call(ctx)
			require.NoError(t, err)
			require.Len(t, transport.Requests, 1)
			request := transport.Requests[0]
			require.Equal(t, tc.method, request.Method)
			require.Equal(t, "/api/v4/projects/42"+tc.path, request.URL.Path)
			body, err := io.ReadAll(request.Body)
			require.NoError(t, err)
			require.JSONEq(t, tc.request, string(body))
		})
	}
}

func TestGitLabCallableIssueResponseLimit(t *testing.T) {
	const prefix = `{"id":10,"iid":7,"description":"`
	const suffix = `"}`
	const limit = 2 * 1024 * 1024
	for _, tc := range []struct {
		name      string
		size      int
		wantError bool
	}{
		{name: "accepts 2 MiB", size: limit},
		{name: "rejects more than 2 MiB", size: limit + 1, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := prefix + strings.Repeat("x", tc.size-len(prefix)-len(suffix)) + suffix
			response := GitlabMockResponse(http.StatusOK, body)
			response.ContentLength = -1
			ctx, _ := gitLabCallContext(t, map[string]any{"issueIid": "7"}, response)
			result, err := (&GetIssue{}).Call(ctx)
			if tc.wantError {
				require.Error(t, err)
				require.Nil(t, result)
				return
			}
			require.NoError(t, err)
			require.Len(t, result.(*Issue).Description, tc.size-len(prefix)-len(suffix))
		})
	}
}

func TestGitLabCallablePipelineAndErrors(t *testing.T) {
	ctx, transport := gitLabCallContext(t, map[string]any{"ref": "refs/heads/main"}, GitlabMockResponse(http.StatusCreated, `{"id":8,"status":"pending","web_url":"https://gitlab.example/p/-/pipelines/8"}`))
	result, err := (&RunPipeline{}).Call(ctx)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"pipeline": "8", "project": "42", "status": "pending", "web_url": "https://gitlab.example/p/-/pipelines/8"}, result)
	require.Len(t, transport.Requests, 1)
	body, err := io.ReadAll(transport.Requests[0].Body)
	require.NoError(t, err)
	require.JSONEq(t, `{"ref":"main"}`, string(body))

	ctx, transport = gitLabCallContext(t, map[string]any{"ref": "main"}, GitlabMockResponse(http.StatusServiceUnavailable, `{"error":"connection-token https://private.example"}`))
	_, err = (&RunPipeline{}).Call(ctx)
	require.EqualError(t, err, "GitLab returned HTTP 503")
	require.Len(t, transport.Requests, 1)

	ctx, transport = gitLabCallContext(t, map[string]any{"pipeline": "1.5"})
	_, err = (&GetPipeline{}).Call(ctx)
	require.ErrorAs(t, err, new(*core.ActionInputError))
	require.Empty(t, transport.Requests)
	ctx.Configuration = map[string]any{"project": "99", "pipeline": "8"}
	_, err = (&GetPipeline{}).Call(ctx)
	require.ErrorAs(t, err, new(*core.ActionInputError))
	require.Empty(t, transport.Requests)
	ctx.Configuration = map[string]any{"project": "42", "tagName": ".."}
	_, err = (&DeleteRelease{}).Call(ctx)
	require.ErrorAs(t, err, new(*core.ActionInputError))
	require.Empty(t, transport.Requests)

	ctx, transport = gitLabCallContext(t, map[string]any{"tagName": "v1", "deleteTag": true}, GitlabMockResponse(http.StatusOK, `{"tag_name":"v1"}`), GitlabMockResponse(http.StatusNoContent, ""))
	deleted, err := (&DeleteRelease{}).Call(ctx)
	require.NoError(t, err)
	require.Len(t, transport.Requests, 2)
	require.Equal(t, "DELETE", transport.Requests[0].Method)
	require.Equal(t, "/api/v4/projects/42/releases/v1", transport.Requests[0].URL.Path)
	require.Equal(t, "/api/v4/projects/42/repository/tags/v1", transport.Requests[1].URL.Path)
	require.Equal(t, true, deleted.(map[string]any)["tag_deleted"])

	ctx, transport = gitLabCallContext(t, map[string]any{"jobId": "9"}, GitlabMockResponse(http.StatusOK, strings.Repeat("x", maxJobArchiveBytes+1)))
	for _, action := range (&GitLab{}).RunnerActions() {
		if action.Name() == "gitlab.getJobArtifacts" {
			_, err = action.Call(ctx)
			require.Error(t, err)
		}
	}
	require.Len(t, transport.Requests, 1)
}
