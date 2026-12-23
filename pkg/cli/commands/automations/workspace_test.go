package automations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
	clitest "github.com/superplanehq/superplane/test/support/cli"
)

func TestWatchReportsTaskOutcomeAndDetachesWithoutCancelingRun(t *testing.T) {
	const runID = "33333333-3333-3333-3333-333333333333"
	for _, test := range []struct {
		name, response, nextResponse, runDetails, outcome, errorText string
		cancel                                                       bool
	}{
		{name: "confirmed zero", response: `"status":"completed","taskOutcome":"no-task"`, outcome: "no-task"},
		{name: "unconfirmed", response: `"status":"completed"`, outcome: "unknown"},
		{name: "finished during poll", response: `"status":"running"`, nextResponse: `"status":"completed","taskOutcome":"no-task"`, runDetails: `,"state":"STATE_FINISHED","result":"RESULT_PASSED"`, outcome: "no-task"},
		{name: "unknown result", response: `"status":"unknown"`, runDetails: `,"state":"STATE_FINISHED","result":"RESULT_UNKNOWN"`, outcome: "unknown", errorText: "run finished with an unknown result"},
		{name: "cancelled remotely", response: `"status":"cancelled"`, outcome: "unknown", errorText: "run cancelled"},
		{name: "denied", outcome: "unknown", errorText: "could not read run"},
		{name: "detached", outcome: "unknown", cancel: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				response := test.response
				if requests.Add(1) > 1 {
					response = test.nextResponse
				}
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method != http.MethodGet || r.URL.Path != "/api/v1/factories/ws/stage-runs/"+runID:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				case test.cancel:
					cancel()
				case response == "":
					w.WriteHeader(http.StatusForbidden)
				default:
					fmt.Fprintf(w, `{"run":{%s,"run":{"id":%q,"canvasId":"canvas"%s}}}`, response, runID, test.runDetails)
				}
			}))
			defer server.Close()
			ctx, _ := clitest.NewCommandContext(t, server, "json")
			ctx.Context = parent
			result := runResult{RunID: runID, TaskOutcome: "unknown"}
			var progress strings.Builder
			err := result.follow(ctx, "ws", "canvas", "", &progress)
			switch {
			case test.cancel:
				require.Error(t, err)
			case test.errorText != "":
				require.ErrorContains(t, err, test.errorText)
			default:
				require.NoError(t, err)
			}
			require.Equal(t, test.outcome, result.TaskOutcome)
			wantRequests := 1
			if test.nextResponse != "" {
				wantRequests++
			}
			require.EqualValues(t, wantRequests, requests.Load())
		})
	}
}

func TestWorkspaceAutomationRunUsesScopedManifestIDAndKeepsTasksOnFailure(t *testing.T) {
	const pay = "11111111-1111-1111-1111-111111111111"
	const ops = "22222222-2222-2222-2222-222222222222"
	const run = "33333333-3333-3333-3333-333333333333"
	var starts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/factories/PAY":
			fmt.Fprintf(w, `{"factory":{"id":%q,"key":"PAY","urlId":"abcdefgh"}}`, pay)
		case "/api/v1/factories/OPS":
			fmt.Fprintf(w, `{"factory":{"id":%q,"key":"OPS"}}`, ops)
		case "/api/v1/me":
			fmt.Fprint(w, `{"user":{"organizationId":"org"}}`)
		case "/api/v1/factories/" + pay + "/automations":
			fmt.Fprint(w, `{"automations":[{"id":"pay-canvas","name":"Scan","columnKey":"backlog","templateId":"custom-verification","manifestId":"scan"}]}`)
		case "/api/v1/factories/" + ops + "/automations":
			fmt.Fprint(w, `{"automations":[{"id":"ops-canvas","name":"Scan","columnKey":"backlog","templateId":"custom-verification","manifestId":"scan"}]}`)
		case "/api/v1/factories/" + pay + "/custom-automations/pay-canvas":
			fmt.Fprint(w, `{"customAutomation":{"settings":{"triggers":[{"startMode":"START_MODE_MANUAL","runContext":["workspace"]}]}}}`)
		case "/api/v1/factories/" + ops + "/custom-automations/ops-canvas":
			fmt.Fprint(w, `{"customAutomation":{"settings":{"triggers":[{"startMode":"START_MODE_MANUAL","runContext":["task"]}]}}}`)
		case "/api/v1/factories/" + pay + "/custom-automations/pay-canvas:run":
			starts.Add(1)
			fmt.Fprintf(w, `{"runId":%q}`, run)
		case "/api/v1/factories/" + pay + "/stage-runs/" + run:
			fmt.Fprintf(w, `{"run":{"status":"failed","run":{"id":%q,"canvasId":"pay-canvas","executions":[{"id":"execution","nodeId":"check","result":"RESULT_PASSED","outputChannels":["failed"]}]},"createdTasks":[{"id":"task","key":"PAY-42","title":"Review","number":"42"},{"id":"task","key":"PAY-42","title":"Review","number":"42"}]}}`, run)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	ctx, stdout := clitest.NewCommandContext(t, server, "json")
	var progress strings.Builder
	root := NewCommand(core.BindOptions{NewAPIClient: func() *openapi_client.APIClient { return ctx.API }, DefaultOutputFormat: func() string { return "json" }})
	root.SetOut(stdout)
	root.SetErr(&progress)
	root.SilenceErrors, root.SilenceUsage = true, true
	root.SetArgs([]string{"list", "--workspace", "PAY"})
	require.NoError(t, root.Execute())
	var listed []struct {
		ManifestID string `json:"manifestId"`
	}
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &listed))
	require.Len(t, listed, 1)
	id := listed[0].ManifestID
	root.SetArgs([]string{"describe", id, "--workspace", "PAY"})
	require.NoError(t, root.Execute())
	root.SetArgs([]string{"run", "pay-canvas", "--workspace", "OPS"})
	require.ErrorContains(t, root.Execute(), "not found")
	root.SetArgs([]string{"run", id, "--workspace", "OPS"})
	require.ErrorContains(t, root.Execute(), "requires a task")
	stdout.Reset()
	root.SetArgs([]string{"run", id, "--workspace", "PAY", "--watch"})
	require.ErrorContains(t, root.Execute(), "run failed")
	require.EqualValues(t, 1, starts.Load())
	var result struct {
		RunID        string                  `json:"run_id"`
		CreatedTasks []struct{ Link string } `json:"created_tasks"`
		FailedStep   string                  `json:"failed_step"`
		LogsCommand  string                  `json:"logs_command"`
	}
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &result))
	require.Equal(t, run, result.RunID)
	require.Len(t, result.CreatedTasks, 1)
	require.Contains(t, result.CreatedTasks[0].Link, "/org/workspaces/pay-abcdefgh/task/42")
	require.Equal(t, "check", result.FailedStep)
	require.Equal(t, "superplane runs logs "+run+" --workspace PAY", result.LogsCommand)
	require.Contains(t, progress.String(), run)
}
