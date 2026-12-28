package runs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

const (
	fixtureWorkspace = "11111111-1111-1111-1111-111111111111"
	fixtureRun       = "22222222-2222-2222-2222-222222222222"
)

type savedRunTarget struct {
	testing    *testing.T
	workspace  string
	automation string
}

func (c savedRunTarget) GetActiveApp() string       { return c.automation }
func (c savedRunTarget) GetActiveWorkspace() string { return c.workspace }
func (c savedRunTarget) GetURL() string             { return "" }
func (c savedRunTarget) SetActiveApp(string) error {
	c.testing.Error("command changed the active automation")
	return nil
}
func (c savedRunTarget) SetActiveWorkspace(string) error {
	c.testing.Error("command changed the active workspace")
	return nil
}

func executeRuns(t *testing.T, server *httptest.Server, target savedRunTarget, args ...string) (string, error) {
	t.Helper()
	stdout, _, err := executeRunsWithProgress(t, server, target, args...)
	return stdout, err
}

func executeRunsWithProgress(t *testing.T, server *httptest.Server, target savedRunTarget, args ...string) (string, string, error) {
	t.Helper()
	configuration := openapi_client.NewConfiguration()
	configuration.Servers = openapi_client.ServerConfigurations{{URL: server.URL}}
	configuration.AddDefaultHeader("x-organization-id", "org")
	api := openapi_client.NewAPIClient(configuration)
	root := NewCommand(core.BindOptions{NewAPIClient: func() *openapi_client.APIClient { return api }, NewConfigContext: func() core.ConfigContext { return target }})
	root.PersistentFlags().StringP("output", "o", "", "output format")
	root.SilenceErrors, root.SilenceUsage = true, true
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetIn(bytes.NewReader(nil))
	root.SetArgs(args)
	err := root.Execute()
	return stdout.String(), stderr.String(), err
}

func TestWorkspaceRunRetry(t *testing.T) {
	const replacement = "33333333-3333-3333-3333-333333333333"
	for _, tc := range []struct {
		name     string
		args     []string
		queued   bool
		rejected bool
	}{
		{name: "text uses active workspace"},
		{name: "workspace key works without workspace read access", args: []string{"--workspace", "DEMO", "-o", "json"}},
		{name: "watch follows queued replacement", args: []string{"--watch", "-o", "json"}, queued: true},
		{name: "text watch links to the admitted attempt", args: []string{"--watch"}, queued: true},
		{name: "watch reports rejected admission", args: []string{"--watch", "-o", "json"}, queued: true, rejected: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts, polls atomic.Int32
			ref := fixtureWorkspace
			if len(tc.args) > 0 && tc.args[0] == "--workspace" {
				ref = tc.args[1]
			}
			base := "/api/v1/factories/" + ref + "/stage-runs/"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/api/v1/factories/DEMO":
					http.Error(w, `{"message":"factories:read required"}`, http.StatusForbidden)
				case r.Method == http.MethodPost && r.URL.Path == base+fixtureRun+"/retry":
					posts.Add(1)
					if tc.queued {
						fmt.Fprintf(w, `{"retriedRunId":%q,"queueItemId":%q,"automationId":"canvas"}`, fixtureRun, replacement)
						return
					}
					fmt.Fprintf(w, `{"retriedRunId":%q,"runId":%q,"link":"https://example.com/retry"}`, fixtureRun, replacement)
				case r.Method == http.MethodGet && r.URL.Path == base+replacement && tc.queued:
					switch polls.Add(1) {
					case 1:
						assert.Equal(t, "true", r.URL.Query().Get("includeQueued"))
						if tc.rejected {
							fmt.Fprint(w, `{"queuedAutomationId":"canvas","run":{"status":"failed"}}`)
							return
						}
						fmt.Fprint(w, `{"queuedAutomationId":"canvas"}`)
					case 2:
						fmt.Fprintf(w, `{"run":{"status":"running","run":{"id":%q,"canvasId":"canvas"}}}`, replacement)
					default:
						assert.Equal(t, "true", r.URL.Query().Get("exactRun"))
						fmt.Fprintf(w, `{"run":{"status":"failed","run":{"id":%q,"canvasId":"canvas"}}}`, replacement)
					}
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			target := savedRunTarget{testing: t, workspace: fixtureWorkspace}
			if len(tc.args) > 0 && tc.args[0] == "--workspace" {
				target.workspace = "OTHER"
			}
			stdout, stderr, err := executeRunsWithProgress(t, server, target, append([]string{"retry", fixtureRun}, tc.args...)...)
			require.EqualValues(t, 1, posts.Load())
			if len(tc.args) == 0 {
				require.NoError(t, err)
				require.Contains(t, stdout, "Retried run: "+fixtureRun)
				require.Contains(t, stdout, "Run: "+replacement)
				require.Contains(t, stdout, "https://example.com/retry")
				return
			}
			if tc.queued && len(tc.args) == 1 {
				require.ErrorContains(t, err, "run failed")
				require.Contains(t, stdout, "stageRunExact="+replacement)
				require.NotContains(t, stdout, "stageRun="+replacement)
				return
			}
			var receipt retryReceipt
			require.NoError(t, json.Unmarshal([]byte(stdout), &receipt))
			require.Equal(t, fixtureRun, receipt.RetriedRunID)
			if tc.rejected {
				require.ErrorContains(t, err, "could not start")
				require.Equal(t, "failed", receipt.Status)
				require.Equal(t, replacement, receipt.QueueItemID)
				require.Empty(t, receipt.RunID)
				require.NotContains(t, stderr, "superplane runs retry")
				return
			}
			require.Equal(t, replacement, receipt.RunID)
			if tc.queued {
				require.ErrorContains(t, err, "run failed")
				require.EqualValues(t, 3, polls.Load())
				require.Equal(t, replacement, receipt.QueueItemID)
				require.Equal(t, "failed", receipt.Status)
				require.Contains(t, receipt.Link, "stageRunExact="+replacement)
				require.Contains(t, stderr, "superplane runs retry "+replacement+" --workspace "+fixtureWorkspace+"\n")
				return
			}
			require.NoError(t, err)
			require.Equal(t, "https://example.com/retry", receipt.Link)
			require.Empty(t, stderr)
		})
	}
}

