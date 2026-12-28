package cursor

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	runnerapi "github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/test/support/contexts"
	"gopkg.in/yaml.v3"
)

func TestCursorAdapter(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required for the Cursor adapter")
	}
	output, err := exec.CommandContext(t.Context(), node, "--test", "run_test.js", "checkout_fs_test.js").CombinedOutput()
	require.NoError(t, err, "%s", output)
}

func TestCursorReviewerKeepsTheSubscriptionVariant(t *testing.T) {
	tasks := &contexts.RunnerTaskContext{}
	err := (&RunCursor{}).Execute(core.ExecutionContext{
		Configuration: map[string]any{
			"machineType":    "e1-large-amd64",
			"enableReviewer": true,
			"model":          "native",
			"cursorVariant":  "fast",
			"steps":          []map[string]any{{"name": "Review", "type": "bash", "command": "roborev review --local"}},
		},
		RunnerTasks:    tasks,
		ExecutionState: &contexts.ExecutionStateContext{KVs: map[string]string{}},
		Requests:       &contexts.RequestContext{},
	})
	require.NoError(t, err)
	var payload runnerapi.TaskPayload
	require.NoError(t, json.Unmarshal(tasks.Payload, &payload))
	require.True(t, payload.CursorSubscription)
	dir := t.TempDir()
	writeTaskFiles(t, dir, payload.Files)
	route, err := os.ReadFile(filepath.Join(dir, "reviewer.json"))
	require.NoError(t, err)
	require.JSONEq(t, `{"harness":"cursor","source":"subscription","model":"native","cursor_variant":"fast"}`, string(route))
}

func templateSteps(t *testing.T, name, nodeID string) []runner.AgentStep {
	t.Helper()
	template, err := os.ReadFile("../../../grpc/actions/factories/templates/github/" + name + ".canvas.yaml")
	require.NoError(t, err)
	var canvas struct {
		Spec struct {
			Nodes []struct {
				ID            string
				Configuration map[string]any
			}
		}
	}
	require.NoError(t, yaml.Unmarshal(template, &canvas))
	var steps []runner.AgentStep
	for _, n := range canvas.Spec.Nodes {
		if n.ID == nodeID {
			decoder, err := runner.NewSpecDecoder(&steps)
			require.NoError(t, err)
			require.NoError(t, decoder.Decode(n.Configuration["steps"]))
		}
	}
	require.NotEmpty(t, steps)
	return steps
}

func writeTaskFiles(t *testing.T, task string, files []runner.TaskFile) {
	t.Helper()
	for _, file := range files {
		name := filepath.Join(task, file.Path)
		require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o700))
		mode := os.FileMode(0o600)
		if file.Mode == "0755" {
			mode = 0o700
		}
		require.NoError(t, os.WriteFile(name, []byte(file.Content), mode))
	}
}

// Run both Implement steps against a local Git origin. The SDK fixture calls
// the shipped MCP handler. The template checks its work with the task CLI.
func TestCursorImplementOpensPullRequest(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node.js is required for the Cursor adapter")
	}
	const nodeID = "implementation-agent-no-issue"
	steps := templateSteps(t, "line-implementation-multi-repo", nodeID)
	authorization, err := json.Marshal(runner.RunnerScope{
		OrganizationID: uuid.New(), FactoryID: uuid.New(), WorkOrderID: uuid.New(),
		CanvasID: uuid.New(), CanvasRunID: uuid.New(), NodeExecutionID: uuid.New(),
		NodeID: nodeID, Flow: runner.RunnerFlowTask,
		Scopes: []runner.RunnerToolScope{runner.ScopePullRequestsRead, runner.ScopePullRequestsWrite},
	})
	require.NoError(t, err)
	resolved := runner.ResolvedEnvironment{Variables: []runner.TaskEnvironmentVariable{
		{Name: runner.EnvSuperplaneRunnerAuthorization, Value: string(authorization)},
		{Name: runner.EnvSuperplaneBaseURL, Value: "http://127.0.0.1:1"},
		{Name: "BASE", Value: "main"}, {Name: "DRAFT_PULL_REQUESTS", Value: "true"},
	}}
	spec := runSpec{MachineType: "e1-large-amd64", Model: "native", Steps: steps}
	decoder, err := runner.NewSpecDecoder(&spec)
	require.NoError(t, err)
	require.NoError(t, decoder.Decode(map[string]any{"cursorVariant": " \t "}))
	tasks := &contexts.RunnerTaskContext{}
	_, err = runner.CreateTask(tasks, spec.buildTask(core.ExecutionContext{}, resolved, runner.MintedAgentDispatch{Steps: steps}))
	require.NoError(t, err)
	var payload runnerapi.TaskPayload
	require.NoError(t, json.Unmarshal(tasks.Payload, &payload))
	require.True(t, payload.CursorSubscription)
	var saved runner.RunnerScope
	require.NoError(t, json.Unmarshal(payload.Authorization, &saved))
	allowed, err := json.Marshal(runner.AllowedRunnerTools(saved.Flow, saved.Scopes))
	require.NoError(t, err)

	task := t.TempDir()
	writeTaskFiles(t, task, payload.Files)
	fixture, err := filepath.Abs("testdata/implement.cjs")
	require.NoError(t, err)
	script := `
check-cursor-sdk() { echo fixture; }
echo test-token > token
git init -q -b main repo
git -C repo commit --allow-empty -qm seed
git init -q --bare acme/widget.git
git -C repo remote add origin "$PWD/acme/widget.git"
git -C repo push -q origin main
`
	for _, command := range payload.Commands {
		script += "(\n" + command.Command + "\n)\n"
	}
	cmd := exec.CommandContext(t.Context(), "bash", "-ec", script+"git --git-dir=acme/widget.git show feature:proof.txt")
	cmd.Dir = task
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + task, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.org",
		"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.org",
		"SUPERPLANE_TASK_DIR=" + task, "SUPERPLANE_RESULT_FILE=" + filepath.Join(task, "result"),
		"SUPERPLANE_RUNNER_TOKEN_FILE=" + filepath.Join(task, "token"),
		`SUPERPLANE_CURSOR_SUBSCRIPTION_PROXY={"url":"http://127.0.0.1:1","credential":"fixture"}`,
		"NODE_OPTIONS=--require=" + fixture, "TEST_TOOLS=" + string(allowed),
	}
	for _, variable := range payload.Environment {
		cmd.Env = append(cmd.Env, variable.Name+"="+variable.Value)
	}
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
	require.Contains(t, string(output), "proof-of-edit")
	published, err := os.ReadFile(filepath.Join(task, "published.json"))
	require.NoError(t, err)
	require.JSONEq(t, `{"repository":"acme/widget","head":"feature","base":"main","title":"Change","body":"","draft":true}`, string(published))
}

