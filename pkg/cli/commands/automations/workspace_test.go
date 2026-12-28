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
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
	clitest "github.com/superplanehq/superplane/test/support/cli"
)

func TestWatchReportsTaskOutcomeAndDetachesWithoutCancelingRun(t *testing.T) {
	const runID = "33333333-3333-3333-3333-333333333333"
	for _, test := range []struct {
		name, response, nextResponse, runDetails, outcome, errorText string
		status                                                       int
		cancel                                                       bool
	}{
		{name: "confirmed zero", response: `"status":"completed","taskOutcome":"no-task"`, outcome: "no-task"},
		{name: "unconfirmed", response: `"status":"completed"`, outcome: "unknown"},
		{name: "finished during poll", response: `"status":"running"`, nextResponse: `"status":"completed","taskOutcome":"no-task"`, runDetails: `,"state":"STATE_FINISHED","result":"RESULT_PASSED"`, outcome: "no-task"},
		{name: "unknown result", response: `"status":"unknown"`, runDetails: `,"state":"STATE_FINISHED","result":"RESULT_UNKNOWN"`, outcome: "unknown", errorText: "run finished with an unknown result"},
		{name: "cancelled remotely", response: `"status":"cancelled"`, outcome: "unknown", errorText: "run cancelled"},
		{name: "denied", status: http.StatusForbidden, outcome: "unknown", errorText: "could not read run"},
		{name: "signed out", response: `"message":"Run superplane auth login again"`, status: http.StatusUnauthorized, outcome: "unknown", errorText: "Run superplane auth login again"},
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
				case test.status != 0:
					w.WriteHeader(test.status)
					fmt.Fprintf(w, `{%s}`, response)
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
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("invalid workspace start body: %v", err)
			}
			if _, ok := body["workOrderId"]; ok {
				t.Error("workspace start must omit workOrderId")
			}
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
	require.Contains(t, progress.String(), "superplane automations run pay-canvas --workspace PAY\n")
	require.NotContains(t, progress.String(), "superplane runs retry")
}

