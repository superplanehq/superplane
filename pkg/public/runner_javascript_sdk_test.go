package public

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
	"github.com/superplanehq/superplane/pkg/integrations/aws"
	"github.com/superplanehq/superplane/pkg/integrations/gcp"
	gcpcommon "github.com/superplanehq/superplane/pkg/integrations/gcp/common"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/issues"
	"github.com/superplanehq/superplane/pkg/integrations/slack"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/agent"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

type awsTestIntegration struct {
	*aws.AWS
	http core.HTTPContext
}

func (i awsTestIntegration) RunnerActions() []core.CallableIntegrationAction {
	actions := i.AWS.RunnerActions()
	for index, action := range actions {
		actions[index] = testActionHTTP{action, i.http}
	}
	return actions
}

type sdkGCPIntegration struct {
	*gcp.GCP
	http core.HTTPContext
}

func (i sdkGCPIntegration) Actions() []core.Action {
	actions := i.GCP.Actions()
	for index, action := range actions {
		wrapped := slackTestCanvasAction{action, testActionHTTP{action.(core.CallableIntegrationAction), i.http}}
		if configured, ok := action.(core.RunnerActionConfiguration); ok {
			actions[index] = sdkConfiguredAction{wrapped, configured}
		} else {
			actions[index] = wrapped
		}
	}
	return actions
}

func (i sdkGCPIntegration) RunnerActions() []core.CallableIntegrationAction {
	actions := i.GCP.RunnerActions()
	for index, action := range actions {
		actions[index] = testActionHTTP{action, i.http}
	}
	return actions
}

type sdkConfiguredAction struct {
	slackTestCanvasAction
	core.RunnerActionConfiguration
}