func TestWorkspaceRunRetryDoesNotFollowWriteRedirect(t *testing.T) {
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts.Add(1)
		}
		if r.URL.Path == "/redirected" {
			t.Error("retry followed a redirect")
			return
		}
		http.Redirect(w, r, "/redirected", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	stdout, err := executeRuns(t, server, savedRunTarget{testing: t, workspace: fixtureWorkspace}, "retry", fixtureRun, "-o", "json")
	require.ErrorContains(t, err, "check the workspace run history before trying again")
	require.Empty(t, stdout)
	require.EqualValues(t, 1, posts.Load())
}

func TestWorkspaceRunList(t *testing.T) {
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			queries := make(chan url.Values, 4)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/v1/factories/DEMO/stage-runs":
					query := r.URL.Query()
					queries <- query
					id, next := "newer", "next-page"
					if query.Get("cursor") == "next-page" {
						id, next = "older", ""
					}
					fmt.Fprintf(w, `{"workspaceId":%q,"runs":[{"stageKey":"backlog","status":"failed","run":{"id":%q,"canvasId":"automation-1","createdAt":"2026-01-15T10:00:00Z"}}],"totalCount":2,"nextCursor":%q}`, fixtureWorkspace, id, next)
				default:
					t.Errorf("unexpected request: %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			target := savedRunTarget{testing: t, workspace: "OTHER", automation: "canvas-001"}
			stdout, err := executeRuns(t, server, target, "list", "--workspace", "DEMO", "--task", "DEMO-7", "--all", "-o", format)
			require.NoError(t, err)
			require.Contains(t, stdout, "newer")
			require.Contains(t, stdout, "older")
			require.NotContains(t, stdout, "next-page")
			require.Len(t, queries, 2)
			first, next := <-queries, <-queries
			require.Equal(t, "DEMO-7", first.Get("workOrderId"))
			require.Equal(t, "true", first.Get("taskHistory"))
			require.Equal(t, "next-page", next.Get("cursor"))
			require.Empty(t, first.Get("automationId"))

			started := time.Now()
			stdout, err = executeRuns(t, server, target, "list", "--workspace", "DEMO", "--stage", "backlog", "--status", "failed", "--since", "2h", "--limit", "1", "-o", format)
			require.NoError(t, err)
			require.Contains(t, stdout, "next-page")
			require.Contains(t, stdout, "2026-01-15T10:00:00Z")
			require.Len(t, queries, 1)
			query := <-queries
			require.Equal(t, "true", query.Get("workspaceHistory"))
			require.Equal(t, "backlog", query.Get("stageKey"))
			require.Equal(t, "failed", query.Get("status"))
			require.Equal(t, "1", query.Get("limit"))
			since, err := time.Parse(time.RFC3339, query.Get("since"))
			require.NoError(t, err)
			require.WithinDuration(t, started.Add(-2*time.Hour), since, 2*time.Second)
			if format == "json" {
				var result struct{ WorkspaceID string }
				require.NoError(t, json.Unmarshal([]byte(stdout), &result))
				require.Equal(t, fixtureWorkspace, result.WorkspaceID)
			}
		})
	}
}

