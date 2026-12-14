package public

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	runner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/components/runner/claude"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/datadog"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/issues"
	"github.com/superplanehq/superplane/pkg/integrations/linear"
	"github.com/superplanehq/superplane/pkg/integrations/slack"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/agent"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func TestJavaScriptSDKInDispatchedTask(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	t.Setenv("RUNNER_SHELL_USE_PIPE", "1")
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	httpServer := httptest.NewServer(server.Router)
	defer httpServer.Close()
	execution, factory, currentTask := mustTaskLinkedAgentRun(t, r)
	db := database.DB(t.Context())
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateStarted).Error)
	installation := models.NewIntegration(uuid.New(), r.Organization.ID, "github", "sdk-github", nil)
	installation.State = models.IntegrationStateReady
	require.NoError(t, db.Create(installation).Error)
	const botToken = "sdk-slack-bot-token"
	connection := createSlackTestConnection(t, r, botToken, "sdk-slack-signing-secret")
	const datadogKey = "sdk-datadog-app-key"
	datadogConnection := createDatadogTestConnection(t, r, "sdk-datadog-api-key", datadogKey)
	require.NoError(t, db.Model(datadogConnection).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{
		{Name: "datadog.getMonitor", State: core.IntegrationCapabilityStateEnabled},
	})).Error)
	r.Registry.Integrations["datadog"] = providerTestIntegration{Integration: &datadog.Datadog{}, http: slackTestHTTP(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.Path != "/api/v1/monitor/42" || req.Header.Get("DD-APPLICATION-KEY") != datadogKey {
			t.Error("unexpected Datadog request")
			return &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"id":42,"overall_state":"OK"}`))}, nil
	})}
	const sentryToken = "sdk-sentry-provider-token"
	sentryProvider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer "+sentryToken || req.Method != http.MethodGet ||
			req.URL.Path != "/api/0/organizations/engineering/issues/" || req.URL.Query().Get("query") != "is:unresolved" || req.URL.Query().Get("per_page") != "2" {
			t.Error("Unexpected Sentry issue search request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `[{"id":"42","title":"Unexpected failure","status":"unresolved","project":{"id":"9","slug":"api","name":"API"}}]`)
	}))
	t.Cleanup(sentryProvider.Close)
	sentryConnection := createSentryTestConnection(t, r, sentryProvider.URL, sentryToken)
	const linearToken = "sdk-linear-provider-token"
	linearConnection := createLinearTestConnection(t, r, linearToken)
	publishTestIntegrationBinding(t, execution, factory.ID, installation, connection, datadogConnection, linearConnection, sentryConnection)
	r.Registry.Integrations["slack"] = providerTestIntegration{Integration: &slack.Slack{}, http: slackTestHTTP(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/api/chat.postMessage" || req.Header.Get("Authorization") != "Bearer "+botToken {
			t.Error("unexpected Slack request")
			return &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		var body struct{ Channel, Text string }
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.Channel != "C42" || body.Text != "Ready" {
			t.Error("unexpected Slack notification inputs")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true,"channel":"C42","ts":"1700.000001","message":{"text":"Ready"}}`))}, nil
	})}
	r.Registry.Integrations["linear"] = providerTestIntegration{Integration: &linear.Linear{}, http: slackTestHTTP(func(req *http.Request) (*http.Response, error) {
		var body struct {
			Query     string
			Variables map[string]any
		}
		if req.URL.String() != linear.APIURL || req.Header.Get("Authorization") != "Bearer "+linearToken || json.NewDecoder(req.Body).Decode(&body) != nil {
			t.Error("unexpected Linear request")
			return nil, io.ErrUnexpectedEOF
		}
		result := `{"data":{"issue":{"id":"i1","identifier":"ENG-42","title":"Ready","team":{"id":"t1"}}}}`
		switch {
		case strings.Contains(body.Query, "mutation UpdateIssue") && body.Variables["id"] == "i1":
			input, ok := body.Variables["input"].(map[string]any)
			if !ok || len(input) != 2 || input["priority"] != float64(0) || input["description"] != "" {
				t.Error("unexpected Linear patch")
			}
			result = `{"data":{"issueUpdate":{"success":true,"issue":{"id":"i1","identifier":"ENG-42","title":"Ready","priority":0}}}}`
		case strings.Contains(body.Query, "query Issue") && body.Variables["id"] == "ENG-42":
		default:
			t.Error("unexpected Linear operation")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(result))}, nil
	})}
	original, err := r.Registry.GetIntegration("github")
	require.NoError(t, err)
	providerAction := &recordingIntegrationAction{Action: &issues.GetIssue{}}
	r.Registry.Integrations["github"] = callableTestIntegration{Integration: original, action: providerAction}
	environment := runner.AttachRunnerEnv(execution, nil, 60)
	// The executor consumes the runner's credential file; issuance has its own HTTP test.
	tokenFile := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(tokenFile, []byte(runnerTokenFrom(environment)), 0600))
	environment = append(environment, runner.TaskEnvironmentVariable{Name: "SUPERPLANE_RUNNER_TOKEN_FILE", Value: tokenFile})
	for i := range environment {
		if environment[i].Name == "SUPERPLANE_BASE_URL" {
			environment[i].Value = httpServer.URL
		}
	}
	environment = append(environment,
		runner.TaskEnvironmentVariable{Name: "PR_NUMBER", Value: "42"},
		runner.TaskEnvironmentVariable{Name: "REPORT_TOKEN", Value: "selected-secret"},
		runner.TaskEnvironmentVariable{Name: "EXPECTED_CURRENT_TASK_ID", Value: currentTask.ID.String()},
	)
	const script = `import superplane, { SuperPlane, SuperPlaneError } from "@superplane/sdk";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { spawnSync } from "node:child_process";
import { createRequire } from "node:module";
assert.equal(await readFile("order.txt", "utf8"), "before");
assert.equal((await superplane.github.getIssue({repository:"acme/api",issueNumber:"42"})).number,42);
const cli = spawnSync("node", [process.env.SUPERPLANE_TASK_DIR+"/task_cli.js", "integrations", "call", "github.getIssue", "--file", "-"], {input: JSON.stringify({repository:"acme/api",issueNumber:"42"}), encoding:"utf8"});
assert.equal(cli.status,0,cli.stderr);
assert.equal(JSON.parse(cli.stdout).number,42);
const require = createRequire(process.env.SUPERPLANE_TASK_DIR+"/runner-check.cjs");
const handle = require("./superplane_mcp/server").createHandler();
const replies = [];
const transport = {sendResult: (id,result) => replies.push({id,result}), sendError: (_id,_code,message) => {throw new Error(message)}};
await handle({id:1,method:"tools/list"},transport);
assert.ok(replies[0].result.tools.some(tool => tool.name === "github_get_issue"));
assert.ok(!replies[0].result.tools.some(tool => tool.name === "jira_get_issue"));
await handle({id:2,method:"tools/call",params:{name:"github_get_issue",arguments:{repository:"acme/api",issueNumber:"42"}}},transport);
assert.equal(replies[1].result.structuredContent.result.number,42);
assert.ok(replies[0].result.tools.some(tool => tool.name === "slack_send_text_message"));
const slackInput = { channel: "C42", text: "Ready" };
const sent = await superplane.slack.sendTextMessage(slackInput);
const slackCli = spawnSync(process.env.SUPERPLANE_TASK_DIR+"/bin/superplane", ["integrations", "call", "slack.sendTextMessage", "--json", JSON.stringify(slackInput)], {encoding:"utf8"});
assert.equal(slackCli.status,0,slackCli.stderr || String(slackCli.error));
assert.deepEqual(JSON.parse(slackCli.stdout),sent);
await handle({id:3,method:"tools/call",params:{name:"slack_send_text_message",arguments:slackInput}},transport);
assert.deepEqual(replies[2].result.structuredContent.result,sent);
const handoff = await superplane.slack.waitForButtonClick({ channel: "C42", message: "Ready" });
assert.equal(handoff.state,"pending");
await handle({id:4,method:"tools/call",params:{name:"slack_get_interaction",arguments:{operationId:handoff.operationId}}},transport);
assert.deepEqual(replies[3].result.structuredContent.result,handoff);
assert.ok(replies[0].result.tools.some(tool => tool.name === "datadog_get_monitor"));
assert.ok(!replies[0].result.tools.some(tool => tool.name === "datadog_delete_monitor"));
const monitorInput = { id: "42" };
const monitor = await superplane.datadog.getMonitor(monitorInput);
assert.deepEqual(monitor,{id:"42",overall_state:"OK"});
const monitorCLI = spawnSync(process.env.SUPERPLANE_TASK_DIR+"/bin/superplane", ["integrations", "call", "datadog.getMonitor", "--json", JSON.stringify(monitorInput)], {encoding:"utf8"});
assert.equal(monitorCLI.status,0,monitorCLI.stderr || String(monitorCLI.error));
assert.deepEqual(JSON.parse(monitorCLI.stdout),monitor);
await handle({id:5,method:"tools/call",params:{name:"datadog_get_monitor",arguments:monitorInput}},transport);
assert.deepEqual(replies[4].result.structuredContent.result,monitor);
await assert.rejects(superplane.datadog.deleteMonitor(monitorInput), error => error instanceof SuperPlaneError && error.code === "forbidden");
assert.ok(!Object.values(process.env).includes("sdk-datadog-app-key"));
assert.ok(!JSON.stringify(replies).includes("sdk-slack-bot-token"));
const sentryInput = {query:"is:unresolved",limit:2};
const sentryBin = process.env.SUPERPLANE_TASK_DIR+"/bin/superplane";
const describe = spawnSync(sentryBin,["integrations","describe","sentry.listIssues"],{encoding:"utf8"});
assert.equal(describe.status,0,describe.stderr || String(describe.error));
assert.equal(JSON.parse(describe.stdout).toolName,"sentry_list_issues");
assert.ok(replies[0].result.tools.some(tool => tool.name === "sentry_list_issues"));
const sentryIssues = await superplane.sentry.listIssues(sentryInput);
assert.equal(sentryIssues.items[0].project.slug,"api");
const sentryCli = spawnSync(sentryBin,["integrations","call","sentry.listIssues","--json",JSON.stringify(sentryInput)],{encoding:"utf8"});
assert.equal(sentryCli.status,0,sentryCli.stderr || String(sentryCli.error));
assert.deepEqual(JSON.parse(sentryCli.stdout),sentryIssues);
await handle({id:replies.length+1,method:"tools/call",params:{name:"sentry_list_issues",arguments:sentryInput}},transport);
assert.deepEqual(replies.at(-1).result.structuredContent,{result:sentryIssues});
assert.ok(!JSON.stringify(replies).includes("sdk-sentry-provider-token"));
const linearTools = replies[0].result.tools.filter(tool => tool.name.startsWith("linear_"));
assert.equal(linearTools.length, 22);
for (const [method, name, input] of [
  ["getIssue", "linear_get_issue", {issue:"ENG-42"}],
  ["updateIssue", "linear_update_issue", {team:"t1",issue:"ENG-42",priority:"0",description:""}],
]) {
  const expected = await superplane.linear[method](input);
  assert.equal(expected.identifier,"ENG-42");
  const tool = linearTools.find(tool => tool.name === name);
  assert.equal(tool.annotations.readOnlyHint,method === "getIssue");
  const bash = (...args) => spawnSync(process.env.SUPERPLANE_TASK_DIR+"/bin/superplane", ["integrations", ...args], {encoding:"utf8"});
  const description = bash("describe","linear."+method);
  assert.equal(description.status,0,description.stderr);
  assert.deepEqual(JSON.parse(description.stdout).inputSchema,tool.inputSchema);
  const result = bash("call","linear."+method,"--json",JSON.stringify(input));
  assert.equal(result.status,0,result.stderr);
  assert.deepEqual(JSON.parse(result.stdout),expected);
  await handle({id:replies.length+1,method:"tools/call",params:{name,arguments:input}},transport);
  assert.deepEqual(replies.at(-1).result.structuredContent,{result:expected});
}
assert.ok(!JSON.stringify(replies).includes("sdk-linear-provider-token"));
await assert.rejects(superplane.jira.getIssue({project:"ENG",issueKey:"ENG-1"}), error => error instanceof SuperPlaneError && error.code === "forbidden");
assert.equal(process.env.REPORT_TOKEN, "selected-secret");
assert.equal((await superplane.tasks.getCurrent()).id, process.env.EXPECTED_CURRENT_TASK_ID);
assert.equal((await new SuperPlane().tasks.get({ task: process.env.SUPERPLANE_TASK_ID })).id, process.env.EXPECTED_CURRENT_TASK_ID);
const task = await superplane.tasks.create({title: ` + "`Review #${process.env.PR_NUMBER}`" + `, origin: "https://example.com/sdk"});
assert.equal(task.created, true);
assert.equal((await superplane.tasks.create({title: "Existing", origin: "https://example.com/sdk"})).created, false);
assert.equal((await superplane.tasks.get({task: task.key})).key, task.key);
await superplane.checks.add({checks: [{key: "sdk-check", name: "SDK", score: 1, max_score: 1, level: "positive", reason: "Passed."}]});
assert.equal((await superplane.checks.list()).checks[0].key, "sdk-check");
assert.deepEqual(await superplane.checks.remove({keys: ["sdk-check"]}), {removed: ["sdk-check"]});
await assert.rejects(superplane.pullRequests.merge({method: "squash", expected_head_sha: "head"}), error => error instanceof SuperPlaneError && error.code === "forbidden" && !error.retryable);
assert.equal(process.env.SUPERPLANE_RUNNER_TOKEN, undefined);
const tools = await fetch(process.env.SUPERPLANE_BASE_URL + "/api/v1/runner/tools", {headers: {Authorization: "Bearer " + await readFile(process.env.SUPERPLANE_RUNNER_TOKEN_FILE, "utf8")}});
assert.ok((await tools.json()).tools.includes("create_task"));
console.log(task.key);
`
	for _, builder := range []string{"shared", "claude"} {
		t.Run(builder, func(t *testing.T) {
			// Give each run a distinct origin while preserving task deduplication within the script.
			body := bytes.ReplaceAll([]byte(script), []byte("https://example.com/sdk"), []byte("https://example.com/sdk/"+builder))
			before, after := `printf before > order.txt`, `printf after > after.txt`
			steps := []runner.AgentStep{
				{Name: "Before", Type: runner.AgentStepBash, Command: &before},
				{Name: "Create", Type: runner.AgentStepJavaScript, Command: new(string(body)), Secrets: []string{"REPORT_TOKEN"}},
				{Name: "After", Type: runner.AgentStepBash, Command: &after},
			}
			commands, files := runner.BuildAgentTask(runner.AgentTaskInput{Steps: steps, RunScriptName: "run.js"})
			if builder == "claude" {
				task := claude.BuildBrokerTask(claude.RunClaudeCodeSpec{Steps: steps}, "", nil)
				commands, files = task.Commands, task.Files
			}
			files = runner.AppendGlobalMCP(environment, files)
			require.Empty(t, api.ValidateFiles(files))
			work := t.TempDir()
			var live bytes.Buffer
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			exit, output, err := (&agent.HostExecutor{TaskWorkDir: work}).Execute(ctx, &api.TaskPayload{
				ID: "sdk-" + builder, Commands: commands[1:], Files: files, Environment: environment,
			}, &live, filepath.Join(work, "result.json"))
			require.NoError(t, err, output)
			require.Equal(t, installation.ID, providerAction.connection)
			require.Zero(t, exit, output)
			require.FileExists(t, filepath.Join(work, "after.txt"))
			require.Contains(t, live.String(), `"kind":"javascript"`)
			order, err := factory.FindLatestWorkOrderByOriginURL(database.DB(t.Context()), "https://example.com/sdk/"+builder)
			require.NoError(t, err)
			require.NotNil(t, order)
			require.Equal(t, "Review #42", order.Title)
			require.NotNil(t, order.SourceRunID)
			require.Equal(t, execution.RunID, *order.SourceRunID)
		})
	}
}

func TestJavaScriptExceptionStopsDispatchedTask(t *testing.T) {
	t.Setenv("RUNNER_SHELL_USE_PIPE", "1")
	body, after := `throw new Error("Script failed");`, `touch should-not-run`
	commands, files := runner.BuildAgentTask(runner.AgentTaskInput{RunScriptName: "run.js", Steps: []runner.AgentStep{
		{Name: "Fail", Type: runner.AgentStepJavaScript, Command: &body},
		{Name: "After", Type: runner.AgentStepBash, Command: &after},
	}})
	work := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	exit, output, _ := (&agent.HostExecutor{TaskWorkDir: work}).Execute(ctx, &api.TaskPayload{
		ID: "sdk-failure", Commands: commands[1:], Files: files,
	}, nil, filepath.Join(work, "result.json"))
	require.NotZero(t, exit)
	require.Contains(t, output, "Script failed")
	_, err := os.Stat(filepath.Join(work, "should-not-run"))
	require.True(t, os.IsNotExist(err))
}
