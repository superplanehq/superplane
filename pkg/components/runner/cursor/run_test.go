package cursor

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	runnerapi "github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/test/support/contexts"
)

type connectedTaskOwner struct{}

func (connectedTaskOwner) RequireOwner() error { return nil }

// The SDK boundary is offline. Each invocation starts a new Node process, as
// the runner does for prompt steps separated by shell commands.
func TestPromptStepsResumeTheLocalComposerSession(t *testing.T) {
	tasks := &contexts.RunnerTaskContext{}
	ctx := core.ExecutionContext{
		RunnerTasks: tasks,
		Configuration: map[string]any{
			"machineType": runner.MachineTypeE1LargeAMD64,
			"steps": []map[string]any{
				{"name": "Analyze", "type": "prompt", "prompt": "start"},
				{"name": "Prepare checkout", "type": "bash", "command": "mkdir repo"},
				{"name": "Review", "type": "prompt", "prompt": "follow-up", "workingDirectory": "repo"},
				{"name": "Exhaust allowance", "type": "prompt", "prompt": "fail"},
			},
		},
		ExecutionState:    &contexts.ExecutionStateContext{KVs: map[string]string{}},
		Requests:          &contexts.RequestContext{},
		RunnerEnvironment: map[string]string{},
	}
	component := &RunCursor{}
	require.ErrorContains(t, component.Execute(ctx), "assign the task")
	require.Empty(t, tasks.Payload)
	ctx.CursorSubscription = connectedTaskOwner{}
	require.NoError(t, component.Execute(ctx))
	var payload runnerapi.TaskPayload
	require.NoError(t, json.Unmarshal(tasks.Payload, &payload))
	dir := t.TempDir()
	write := func(name, value string) {
		t.Helper()
		destination := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(destination), 0700))
		require.NoError(t, os.WriteFile(destination, []byte(value), 0600))
	}
	for _, file := range payload.Files {
		write(file.Path, file.Content)
	}
	write("sdk.cjs", `const Module = require("node:module");
const assert = require("node:assert/strict");
const original = Module._load;
Module._load = function(id, ...rest) {
  if (id !== "/opt/cursor-sdk/node_modules/@cursor/sdk") return original.call(this, id, ...rest);
  const agent = (options, prior) => {
    assert.equal(options.model.id, "composer-2.5");
    assert.equal(options.apiKey, "owner-test-key");
    assert.equal(options.local.cwd, process.cwd());
    assert.ok(!options.tools.includes("task"));
    assert.deepEqual(options.local.settingSources, []);
    assert.equal(process.env.CURSOR_API_KEY, undefined);
    assert.equal(process.env.CURSOR_API_BASE_URL, undefined);
    return {
      model: options.model,
      agentId: "conversation-id",
      async send(prompt, opts) {
        const text = prompt.split("\n")[0];
        if (text === "follow-up") assert.equal(require("node:path").basename(process.cwd()), "repo");
        assert.equal(opts.model.id, "composer-2.5");
        assert.equal(prior, text !== "start" ? "conversation-id" : undefined);
        return {
          async *stream() { yield { type:"assistant", message:{content:[{type:"text",text:"owner-test-key"}]} }; },
          async wait() { return {status:text === "fail" ? "error" : "finished",result:text,error:{message:"allowance exhausted"}}; }
        };
      },
      async [Symbol.asyncDispose]() {}
    };
  };
  return {
    createAgentPlatform: ({workspaceRef}) => {
      assert.equal(workspaceRef,process.env.SUPERPLANE_TASK_DIR);
      return {createAgent:(opts)=>agent(opts),resumeAgent:(id,opts)=>agent(opts,id)};
    }, JsonlLocalAgentStore:class {}
  };
};`)
	run := func(command string) (string, error) {
		cmd := exec.Command("bash", "-c", command)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "SUPERPLANE_TASK_DIR="+dir, "SUPERPLANE_RESULT_FILE="+filepath.Join(dir, "result"),
			"NODE_OPTIONS=--require="+filepath.Join(dir, "sdk.cjs"), "CURSOR_API_KEY=wrong-key", "CURSOR_API_BASE_URL=http://wrong.invalid")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	// Eligibility can change after dispatch. Empty credential deliveries stop
	// at setup, before the shell and SDK can run.
	out, err := run(payload.Commands[0].Command)
	require.Error(t, err)
	require.Contains(t, out, "Assign this task")
	write(OwnerKeyFile, "owner-test-key")
	for _, command := range payload.Commands[:len(payload.Commands)-1] {
		out, err = run(command.Command)
		require.NoError(t, err, out)
		require.NotContains(t, out, "owner-test-key")
	}
	result, err := os.ReadFile(filepath.Join(dir, "result"))
	require.NoError(t, err)
	require.Contains(t, string(result), "follow-up")

	// An exhausted allowance fails the step. There is no retry on a new model.
	out, err = run(payload.Commands[len(payload.Commands)-1].Command)
	require.Error(t, err)
	require.Contains(t, out, "allowance exhausted")
}