func TestTaskAutomationRun(t *testing.T) {
	const workspace = "11111111-1111-1111-1111-111111111111"
	const canvas = "22222222-2222-2222-2222-222222222222"
	const run = "33333333-3333-3333-3333-333333333333"
	const receipt = `{"runId":"` + run + `"}`
	const secondRun = "66666666-6666-6666-6666-666666666666"
	const failedReceipt = `{"runId":"` + secondRun + `"}`
	const multiReceipt = `{"runId":"` + run + `","runIds":["` + run + `","` + secondRun + `"]}`
	const queue = "55555555-5555-5555-5555-555555555555"
	const queuedReceipt = `{"queueItemId":"` + queue + `"}`
	const factoryPath = "/api/v1/factories/" + workspace

	for _, test := range []struct {
		name, task, format, response, wantError string
		column, retryHint                       string
		status                                  int
		watch                                   bool
		queueRemoved                            bool
	}{
		{name: "watch by task key", task: "SUPER-1840", format: "json", status: http.StatusOK, response: receipt, watch: true},
		{name: "text receipt by task number", task: "1840", format: "text", status: http.StatusOK, response: receipt},
		{name: "text receipt lists every run", task: "1840", format: "text", status: http.StatusOK, response: multiReceipt},
		{name: "watch reports a failed Verify run and its tasks", task: "1840", format: "json", status: http.StatusOK, response: multiReceipt, watch: true},
		{name: "watch shows the task restart for a failed Backlog run", task: "1840", format: "json", status: http.StatusOK, response: failedReceipt, watch: true, column: "backlog", retryHint: "superplane automations run " + canvas + " --workspace SUPER --task 1840"},
		{name: "watch shows the run retry for a failed line step", task: "1840", format: "json", status: http.StatusOK, response: failedReceipt, watch: true, column: "custom-check", retryHint: "superplane runs retry " + secondRun + " --workspace SUPER"},
		{name: "watch queued by task UUID", task: "44444444-4444-4444-4444-444444444444", format: "json", status: http.StatusOK, response: queuedReceipt, watch: true},
		{name: "queued JSON receipt", task: "1840", format: "json", status: http.StatusOK, response: queuedReceipt},
		{name: "queued text receipt", task: "1840", format: "text", status: http.StatusOK, response: queuedReceipt},
		{name: "queue removed before start", task: "1840", format: "json", status: http.StatusOK, response: queuedReceipt, watch: true, queueRemoved: true},
		{name: "backend rejection", task: "SUPER-1840", format: "json", status: http.StatusForbidden, response: `{"code":7,"message":"Task is not eligible for this trigger"}`, wantError: "Task is not eligible for this trigger", watch: true},
		{name: "uncertain start", task: "SUPER-1840", format: "json", status: http.StatusServiceUnavailable, response: `{"code":14,"message":"Run service unavailable"}`, wantError: "check the workspace run history before trying again: service unavailable: Run service unavailable", watch: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			column := test.column
			if column == "" {
				column = "verify"
			}
			var starts, polls, queuePolls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.Method + " " + r.URL.Path {
				case "GET /api/v1/factories/SUPER":
					fmt.Fprintf(w, `{"factory":{"id":%q,"key":"SUPER"}}`, workspace)
				case "GET " + factoryPath + "/automations":
					fmt.Fprintf(w, `{"automations":[{"id":%q,"manifestId":"resolve-conflicts","templateId":"custom-verification","columnKey":%q}]}`, canvas, column)
				case "POST " + factoryPath + "/custom-automations/" + canvas + ":run":
					starts.Add(1)
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["workOrderId"] != test.task {
						t.Errorf("expected workOrderId string %q, got %v (decode error: %v)", test.task, body, err)
					}
					w.WriteHeader(test.status)
					fmt.Fprint(w, test.response)
				case "GET " + factoryPath + "/stage-runs/" + run:
					polls.Add(1)
					fmt.Fprintf(w, `{"run":{"status":"completed","run":{"id":%q,"canvasId":%q}}}`, run, canvas)
				case "GET " + factoryPath + "/stage-runs/" + secondRun:
					polls.Add(1)
					fmt.Fprintf(w, `{"run":{"status":"failed","run":{"id":%q,"canvasId":%q,"executions":[{"id":"execution","nodeId":"check","result":"RESULT_FAILED","resultMessage":"Check failed"}]},"createdTasks":[{"id":"follow-up","key":"SUPER-1841","title":"Fix check"}]}}`, secondRun, canvas)
				case "GET " + factoryPath + "/stage-runs/" + queue:
					if r.URL.Query().Get("includeQueued") != "true" {
						t.Errorf("expected queued lookup, got %s", r.URL.RawQuery)
					}
					if queuePolls.Add(1) == 1 {
						fmt.Fprintf(w, `{"queuedAutomationId":%q}`, canvas)
						return
					}
					if test.queueRemoved {
						w.WriteHeader(http.StatusNotFound)
						fmt.Fprint(w, `{"code":5,"message":"Not found"}`)
						return
					}
					fmt.Fprintf(w, `{"run":{"status":"completed","run":{"id":%q,"canvasId":%q}}}`, queue, canvas)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			ctx, stdout := clitest.NewCommandContext(t, server, test.format)
			ctx.API.GetConfig().AddDefaultHeader("x-organization-id", "org")
			var progress strings.Builder
			root := NewCommand(core.BindOptions{NewAPIClient: func() *openapi_client.APIClient { return ctx.API }, DefaultOutputFormat: func() string { return test.format }})
			root.SetOut(stdout)
			root.SetErr(&progress)
			root.SilenceErrors, root.SilenceUsage = true, true
			args := []string{"run", "resolve-conflicts", "--workspace", "SUPER", "--task", test.task}
			if test.watch {
				args = append(args, "--watch")
			}
			root.SetArgs(args)
			commandContext, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			err := root.ExecuteContext(commandContext)

			require.EqualValues(t, 1, starts.Load(), "start requests (command error: %v)", err)
			if test.wantError != "" {
				require.ErrorContains(t, err, test.wantError)
				require.Zero(t, polls.Load())
				require.Empty(t, stdout.String())
				require.Empty(t, progress.String())
				return
			}
			if test.response == queuedReceipt {
				if test.queueRemoved {
					require.ErrorContains(t, err, "no longer queued")
				} else {
					require.NoError(t, err)
				}
				require.Zero(t, polls.Load(), "must not follow a different run")
				if test.format == "text" {
					require.Contains(t, stdout.String(), "Queued: "+queue)
					require.Zero(t, queuePolls.Load())
					return
				}
				var receipt map[string]any
				require.NoError(t, json.Unmarshal(stdout.Bytes(), &receipt))
				require.Equal(t, queue, receipt["queue_item_id"])
				if test.watch {
					require.EqualValues(t, 2, queuePolls.Load())
					require.Contains(t, progress.String(), "Queued: "+queue)
				}
				if test.watch && !test.queueRemoved {
					require.Equal(t, queue, receipt["run_id"])
					require.Equal(t, "completed", receipt["status"])
				} else {
					require.NotContains(t, receipt, "run_id")
					require.NotContains(t, receipt, "logs_command")
					if !test.watch {
						require.Zero(t, queuePolls.Load())
						require.Equal(t, "queued", receipt["status"])
					}
				}
				return
			}
			if test.response == multiReceipt && test.watch {
				require.ErrorContains(t, err, secondRun)
				require.EqualValues(t, 2, polls.Load())
				var result struct {
					RunID string      `json:"run_id"`
					Runs  []runResult `json:"runs"`
				}
				require.NoError(t, json.Unmarshal(stdout.Bytes(), &result))
				require.Equal(t, run, result.RunID)
				require.Len(t, result.Runs, 2)
				require.Equal(t, run, result.Runs[0].RunID)
				require.Equal(t, "completed", result.Runs[0].Status)
				failed := result.Runs[1]
				require.Equal(t, secondRun, failed.RunID)
				require.Equal(t, "failed", failed.Status)
				require.Equal(t, "Check failed", failed.Failure)
				require.Len(t, failed.CreatedTasks, 1)
				require.Equal(t, "SUPER-1841", failed.CreatedTasks[0].Key)
				return
			}
			if test.retryHint != "" {
				require.ErrorContains(t, err, "run failed")
				require.Contains(t, progress.String(), test.retryHint+"\n")
				return
			}
			require.NoError(t, err)
			if test.watch {
				require.EqualValues(t, 1, polls.Load())
				var result struct {
					RunID  string `json:"run_id"`
					Status string `json:"status"`
				}
				require.NoError(t, json.Unmarshal(stdout.Bytes(), &result))
				require.Equal(t, run, result.RunID)
				require.Equal(t, "completed", result.Status)
				return
			}
			require.Zero(t, polls.Load())
			require.Contains(t, stdout.String(), "Run: "+run)
			if test.response == multiReceipt {
				require.Contains(t, stdout.String(), "Run: "+secondRun)
			}
		})
	}
}

func TestTaskAutomationRunRejectsBlankTaskBeforeAPIRequests(t *testing.T) {
	for _, task := range []string{"", " \t "} {
		t.Run(fmt.Sprintf("task=%q", task), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				http.NotFound(w, r)
			}))
			defer server.Close()
			ctx, stdout := clitest.NewCommandContext(t, server, "text")
			root := NewCommand(core.BindOptions{NewAPIClient: func() *openapi_client.APIClient { return ctx.API }})
			root.SetOut(stdout)
			root.SilenceErrors, root.SilenceUsage = true, true
			root.SetArgs([]string{"run", "resolve-conflicts", "--workspace", "SUPER", "--task=" + task})
			require.ErrorContains(t, root.ExecuteContext(t.Context()), "--task requires")
			require.Empty(t, stdout.String())
		})
	}
}