func TestWorkspaceRunDescribeAndTrace(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/factories/DEMO/stage-runs/" + fixtureRun:
			assert.Equal(t, "true", r.URL.Query().Get("includeTrace"))
			assert.Equal(t, "true", r.URL.Query().Get("includeQueued"))
		case "/api/v1/runs/" + fixtureRun:
		default:
			t.Errorf("unexpected request: %s", r.URL)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{
			"run":{"status":"failed","stageKey":"verify","run":{"id":%q,"canvasId":"automation-1",
			"createdAt":"2026-01-15T10:00:00Z","errors":["No model is available"],"rootEvent":{"id":"root-event","data":{"input":"payload"}},"queueItems":[{"id":"waiting-step"}],
			"executions":[{"id":"e2","nodeId":"check","createdAt":"2026-01-15T10:00:02Z","updatedAt":"2026-01-16T10:00:05Z","state":"STATE_FINISHED","result":"RESULT_PASSED","outputChannels":["failed"]},
			{"id":"early","nodeId":"setup","createdAt":"2026-01-15T10:00:01Z"},
			{"id":"e1","nodeId":"check","createdAt":"2026-01-15T10:00:02Z","updatedAt":"2026-01-16T10:00:05Z","state":"STATE_FINISHED","result":"RESULT_FAILED","resultMessage":"Native error"},
			{"id":"e3","nodeId":"check","createdAt":"2026-01-15T10:00:06Z","state":"STATE_FINISHED","result":"RESULT_PASSED","outputChannels":["failed"]}]}},
			"trace":{"organizationId":"org-1","workspaceId":%q,"taskIds":["task-1"],"attempts":[
			{"executionId":"e2","runnerTaskId":"runner-task-1","runnerId":"runner-1","fleetId":"fleet-1","finishedAt":"2026-01-15T10:00:05Z","failureMessage":"Tests failed","completionStatus":"failed"},
			{"executionId":"e3","completionStatus":"canceled","failureMessage":"Runner terminated"}]}}`, fixtureRun, fixtureWorkspace)
	}))
	defer server.Close()
	target := savedRunTarget{testing: t, workspace: "DEMO", automation: "canvas-001"}
	_, err := executeRuns(t, server, savedRunTarget{testing: t}, "describe", fixtureRun, "--attempts", "--automation", "different-automation")
	require.ErrorContains(t, err, "does not belong to automation")
	for _, command := range []struct {
		name   string
		args   []string
		target savedRunTarget
	}{
		{"default", []string{"describe", fixtureRun}, savedRunTarget{testing: t}},
		{"different saved target", []string{"describe", fixtureRun}, savedRunTarget{testing: t, workspace: "OTHER", automation: "canvas-001"}},
		{"attempts", []string{"describe", fixtureRun, "--attempts", "--automation", "automation-1"}, savedRunTarget{testing: t}},
		{"full", []string{"describe", fixtureRun, "--full", "--automation", "automation-1"}, savedRunTarget{testing: t, workspace: "OTHER", automation: "canvas-001"}},
		{"explicit workspace", []string{"describe", fixtureRun, "--workspace", "DEMO"}, target},
		{"trace", []string{"trace", fixtureRun}, target},
	} {
		t.Run(command.name, func(t *testing.T) {
			stdout, err := executeRuns(t, server, command.target, command.args...)
			require.NoError(t, err)
			require.Contains(t, stdout, "No model is available")
			require.Contains(t, stdout, "Tests failed")
			require.Contains(t, stdout, "runner-task-1")
			require.Contains(t, stdout, "check (attempt 2)")
			require.Regexp(t, `(?m)^Result\s+Cancelled$`, stdout)
			stdout, err = executeRuns(t, server, command.target, append(command.args, "-o", "json")...)
			require.NoError(t, err)
			var result workspaceRunDetail
			require.NoError(t, json.Unmarshal([]byte(stdout), &result))
			require.Contains(t, stdout, "No model is available")
			require.Len(t, result.Attempts, 4)
			require.Equal(t, fixtureWorkspace, result.WorkspaceID)
			require.Equal(t, "early", result.Attempts[0].ExecutionID)
			require.Equal(t, "e1", result.Attempts[1].ExecutionID)
			require.Equal(t, "Native error", result.Attempts[1].FailureMessage)
			require.Empty(t, result.Attempts[1].Duration)
			failed := result.Attempts[2]
			require.Equal(t, "e2", failed.ExecutionID)
			require.Equal(t, 2, failed.Attempt)
			require.Equal(t, "Failed", failed.Result)
			require.Equal(t, "3s", failed.Duration)
			require.Equal(t, "2026-01-15T10:00:02Z", failed.CreatedAt)
			require.Equal(t, "Tests failed", failed.FailureMessage)
			cancelled := result.Attempts[3]
			require.Equal(t, "e3", cancelled.ExecutionID)
			require.Equal(t, "Cancelled", cancelled.Result)
			require.Empty(t, cancelled.FailureMessage)
			if command.name == "full" {
				require.Contains(t, stdout, "root-event")
				require.Contains(t, stdout, "waiting-step")
			} else {
				require.NotContains(t, stdout, "payload")
				require.NotContains(t, stdout, "waiting-step")
			}
			if command.name == "trace" {
				require.Contains(t, result.Link, "/workspaces/"+fixtureWorkspace+"?stageRunExact="+fixtureRun)
			}
		})
	}
}

func TestDescribeRunFallsBackToActiveAutomation(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		status   int
		body     string
		fallback bool
	}{
		{"not found", http.StatusNotFound, `{}`, true},
		{"Factories disabled", http.StatusForbidden, `{"code":7,"message":"required experimental feature is not enabled"}`, true},
		{"permission denied", http.StatusForbidden, `{"code":7,"message":"permission denied"}`, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/v1/runs/" + fixtureRun:
					w.WriteHeader(scenario.status)
					fmt.Fprint(w, scenario.body)
				case "/api/v1/canvases/canvas-001/runs/" + fixtureRun:
					assert.True(t, scenario.fallback, "unexpected fallback to the automation")
					fmt.Fprintf(w, `{"run":{"id":%q,"canvasId":"canvas-001","rootEvent":{"id":"root-event"}}}`, fixtureRun)
				default:
					t.Errorf("unexpected request: %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			stdout, err := executeRuns(t, server, savedRunTarget{testing: t, automation: "canvas-001"}, "describe", fixtureRun, "-o", "json")
			if !scenario.fallback {
				require.Error(t, err)
				require.Empty(t, stdout)
				return
			}
			require.NoError(t, err)
			var result struct{ ID, AppID string }
			require.NoError(t, json.Unmarshal([]byte(stdout), &result))
			require.Equal(t, fixtureRun, result.ID)
			require.Equal(t, "canvas-001", result.AppID)
		})
	}
}

func TestDescribeQueuedRunWithExplicitAutomation(t *testing.T) {
	persistedRun := "33333333-3333-3333-3333-333333333333"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/canvases/canvas-001/runs/" + fixtureRun, "/api/v1/canvases/other/runs/" + fixtureRun,
			"/api/v1/canvases/canvas-001/runs/" + persistedRun:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"code":5,"message":"run not found"}`)
		case "/api/v1/runs/" + fixtureRun:
			fmt.Fprintf(w, `{"queuedAutomationId":"canvas-001","trace":{"queueItemId":%q,"workspaceId":%q}}`, fixtureRun, fixtureWorkspace)
		case "/api/v1/runs/" + persistedRun:
			fmt.Fprintf(w, `{"run":{"run":{"id":%q,"canvasId":"canvas-001"}}}`, persistedRun)
		default:
			t.Errorf("unexpected request: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	target := savedRunTarget{testing: t}
	stdout, err := executeRuns(t, server, target, "describe", fixtureRun, "--automation", "canvas-001", "-o", "json")
	require.NoError(t, err)
	var result workspaceRunDetail
	require.NoError(t, json.Unmarshal([]byte(stdout), &result))
	require.Equal(t, fixtureRun, result.QueueItemID)
	require.Equal(t, "queued", result.Status)
	stdout, err = executeRuns(t, server, target, "describe", fixtureRun, "--automation", "other")
	require.ErrorContains(t, err, "does not belong to automation")
	require.Empty(t, stdout)
	stdout, err = executeRuns(t, server, target, "describe", persistedRun, "--automation", "canvas-001")
	require.ErrorContains(t, err, "run not found")
	require.Empty(t, stdout)
}

func TestWorkspaceRunSelectionAndCursorErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/canvases/canvas-001/runs":
			fmt.Fprint(w, canvasRunsResponse)
		case "/api/v1/factories/" + fixtureWorkspace + "/stage-runs":
			assert.Equal(t, "loop", r.URL.Query().Get("cursor"))
			fmt.Fprint(w, `{"nextCursor":"loop"}`)
		default:
			t.Errorf("unexpected request: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	target := savedRunTarget{testing: t, workspace: fixtureWorkspace, automation: "canvas-001"}
	_, err := executeRuns(t, server, target, "describe", fixtureRun, "--workspace=", "--attempts")
	require.ErrorContains(t, err, "workspace is required")
	_, err = executeRuns(t, server, savedRunTarget{testing: t}, "trace", fixtureRun)
	require.ErrorContains(t, err, "workspace is required")
	_, err = executeRuns(t, server, target, "list", "--cursor", "loop", "--all")
	require.ErrorContains(t, err, "repeated workspace run cursor")
	for _, args := range [][]string{{"list", "-o", "json"}, {"list", "--automation", "canvas-001", "-o", "json"}} {
		stdout, err := executeRuns(t, server, target, args...)
		require.NoError(t, err)
		require.True(t, json.Valid([]byte(stdout)))
		require.Contains(t, stdout, "run-001")
	}
}