// Execute the real built-in reader. A proposal written by the SDK's shell
// must reach the next step with its measured usage intact.
func TestScheduledCursorProposalAndUsage(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required for the Cursor adapter")
	}
	steps := templateSteps(t, "scheduled-intake", "scheduled-agent")
	commands, files := runner.BuildAgentTask(runner.AgentTaskInput{
		RunScriptName: "run.js", RunScript: runScript, Steps: steps, PromptCommand: func(_, _ string) string { return "" },
	})
	files = append(files, runner.TaskFile{Path: "checkout_fs.js", Content: checkoutFS})
	prepareCursorFiles(files)
	task := t.TempDir()
	result := filepath.Join(task, "result")
	writeTaskFiles(t, task, files)
	require.NoError(t, os.WriteFile(filepath.Join(task, "task_cwd"), []byte(task), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(task, "repo"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(task, "prompt_count"), []byte("0"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(task, "proposal-prompt"), []byte("/tmp/proposal.json"), 0o600))
	write := exec.CommandContext(t.Context(), node, "-e", `
		const model = {id:"native", params:[], maxMode:false};
		const sdk = {
			Cursor: {configure(){}, models:{list:async () => [model]}},
			JsonlLocalAgentStore: class {},
			createAgentPlatform: async () => ({
				createAgent: ({tools, local}) => ({
					agentId: "fixture", model,
					send: async (filename) => {
						if (!tools.includes("shell") || local.fs) throw new Error("Shell unavailable");
						if (require("node:path").dirname(filename) !== process.cwd()) throw new Error("Proposal outside task");
						require("node:fs").writeFileSync(filename, JSON.stringify({title:"Fix retry",description:"Use a deadline."}));
						return {async *stream(){}, wait:async () => ({status:"finished", model, usage:{inputTokens:9}})};
					},
				}),
			}),
		};
		require("./run").runPrompt(() => sdk, "proposal-prompt", model.id, {url:"http://localhost", credential:"fixture"})
			.then(code => {process.exitCode = code;});`)
	write.Dir = task
	write.Env = append(os.Environ(), "SUPERPLANE_TASK_DIR="+task, "SUPERPLANE_RESULT_FILE="+result, "SUPERPLANE_CURSOR_TASK_TOOLS=yes")
	output, err := write.CombinedOutput()
	require.NoError(t, err, "%s", output)
	read := exec.CommandContext(t.Context(), "bash", "-c", commands[len(commands)-1].Command)
	read.Dir = task
	read.Env = append(os.Environ(), "SUPERPLANE_TASK_DIR="+task, "SUPERPLANE_RESULT_FILE="+result)
	output, err = read.CombinedOutput()
	require.NoError(t, err, "%s", output)
	data, err := os.ReadFile(result)
	require.NoError(t, err)
	var got struct {
		Title string
		Model string
		Usage map[string]int
	}
	require.NoError(t, json.Unmarshal(data, &got))
	require.Equal(t, "Fix retry", got.Title)
	require.Equal(t, "native", got.Model)
	require.Equal(t, 9, got.Usage["input_tokens"])
}