func createSDKGCPConnection(t *testing.T, r *support.ResourceRegistry) *models.Integration {
	t.Helper()
	db := database.DB(t.Context())
	connection := models.NewIntegration(uuid.New(), r.Organization.ID, "gcp", "sandbox-cloud", nil)
	connection.State = models.IntegrationStateReady
	connection.Metadata = datatypes.NewJSONType(map[string]any{"projectId": "sandbox", "authMethod": gcpcommon.AuthMethodWIF})
	require.NoError(t, db.Create(connection).Error)
	ctx := contexts.NewIntegrationContext(db, nil, connection, r.Encryptor, r.Registry, nil)
	require.NoError(t, ctx.SetSecret(gcpcommon.SecretNameAccessToken, []byte("sandbox-gcp-token")))
	return connection
}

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
	awsConnection := models.NewIntegration(uuid.New(), r.Organization.ID, "aws", "sdk-aws", nil)
	awsConnection.State = models.IntegrationStateReady
	awsConnection.Capabilities = datatypes.NewJSONSlice([]models.CapabilityState{
		{Name: "aws.ec2.getInstance", State: core.IntegrationCapabilityStateEnabled},
		{Name: "aws.ec2.deleteInstance", State: core.IntegrationCapabilityStateDisabled},
	})
	require.NoError(t, db.Create(awsConnection).Error)
	awsContext := contexts.NewIntegrationContext(db, nil, awsConnection, r.Encryptor, r.Registry, nil)
	for key, value := range map[string]string{"accessKeyId": "sdk-aws-access", "secretAccessKey": "sdk-aws-key", "sessionToken": "sdk-aws-session"} {
		require.NoError(t, awsContext.SetSecret(key, []byte(value)))
	}
	gcpConnection := createSDKGCPConnection(t, r)
	publishTestIntegrationBinding(t, execution, factory.ID, installation, connection, awsConnection, gcpConnection)
	r.Registry.Integrations["aws"] = awsTestIntegration{AWS: &aws.AWS{}, http: slackTestHTTP(func(req *http.Request) (*http.Response, error) {
		if err := req.ParseForm(); err != nil {
			return nil, err
		}
		if req.URL.Host != "ec2.us-east-1.amazonaws.com" || req.Header.Get("X-Amz-Security-Token") != "sdk-aws-session" || req.Form.Get("Action") != "DescribeInstances" || req.Form.Get("InstanceId.1") != "i-123" {
			return nil, fmt.Errorf("unexpected AWS request")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`<DescribeInstancesResponse><reservationSet><item><instancesSet><item><instanceId>i-123</instanceId><instanceState><name>running</name></instanceState></item></instancesSet></item></reservationSet></DescribeInstancesResponse>`))}, nil
	})}
	r.Registry.Integrations["gcp"] = sdkGCPIntegration{GCP: &gcp.GCP{}, http: slackTestHTTP(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.Header.Get("Authorization") != "Bearer sandbox-gcp-token" {
			return nil, fmt.Errorf("unexpected Google Cloud credentials or method")
		}
		var response string
		switch req.URL.String() {
		case "https://compute.googleapis.com/compute/v1/projects/sandbox/zones/us-central1-a/instances/test-vm":
			response = `{"id":"123","name":"test-vm","status":"RUNNING"}`
		case "https://cloudbuild.googleapis.com/v1/projects/sandbox/builds/test-build":
			response = `{"id":"test-build","status":"SUCCESS"}`
		default:
			return nil, fmt.Errorf("unexpected Google Cloud request")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(response))}, nil
	})}
	r.Registry.Integrations["slack"] = slackTestIntegration{Slack: &slack.Slack{}, http: slackTestHTTP(func(req *http.Request) (*http.Response, error) {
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
const input = {region:"us-east-1",instance:"i-123"};
const actionName = "aws.ec2.getInstance";
const result = await superplane.aws.ec2.getInstance(input);
assert.equal(result.instanceId,"i-123");
assert.equal(result.state,"running");
function integrations(...args) {
  const cli = spawnSync(process.env.SUPERPLANE_TASK_DIR+"/bin/superplane", ["integrations", ...args], {input: JSON.stringify(input), encoding:"utf8"});
  assert.equal(cli.status, 0, cli.stderr);
  return JSON.parse(cli.stdout);
}
assert.ok(integrations("list").some(action => action.name === actionName));
assert.ok(!integrations("list").some(action => action.name === "aws.ec2.deleteInstance"));
assert.equal(integrations("describe", actionName).name, actionName);
assert.deepEqual(integrations("call", actionName, "--file", "-"), result);
const require = createRequire(process.env.SUPERPLANE_TASK_DIR+"/runner-check.cjs");
const handle = require("./superplane_mcp/server").createHandler();
const replies = [];
const transport = {sendResult: (id,result) => replies.push({id,result}), sendError: (_id,_code,message) => {throw new Error(message)}};
await handle({id:1,method:"tools/list"},transport);
assert.ok(replies[0].result.tools.some(tool => tool.name === "aws_ec2_get_instance"));
assert.ok(!replies[0].result.tools.some(tool => tool.name === "aws_ec2_delete_instance"));
assert.ok(!replies[0].result.tools.some(tool => tool.name === "jira_get_issue"));
await handle({id:2,method:"tools/call",params:{name:"aws_ec2_get_instance",arguments:input}},transport);
assert.deepEqual(replies[1].result.structuredContent.result, result);
await assert.rejects(superplane.aws.ec2.deleteInstance(input), error => error instanceof SuperPlaneError && error.code === "forbidden");
assert.ok(!JSON.stringify(result).includes("sdk-aws-session"));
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
assert.ok(!JSON.stringify(replies).includes("sdk-slack-bot-token"));
const vm = await superplane.gcp.getVMInstance({instance:"zones/us-central1-a/instances/test-vm"});
assert.equal(vm.status, "RUNNING");
const buildInput = {buildId:"test-build"};
const build = await superplane.gcp.cloudbuild.getBuild(buildInput);
assert.equal(build.status, "SUCCESS");
assert.equal(integrations("describe", "gcp.cloudbuild.getBuild").name, "gcp.cloudbuild.getBuild");
assert.deepEqual(integrations("call", "gcp.cloudbuild.getBuild", "--json", JSON.stringify(buildInput)), build);
assert.ok(replies[0].result.tools.some(tool => tool.name === "gcp_cloudbuild_get_build"));
await handle({id:5,method:"tools/call",params:{name:"gcp_cloudbuild_get_build",arguments:buildInput}},transport);
assert.deepEqual(replies[4].result.structuredContent.result, build);
assert.ok(!JSON.stringify(replies).includes("sandbox-gcp-token"));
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
	require.NoError(t, db.Model(awsConnection).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{{
		Name: "aws.ec2.getInstance", State: core.IntegrationCapabilityStateDisabled,
	}})).Error)
	token := runnerTokenFrom(environment)
	response := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/integrations/aws/actions/ec2.getInstance", `{"region":"us-east-1","instance":"i-123"}`)
	require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	discovery := runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/tools", "")
	require.Equal(t, http.StatusOK, discovery.Code, discovery.Body.String())
	require.NotContains(t, discovery.Body.String(), "aws_ec2_get_instance")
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
