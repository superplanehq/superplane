package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodexPostsTheRedactedFinalText(t *testing.T) {
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `
const { postCodexFinalReply } = require(process.argv[1]);
const reply = require(process.argv[2]);
(async () => {
  const calls = [];
  const request = async (method, path, body) => { calls.push(body); };
  const env = { SUPERPLANE_TASK_CHAT_ID: "chat-1" };
  const skipped = await postCodexFinalReply(reply, {
    env,
    rawResult: "token secret",
    redactedResult: "token [redacted]",
    lastPostedText: "token secret",
    request,
  });
  const posted = await postCodexFinalReply(reply, {
    env,
    rawResult: "token secret and more",
    redactedResult: "token [redacted] and more",
    lastPostedText: "working",
    request,
  });
  process.stdout.write(JSON.stringify({ skipped, posted, calls }));
})().catch((err) => { console.error(err); process.exit(1); });
`, script, filepath.Join(filepath.Dir(script), "..", "task_chat_final_reply.js"))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var got struct {
		Skipped bool `json:"skipped"`
		Posted  bool `json:"posted"`
		Calls   []struct {
			Text string `json:"text"`
		} `json:"calls"`
	}
	require.NoError(t, json.Unmarshal(out, &got))
	assert.False(t, got.Skipped)
	assert.True(t, got.Posted)
	require.Len(t, got.Calls, 1)
	assert.Equal(t, "token [redacted] and more", got.Calls[0].Text)
}

func TestCodexDoesNotRepeatAReplyWhoseToolArgumentsArriveAtCompletion(t *testing.T) {
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `
const { codexReplyFromLines } = require(process.argv[1]);
const tool = { id: "post", type: "mcp_tool_call", tool: "post_message" };
const result = codexReplyFromLines([
  { type: "item.started", item: tool },
  { type: "item.completed", item: { ...tool, status: "completed", arguments: { text: "All done." } } },
], "All done.");
if (result.shouldPost) throw new Error("Codex would post the reply again");
`, script)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

func TestReviewPromptUsesReadOnlyCodex(t *testing.T) {
	args := codexExecArgsFromScript(t, map[string]string{"SUPERPLANE_REVIEW_PROMPT": "1"}, "gpt-5", "/task")
	require.NotContains(t, args, "--dangerously-bypass-approvals-and-sandbox")
	require.Contains(t, args, `sandbox_mode="read-only"`)
}

func TestThinkingArgsMapsReasoningEffort(t *testing.T) {
	assert.Empty(t, thinkingArgsFromScript(t, ""))
	assert.Empty(t, thinkingArgsFromScript(t, "default"))
	assert.Equal(t, []string{"-c", `model_reasoning_effort="low"`}, thinkingArgsFromScript(t, "low"))
	assert.Equal(t, []string{"-c", `model_reasoning_effort="medium"`}, thinkingArgsFromScript(t, "medium"))
	assert.Equal(t, []string{"-c", `model_reasoning_effort="high"`}, thinkingArgsFromScript(t, "HIGH"))
	assert.Equal(t, []string{"-c", `model_reasoning_effort="minimal"`}, thinkingArgsFromScript(t, "minimal"))
	assert.Equal(t, []string{"-c", `model_reasoning_effort="xhigh"`}, thinkingArgsFromScript(t, "xhigh"))
}

func TestCodexRunStampsModelCallOutcomesOnAgentMessage(t *testing.T) {
	taskDir := t.TempDir()
	prompt := filepath.Join(taskDir, "prompt.txt")
	resultPath := filepath.Join(taskDir, "result.json")
	require.NoError(t, os.WriteFile(prompt, []byte("Inspect the change."), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "prompt_count"), []byte("0\n"), 0o600))
	fakeCodex := filepath.Join(taskDir, "codex")
	require.NoError(t, os.WriteFile(fakeCodex, []byte(`#!/usr/bin/env node
process.stdout.write('{"type":"item.completed","item":{"id":"msg_a","type":"agent_message","text":"one"}}\n');
process.stdout.write('{"type":"item.completed","item":{"id":"tool_a","type":"command_execution","command":"true","aggregated_output":"ok","exit_code":0}}\n');
process.stdout.write('{"type":"item.completed","item":{"id":"msg_b","type":"agent_message","text":"two"}}\n');
process.stdout.write('{"type":"turn.completed","usage":{"input_tokens":2,"output_tokens":2}}\n');
`), 0o700))

	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command("node", script, prompt, "gpt-5")
	cmd.Env = append(withoutCodexAPIKeys(os.Environ()),
		"OPENAI_API_KEY=sk-test-openai-key",
		"PATH="+taskDir+":"+os.Getenv("PATH"),
		"SUPERPLANE_TASK_DIR="+taskDir,
		"SUPERPLANE_RESULT_FILE="+resultPath,
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))

	content, err := os.ReadFile(resultPath)
	require.NoError(t, err)
	var result map[string]any
	require.NoError(t, json.Unmarshal(content, &result))
	rows, ok := result["modelCallOutcomes"].([]any)
	require.True(t, ok)
	require.Len(t, rows, 2)
	first := rows[0].(map[string]any)
	second := rows[1].(map[string]any)
	assert.Equal(t, "gpt-5", first["model"])
	assert.Equal(t, "attempt_1", first["outcome"])
	assert.Equal(t, "attempt_1", second["outcome"])
	firstAt, err := time.Parse(time.RFC3339Nano, first["occurredAt"].(string))
	require.NoError(t, err)
	secondAt, err := time.Parse(time.RFC3339Nano, second["occurredAt"].(string))
	require.NoError(t, err)
	assert.False(t, secondAt.Before(firstAt))
	assert.WithinDuration(t, time.Now(), firstAt, 5*time.Second)
}

func TestCodexRunCountsToolOnlyModelCalls(t *testing.T) {
	taskDir := t.TempDir()
	prompt := filepath.Join(taskDir, "prompt.txt")
	resultPath := filepath.Join(taskDir, "result.json")
	require.NoError(t, os.WriteFile(prompt, []byte("Inspect the change."), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "prompt_count"), []byte("0\n"), 0o600))
	fakeCodex := filepath.Join(taskDir, "codex")
	require.NoError(t, os.WriteFile(fakeCodex, []byte(`#!/usr/bin/env node
process.stdout.write('{"type":"item.started","item":{"id":"tool_a","type":"command_execution","command":"true"}}\n');
process.stdout.write('{"type":"item.completed","item":{"id":"tool_a","type":"command_execution","command":"true","aggregated_output":"a","exit_code":0}}\n');
process.stdout.write('{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}\n');
process.stdout.write('{"type":"item.started","item":{"id":"tool_b","type":"command_execution","command":"true"}}\n');
process.stdout.write('{"type":"item.completed","item":{"id":"tool_b","type":"command_execution","command":"true","aggregated_output":"b","exit_code":0}}\n');
process.stdout.write('{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}\n');
process.stdout.write('{"type":"item.completed","item":{"id":"msg_final","type":"agent_message","text":"done"}}\n');
process.stdout.write('{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}\n');
`), 0o700))

	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command("node", script, prompt, "gpt-5")
	cmd.Env = append(withoutCodexAPIKeys(os.Environ()),
		"OPENAI_API_KEY=sk-test-openai-key",
		"PATH="+taskDir+":"+os.Getenv("PATH"),
		"SUPERPLANE_TASK_DIR="+taskDir,
		"SUPERPLANE_RESULT_FILE="+resultPath,
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))

	content, err := os.ReadFile(resultPath)
	require.NoError(t, err)
	var result map[string]any
	require.NoError(t, json.Unmarshal(content, &result))
	rows, ok := result["modelCallOutcomes"].([]any)
	require.True(t, ok)
	require.Len(t, rows, 3)
	assert.Equal(t, "attempt_1", rows[0].(map[string]any)["outcome"])
	assert.Equal(t, "attempt_1", rows[1].(map[string]any)["outcome"])
	assert.Equal(t, "attempt_1", rows[2].(map[string]any)["outcome"])
}

func TestCodexRunRecordsProviderErrorFromTheJSONStream(t *testing.T) {
	taskDir := t.TempDir()
	prompt := filepath.Join(taskDir, "prompt.txt")
	resultPath := filepath.Join(taskDir, "result.json")
	require.NoError(t, os.WriteFile(prompt, []byte("Inspect the change."), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "prompt_count"), []byte("0\n"), 0o600))
	fakeCodex := filepath.Join(taskDir, "codex")
	require.NoError(t, os.WriteFile(fakeCodex, []byte(`#!/usr/bin/env node
process.stdout.write('{"type":"error","message":"Rate limit exceeded. Please retry shortly."}\n');
process.exit(1);
`), 0o700))

	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command("node", script, prompt, "gpt-5")
	cmd.Env = append(withoutCodexAPIKeys(os.Environ()),
		"OPENAI_API_KEY=sk-test-openai-key",
		"PATH="+taskDir+":"+os.Getenv("PATH"),
		"SUPERPLANE_TASK_DIR="+taskDir,
		"SUPERPLANE_RESULT_FILE="+resultPath,
	)
	out, err := cmd.CombinedOutput()
	require.Error(t, err, string(out))

	content, err := os.ReadFile(resultPath)
	require.NoError(t, err)
	var result map[string]any
	require.NoError(t, json.Unmarshal(content, &result))
	rows, ok := result["modelCallOutcomes"].([]any)
	require.True(t, ok)
	require.Len(t, rows, 1)
	assert.Equal(t, "gpt-5", rows[0].(map[string]any)["model"])
	assert.Equal(t, "error", rows[0].(map[string]any)["outcome"])
}

func TestCodexModelCallOutcomesMapsSuccessAndProviderFailures(t *testing.T) {
	stamp := time.Now().UTC().Truncate(time.Millisecond).Format(time.RFC3339Nano)
	assert.Equal(t, []any{
		map[string]any{"model": "gpt-5", "outcome": "attempt_1", "occurredAt": stamp},
	}, codexModelCallOutcomesFromScript(t, map[string]any{
		"failed": false, "model": "gpt-5", "occurredAt": stamp,
	}))
	assert.Equal(t, []any{
		map[string]any{"model": "gpt-5", "outcome": "error", "occurredAt": stamp},
	}, codexModelCallOutcomesFromScript(t, map[string]any{
		"failed": true, "errorText": "HTTP 429 Too Many Requests", "model": "gpt-5", "occurredAt": stamp,
	}))
	assert.Empty(t, codexModelCallOutcomesFromScript(t, map[string]any{
		"failed": true, "errorText": "Invalid API key", "model": "gpt-5", "occurredAt": stamp,
	}))
}

func codexModelCallOutcomesFromScript(t *testing.T, input map[string]any) []any {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(input)
	require.NoError(t, err)
	cmd := exec.Command(
		"node",
		"-e",
		`const { codexModelCallOutcomes } = require(process.argv[1]); process.stdout.write(JSON.stringify(codexModelCallOutcomes(JSON.parse(process.argv[2]))));`,
		script,
		string(payload),
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var outcomes []any
	require.NoError(t, json.Unmarshal(out, &outcomes))
	if outcomes == nil {
		return []any{}
	}
	return outcomes
}

func TestCodexRunReadsModelFromRolloutAndMapsUsage(t *testing.T) {
	taskDir := t.TempDir()
	prompt := filepath.Join(taskDir, "prompt.txt")
	resultPath := filepath.Join(taskDir, "result.json")
	codexHome := filepath.Join(taskDir, "codex-home")
	require.NoError(t, os.WriteFile(prompt, []byte("Inspect the change."), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "prompt_count"), []byte("0\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "codex_subscription.js"), []byte(`module.exports = {
  subscriptionEnabled: () => true,
  subscriptionChildEnv: (env) => env,
  reportUsage: async () => { throw new Error("Usage upload unavailable"); },
};`), 0o600))
	fakeCodex := filepath.Join(taskDir, "codex")
	require.NoError(t, os.WriteFile(fakeCodex, []byte(`#!/usr/bin/env node
const fs = require("fs");
const path = require("path");
const id = "thread-123";
const dir = path.join(process.env.CODEX_HOME, "sessions", "2026", "10", "19");
fs.mkdirSync(dir, { recursive: true });
fs.writeFileSync(path.join(dir, "rollout-test-" + id + ".jsonl"), [
  JSON.stringify({ type: "turn_context", payload: { model: "gpt-5.4", effort: "xhigh" } }),
  "{invalid"
].join("\n"));
process.stdout.write(JSON.stringify({ type: "thread.started", thread_id: id }) + "\n");
process.stdout.write(JSON.stringify({ type: "turn.completed", usage: { input_tokens: 10, output_tokens: 4, cache_read_input_tokens: 3, cache_write_input_tokens: 2, reasoning_output_tokens: 1 } }) + "\n");
`), 0o700))

	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command("node", script, prompt)
	cmd.Env = append(withoutCodexAPIKeys(os.Environ()),
		"OPENAI_API_KEY=sk-test-openai-key",
		"PATH="+taskDir+":"+os.Getenv("PATH"),
		"SUPERPLANE_TASK_DIR="+taskDir,
		"SUPERPLANE_RESULT_FILE="+resultPath,
		"CODEX_HOME="+codexHome,
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Contains(t, string(out), "Usage upload unavailable")

	var result map[string]any
	content, err := os.ReadFile(resultPath)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(content, &result))
	assert.Equal(t, "gpt-5.4", result["model"])
	assert.Equal(t, "xhigh", result["thinkingLevel"])
	usage := result["usage"].(map[string]any)
	assert.Equal(t, float64(2), usage["cache_creation_input_tokens"])
	assert.Equal(t, float64(1), usage["reasoning_tokens"])
}

func thinkingArgsFromScript(t *testing.T, thinking string) []string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command(
		"node",
		"-e",
		`const { thinkingArgs } = require(process.argv[1]); process.stdout.write(JSON.stringify(thinkingArgs(process.argv[2])));`,
		script,
		thinking,
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var args []string
	require.NoError(t, json.Unmarshal(out, &args))
	return args
}

func TestCodexExecArgsUsesDangerousBypassOutsidePlanning(t *testing.T) {
	args := codexExecArgsFromScript(t, map[string]string{}, "gpt-5", "/task/planning_session_mcp.js")

	assert.Contains(t, args, "--dangerously-bypass-approvals-and-sandbox")
	assert.Contains(t, args, "-m")
	assert.Contains(t, args, "gpt-5")
	assert.NotContains(t, args, "--sandbox")
	assert.NotContains(t, args, "read-only")
	joined := strings.Join(args, " ")
	assert.NotContains(t, joined, "mcp_servers")
	assert.NotContains(t, joined, "openai_base_url")
}

func TestCodexExecArgsAddsOpenAIBaseURLOverride(t *testing.T) {
	args := codexExecArgsFromScript(t, map[string]string{
		"OPENAI_BASE_URL": "https://proxy.example/v1",
	}, "gpt-5", "/task/planning_session_mcp.js")

	assert.Contains(t, strings.Join(args, " "), `openai_base_url="https://proxy.example/v1"`)
}

func TestCodexExecEnvCopiesOpenAIAPIKey(t *testing.T) {
	env := codexExecEnvFromScript(t, map[string]string{
		"OPENAI_API_KEY": "sk-from-openai",
		"OTHER":          "keep-me",
	})
	assert.Equal(t, "sk-from-openai", env["CODEX_API_KEY"])
	assert.Equal(t, "sk-from-openai", env["OPENAI_API_KEY"])
	assert.Equal(t, "keep-me", env["OTHER"])
}

func TestCodexExecEnvKeepsExplicitCodexAPIKey(t *testing.T) {
	env := codexExecEnvFromScript(t, map[string]string{
		"CODEX_API_KEY":  "sk-codex",
		"OPENAI_API_KEY": "sk-openai",
	})
	assert.Equal(t, "sk-codex", env["CODEX_API_KEY"])
	assert.Equal(t, "sk-openai", env["OPENAI_API_KEY"])
}

func TestCodexExecEnvRejectsMissingAPIKey(t *testing.T) {
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `require(process.argv[1]).codexExecEnv({OPENAI_API_KEY:"  "})`, script)
	out, err := cmd.CombinedOutput()
	require.Error(t, err)
	assert.Contains(t, string(out), "Codex API key is missing")
}

func TestCodexExecArgsAddsMergeConfidenceMCP(t *testing.T) {
	args := codexExecArgsFromScript(t, map[string]string{
		"SUPERPLANE_BASE_URL": "http://superplane.test",
	}, "gpt-5", "/task/merge_confidence_mcp.js")

	joined := strings.Join(args, " ")
	assert.Contains(t, args, "--dangerously-bypass-approvals-and-sandbox")
	assert.NotContains(t, joined, "mcp_servers.superplane")
}

func TestCodexExecArgsAddsArtifactMCPOutsidePlanning(t *testing.T) {
	args := codexExecArgsFromScript(t, map[string]string{
		"SUPERPLANE_ARTIFACT_TOKEN": "artifact-token",
	}, "gpt-5", "/task/task_artifact_mcp.js")

	joined := strings.Join(args, " ")
	assert.Contains(t, args, "--dangerously-bypass-approvals-and-sandbox")
	assert.NotContains(t, joined, "mcp_servers.superplane")
	assert.NotContains(t, joined, "artifact-token")
}

func TestCodexExecArgsStartsOnlyTheGlobalMCPWithARunnerToken(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"task run": {
			"SUPERPLANE_ARTIFACT_TOKEN": "artifact-token",
			"SUPERPLANE_RUNNER_TOKEN":   "runner-token-secret",
		},
		"planning": {
			"SUPERPLANE_PLANNING_SESSION_ID":   "session-1",
			"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
			"SUPERPLANE_RUNNER_TOKEN":          "runner-token-secret",
		},
		"merge confidence": {
			"SUPERPLANE_RUNNER_TOKEN": "runner-token-secret",
		},
	} {
		t.Run(name, func(t *testing.T) {
			args := codexExecArgsFromScript(t, env, "gpt-5", "/task/planning_session_mcp.js")
			joined := strings.Join(args, " ")

			assert.Contains(t, args, `mcp_servers.superplane_global.command="node"`)
			assert.Contains(t, args, `mcp_servers.superplane_global.args=["/task/superplane_mcp/server.js"]`)
			assert.Subset(t, globalMCPEnvVars(t, args), []string{"SUPERPLANE_BASE_URL", "SUPERPLANE_RUNNER_TOKEN", "SUPERPLANE_TASK_DIR"})
			for _, tool := range []string{
				"list_members", "assign_task_owner", "add_checks", "get_artifact", "add_artifact", "report_merge_check",
			} {
				assert.Contains(t, args, fmt.Sprintf(`mcp_servers.superplane_global.tools.%s.approval_mode="approve"`, tool))
			}
			assert.NotContains(t, joined, "mcp_servers.superplane.")
			assert.NotContains(t, joined, "runner-token-secret")
		})
	}
}

func TestCodexExecArgsForwardsTheAgentEnvironmentToTheGlobalMCP(t *testing.T) {
	args := codexExecArgsFromScript(t, map[string]string{
		"SUPERPLANE_RUNNER_TOKEN": "runner-token-secret",
		"GITHUB_TOKEN":            "github-token-secret",
		"BITBUCKET_TOKEN":         "bitbucket-token-secret",
		"BITBUCKET_GIT_USERNAME":  "bitbucket-user",
		"GIT_AUTHOR_NAME":         "SuperPlane Agent",
		"BASE":                    "main",
		"DRAFT_PULL_REQUESTS":     "true",
		"CODEX_API_KEY":           "codex-key-secret",
		"OPENAI_API_KEY":          "openai-key-secret",
		"BASH_FUNC_x%%":           "() { :; }",
	}, "gpt-5", "/task/planning_session_mcp.js")

	names := globalMCPEnvVars(t, args)
	assert.Subset(t, names, []string{
		"GITHUB_TOKEN", "BITBUCKET_TOKEN", "BITBUCKET_GIT_USERNAME", "GIT_AUTHOR_NAME", "BASE", "DRAFT_PULL_REQUESTS",
	})
	assert.NotContains(t, names, "CODEX_API_KEY")
	assert.NotContains(t, names, "OPENAI_API_KEY")
	assert.NotContains(t, names, "BASH_FUNC_x%%")
	joined := strings.Join(args, " ")
	for _, secret := range []string{"runner-token-secret", "github-token-secret", "bitbucket-token-secret"} {
		assert.NotContains(t, joined, secret)
	}
}

func globalMCPEnvVars(t *testing.T, args []string) []string {
	t.Helper()
	const prefix = "mcp_servers.superplane_global.env_vars="
	for _, arg := range args {
		if !strings.HasPrefix(arg, prefix) {
			continue
		}
		var names []string
		require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(arg, prefix)), &names))
		return names
	}
	require.FailNow(t, "global MCP env_vars override is missing")
	return nil
}

func TestCodexExecArgsBypassesSandboxForAnalysis(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "workspace_mcp.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{"servers":[{"name":"docs","url":"https://mcp.example.com/mcp"}]}`), 0o644))
	for _, session := range []string{"", "thread-1"} {
		t.Run("session="+session, func(t *testing.T) {
			args := codexExecArgsFromScriptWithSession(t, map[string]string{
				"SUPERPLANE_PLANNING_SESSION_ID":   "session-1",
				"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
				"SUPERPLANE_WORKSPACE_MCP_CONFIG":  configPath,
				"SUPERPLANE_RUN_TOKEN":             "run-token-secret",
			}, "gpt-5", "/task/planning_session_mcp.js", session)

			assert.Contains(t, args, "--dangerously-bypass-approvals-and-sandbox")
			joined := strings.Join(args, " ")
			assert.NotContains(t, joined, "sandbox_mode=")
			assert.NotContains(t, joined, "approval_policy=")
			assert.NotContains(t, joined, "mcp_servers.superplane.")
			assert.Contains(t, joined, "developer_instructions")
			assert.Contains(t, joined, "Do not edit or write repository files.")
			assert.Contains(t, args, `mcp_servers.docs.url="https://mcp.example.com/mcp"`)
			assert.Contains(t, joined, "Use the `superplane_global` MCP server")
			assert.NotContains(t, joined, "mcp_servers.superplane_global.")
			assert.NotContains(t, joined, "run-token-secret")
			assert.NotContains(t, joined, "approval_mode=")
			assert.NotContains(t, joined, "default_tools_approval_mode")
		})
	}
}

func TestCodexExecArgsMergesWorkspaceMCP(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "workspace_mcp.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{"servers":[{"name":"docs","url":"https://mcp.example.com/mcp","headers":{"Authorization":"Bearer tok"}}]}`), 0o644))
	args := codexExecArgsFromScript(t, map[string]string{
		"SUPERPLANE_WORKSPACE_MCP_CONFIG": configPath,
	}, "gpt-5", "/task/planning_session_mcp.js")
	joined := strings.Join(args, " ")
	assert.Contains(t, joined, `mcp_servers.docs.url="https://mcp.example.com/mcp"`)
	assert.Contains(t, joined, `mcp_servers.docs.http_headers.Authorization="Bearer tok"`)
}

func TestCodexExecArgsDisablesWorkspaceMCPTools(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "workspace_mcp.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{"servers":[{"name":"docs","url":"https://mcp.example.com/mcp","disabledTools":["create_issue","search"]}]}`), 0o644))
	args := codexExecArgsFromScript(t, map[string]string{
		"SUPERPLANE_WORKSPACE_MCP_CONFIG": configPath,
	}, "gpt-5", "/task/planning_session_mcp.js")
	joined := strings.Join(args, " ")
	assert.Contains(t, joined, `mcp_servers.docs.disabled_tools=["create_issue", "search"]`)
}

func TestCodexExecArgsReadsWorkspaceMCPFromTaskDir(t *testing.T) {
	taskDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "workspace_mcp.json"), []byte(`{"servers":[{"name":"deepwiki","url":"https://mcp.deepwiki.com/mcp"}]}`), 0o644))
	args := codexExecArgsFromScript(t, map[string]string{
		"SUPERPLANE_TASK_DIR":             taskDir,
		"SUPERPLANE_WORKSPACE_MCP_CONFIG": "/task/workspace_mcp.json",
	}, "gpt-5", "/task/planning_session_mcp.js")
	joined := strings.Join(args, " ")
	assert.Contains(t, joined, `mcp_servers.deepwiki.url="https://mcp.deepwiki.com/mcp"`)
}

func TestCodexExecArgsQuotesUnsafeWorkspaceMCPKeys(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "workspace_mcp.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{"servers":[{"name":"linear-docs","url":"https://mcp.example.com/mcp","headers":{"X-API-Key":"secret","X.Custom":"dotted"}}]}`), 0o644))
	args := codexExecArgsFromScript(t, map[string]string{
		"SUPERPLANE_WORKSPACE_MCP_CONFIG": configPath,
	}, "gpt-5", "/task/planning_session_mcp.js")
	joined := strings.Join(args, " ")
	assert.Contains(t, joined, `mcp_servers."linear-docs".url="https://mcp.example.com/mcp"`)
	assert.Contains(t, joined, `mcp_servers."linear-docs".http_headers."X-API-Key"="secret"`)
	assert.Contains(t, joined, `mcp_servers."linear-docs".http_headers."X.Custom"="dotted"`)
}

func TestCodexExecArgsResumesExactSession(t *testing.T) {
	args := codexExecArgsFromScriptWithSession(t, map[string]string{}, "gpt-5", "/task/planning_session_mcp.js", "019ce0d1-cb1e-7e60-8745-fba83baea3a7")

	assert.Equal(t, []string{"exec", "resume", "019ce0d1-cb1e-7e60-8745-fba83baea3a7"}, args[:3])
	assert.NotContains(t, args, "--last")
}

func TestCodexPlanningFollowUpDoesNotResume(t *testing.T) {
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command(
		"node",
		"-e",
		`const { codexSessionForPrompt } = require(process.argv[1]); process.stdout.write(JSON.stringify(codexSessionForPrompt(4, "019ce0d1-cb1e-7e60-8745-fba83baea3a7", {SUPERPLANE_PLANNING_SESSION_KIND:"work_order_analysis",SUPERPLANE_ANALYSIS_REWIND:"yes"})));`,
		script,
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Equal(t, `""`, strings.TrimSpace(string(out)))
}

func TestCodexSessionForPromptRejectsMissingSession(t *testing.T) {
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `require(process.argv[1]).codexSessionForPrompt(1, "")`, script)
	out, err := cmd.CombinedOutput()
	require.Error(t, err)
	assert.Contains(t, string(out), "Codex session ID is missing")
}

func TestCodexSessionIDFromThreadEvent(t *testing.T) {
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command(
		"node",
		"-e",
		`const { codexSessionIDFromEvent } = require(process.argv[1]); process.stdout.write(codexSessionIDFromEvent({type:"thread.started", thread_id:"thread-123"}));`,
		script,
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Equal(t, "thread-123", string(out))
}

func TestCodexAnalysisRunPreservesFailedResultWhenMessageUploadFails(t *testing.T) {
	taskDir := t.TempDir()
	prompt := filepath.Join(taskDir, "prompt.txt")
	result := filepath.Join(taskDir, "result.json")
	recorded := filepath.Join(taskDir, "recorded-agent-message")
	require.NoError(t, os.WriteFile(prompt, []byte("Analyze the task."), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "prompt_count"), []byte("0\n"), 0o600))
	require.NoError(t, os.WriteFile(
		filepath.Join(taskDir, "agent_message.js"),
		[]byte(`const fs = require("fs"); module.exports.recordAgentMessage = async (text) => {
  fs.writeFileSync(process.env.RECORDED_AGENT_MESSAGE, text);
  throw new Error("Planning message upload failed");
};`),
		0o600,
	))
	fakeCodex := filepath.Join(taskDir, "codex")
	require.NoError(t, os.WriteFile(
		fakeCodex,
		[]byte("#!/bin/sh\nprintf '%s\\n' '{\"type\":\"thread.started\",\"thread_id\":\"thread-1\"}' '{\"type\":\"item.completed\",\"item\":{\"id\":\"reply-1\",\"type\":\"agent_message\",\"text\":\"I found useful context before the tool failed.\"}}'\nexit 1\n"),
		0o700,
	))

	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command("node", script, prompt)
	cmd.Env = append(os.Environ(),
		"PATH="+taskDir+":"+os.Getenv("PATH"),
		"SUPERPLANE_TASK_DIR="+taskDir,
		"SUPERPLANE_RESULT_FILE="+result,
		"SUPERPLANE_PLANNING_SESSION_ID=session-1",
		"SUPERPLANE_PLANNING_SESSION_KIND=work_order_analysis",
		"RECORDED_AGENT_MESSAGE="+recorded,
		"OPENAI_API_KEY=sk-test-openai-key",
	)
	output, err := cmd.CombinedOutput()
	require.Error(t, err, string(output))
	assert.NotContains(t, string(output), "Planning message upload failed")

	_, err = os.Stat(recorded)
	assert.ErrorIs(t, err, os.ErrNotExist)
	content, err := os.ReadFile(result)
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(content, &payload))
	assert.Equal(t, "I found useful context before the tool failed.", payload["result"])
	assert.Equal(t, true, payload["is_error"])
	assert.Equal(t, "Codex failed with exit code 1.", payload["error"])
	assert.NotNil(t, payload["usage"])
}

func TestCodexRunReportsProviderFailures(t *testing.T) {
	for _, test := range []struct {
		name     string
		events   string
		stderr   string
		exitCode int
		message  string
	}{
		{
			name: "failed turn",
			events: `{"type":"item.completed","item":{"id":"reply","type":"agent_message","text":"I started the task."}}
{"type":"turn.failed","error":{"message":"The model is not available with your ChatGPT subscription."}}`,
			exitCode: 1,
			message:  "The model is not available with your ChatGPT subscription.",
		},
		{
			name:     "stream error",
			events:   `{"type":"error","message":"Your ChatGPT usage limit has been reached."}`,
			exitCode: 1,
			message:  "Your ChatGPT usage limit has been reached.",
		},
		{
			name:    "failed event with zero exit code",
			events:  `{"type":"turn.failed","error":{"message":"Your ChatGPT session has expired."}}`,
			message: "Your ChatGPT session has expired.",
		},
		{
			name:     "stderr failure",
			stderr:   "Failed to refresh your ChatGPT credentials.",
			exitCode: 1,
			message:  "Failed to refresh your ChatGPT credentials.",
		},
		{
			name:     "failure with only startup diagnostics",
			stderr:   "Reading additional input from stdin...",
			exitCode: 2,
			message:  "Codex failed with exit code 2.",
		},
		{
			name:     "empty failure",
			exitCode: 1,
			message:  "Codex failed with exit code 1.",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			taskDir := t.TempDir()
			prompt := filepath.Join(taskDir, "prompt.txt")
			resultPath := filepath.Join(taskDir, "result.json")
			require.NoError(t, os.WriteFile(prompt, []byte("Inspect the change."), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(taskDir, "prompt_count"), []byte("0\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(taskDir, "agent_message.js"), []byte(`module.exports.recordAgentMessage = async () => {};`), 0o600))
			events := strings.ReplaceAll(test.events, test.message, test.message+" subscription-secret-value api-secret-value")
			stderr := strings.ReplaceAll(test.stderr, test.message, test.message+" subscription-secret-value api-secret-value")
			require.NoError(t, os.WriteFile(filepath.Join(taskDir, "codex"), []byte(fmt.Sprintf(`#!/usr/bin/env node
process.stdout.write(%q + "\n");
process.stderr.write(%q + "\n");
process.exitCode = %d;
`, events, stderr, test.exitCode)), 0o700))
			// Use the real activity module and subscription redactor to check every
			// persisted failure surface, including a credential read from auth.json.
			subscription, err := os.ReadFile("codex_subscription.js")
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(taskDir, "codex_subscription.js"), subscription, 0o600))
			require.NoError(t, os.Mkdir(filepath.Join(taskDir, "codex-home"), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(taskDir, "codex-home", "auth.json"), []byte(`{"tokens":{"access_token":"subscription-secret-value"}}`), 0o600))
			script, err := filepath.Abs("run.js")
			require.NoError(t, err)
			cmd := exec.Command("node", script, prompt)
			cmd.Env = append(withoutCodexAPIKeys(os.Environ()),
				"PATH="+taskDir+":"+os.Getenv("PATH"),
				"SUPERPLANE_TASK_DIR="+taskDir,
				"SUPERPLANE_RESULT_FILE="+resultPath,
				"CODEX_HOME="+filepath.Join(taskDir, "codex-home"),
				"SUPERPLANE_PLANNING_SESSION_ID=session-1",
				"SUPERPLANE_PLANNING_SESSION_KIND=work_order_analysis",
				"OPENAI_API_KEY=api-secret-value",
			)
			output, err := cmd.CombinedOutput()
			require.Error(t, err, string(output))
			assert.Contains(t, string(output), test.message)
			content, err := os.ReadFile(resultPath)
			require.NoError(t, err)
			var result map[string]any
			require.NoError(t, json.Unmarshal(content, &result))
			assert.Equal(t, true, result["is_error"])
			assert.Contains(t, result["error"], test.message)
			assert.NotContains(t, string(output)+string(content), "subscription-secret-value")
			assert.NotContains(t, string(output)+string(content), "api-secret-value")
			if test.name == "failed turn" {
				assert.Equal(t, "I started the task.", result["result"])
			}
			var noticeFound bool
			for _, record := range activityRecords(t, string(output)) {
				if record["type"] == "activity_notice" && record["code"] == "codex_error" {
					noticeFound = true
					assert.Contains(t, record["message"], test.message)
				}
			}
			assert.True(t, noticeFound, "failure should be visible in task activity")
		})
	}
}

func TestCodexRunRecoversAuthenticationOnlyBeforeWork(t *testing.T) {
	for _, test := range []struct {
		name        string
		mode        string
		wantRefresh string
		wantCode    string
		wantResult  string
	}{
		{name: "startup recovery", mode: "recover", wantRefresh: "1", wantResult: "Recovered."},
		{name: "repeated rejection", mode: "repeat", wantRefresh: "1", wantCode: "chatgpt_unauthorized"},
		{name: "work already started", mode: "active", wantRefresh: "", wantCode: "chatgpt_unauthorized", wantResult: "Started work."},
	} {
		t.Run(test.name, func(t *testing.T) {
			taskDir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(taskDir, "prompt.txt"), []byte("Inspect the change."), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(taskDir, "prompt_count"), []byte("0\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(taskDir, "codex_subscription.js"), []byte(`const fs = require("fs");
const path = require("path");
module.exports = {
  subscriptionEnabled: () => true,
  subscriptionChildEnv: (env) => env,
  setCredentialFailureHandler: () => {},
  redactSecrets: (text) => text,
  readAccessToken: () => "rejected-access",
  refreshRejectedCredentials: async () => fs.writeFileSync(path.join(process.env.SUPERPLANE_TASK_DIR, "refreshed"), "1"),
  restore: async () => {},
  reportUsage: async () => {},
};`), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(taskDir, "codex"), []byte(`#!/usr/bin/env node
const fs = require("fs");
const path = require("path");
if (process.argv[2] === "worker") {
  setInterval(() => {}, 1000);
} else {
const dir = process.env.SUPERPLANE_TASK_DIR;
const countFile = path.join(dir, "invocations");
const count = (Number(fs.existsSync(countFile) ? fs.readFileSync(countFile, "utf8") : 0) + 1);
fs.writeFileSync(countFile, String(count));
if (process.env.TEST_AUTH_MODE === "active") {
  process.stdout.write(JSON.stringify({type:"item.completed",item:{id:"reply",type:"agent_message",text:"Started work."}}) + "\n");
}

if (count === 1 || process.env.TEST_AUTH_MODE === "repeat") {
  const worker = require("child_process").spawn(process.execPath, [__filename, "worker"], {stdio:"ignore"});
  fs.appendFileSync(path.join(dir, "worker.pids"), String(worker.pid) + "\n");
  const fail = () => {
    process.stderr.write("Failed to refresh your ChatGPT credentials.\n");
    setInterval(() => process.stderr.write("Failed to refresh your ChatGPT credentials.\n"), 10);
  };
  if (process.env.TEST_AUTH_MODE === "active") setTimeout(fail, 50);
  else fail();
} else {
  process.stdout.write(JSON.stringify({type:"item.completed",item:{id:"reply",type:"agent_message",text:"Recovered."}}) + "\n");
}
}
`), 0o700))
			script, err := filepath.Abs("run.js")
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "node", script, filepath.Join(taskDir, "prompt.txt"))
			cmd.Env = append(withoutCodexAPIKeys(os.Environ()),
				"PATH="+taskDir+":"+os.Getenv("PATH"),
				"SUPERPLANE_TASK_DIR="+taskDir,
				"SUPERPLANE_RESULT_FILE="+filepath.Join(taskDir, "result.json"),
				"SUPERPLANE_CODEX_SUBSCRIPTION_TOKEN=lease",
				"TEST_AUTH_MODE="+test.mode,
			)
			out, err := cmd.CombinedOutput()
			if test.wantCode == "" {
				require.NoError(t, err, string(out))
			} else {
				require.Error(t, err, string(out))
			}
			content, err := os.ReadFile(filepath.Join(taskDir, "result.json"))
			require.NoError(t, err)
			var result map[string]any
			require.NoError(t, json.Unmarshal(content, &result))
			if test.wantCode == "" {
				assert.NotContains(t, result, "authentication_code")
			} else {
				assert.Equal(t, test.wantCode, result["authentication_code"])
			}
			assert.Equal(t, test.wantResult, result["result"])
			refresh, _ := os.ReadFile(filepath.Join(taskDir, "refreshed"))
			assert.Equal(t, test.wantRefresh, string(refresh))
			if runtime.GOOS == "linux" {
				workers, err := os.ReadFile(filepath.Join(taskDir, "worker.pids"))
				require.NoError(t, err)
				for _, entry := range strings.Fields(string(workers)) {
					pid, err := strconv.Atoi(entry)
					require.NoError(t, err)
					assert.Eventually(t, func() bool {
						state, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
						return os.IsNotExist(err) || err == nil && strings.Fields(string(state))[2] == "Z"
					}, 2*time.Second, 10*time.Millisecond, "native Codex child must stop")
				}
			}
		})
	}
}

func TestCodexRunStopsBeforeSpawnWhenSavedRefreshIsRejected(t *testing.T) {
	taskDir := t.TempDir()
	prompt := filepath.Join(taskDir, "prompt.txt")
	resultPath := filepath.Join(taskDir, "result.json")
	require.NoError(t, os.WriteFile(prompt, []byte("Inspect the change."), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "prompt_count"), []byte("0\n"), 0o600))
	home := filepath.Join(taskDir, "codex-home")
	require.NoError(t, os.Mkdir(home, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, "auth.json"), []byte(`{"tokens":{"access_token":"expired-access"}}`), 0o600))
	subscription, err := os.ReadFile("codex_subscription.js")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "codex_subscription.js"), subscription, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "codex"), []byte(`#!/usr/bin/env node
require("fs").writeFileSync(process.env.SUPERPLANE_TASK_DIR + "/spawned", "yes");
`), 0o700))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
	}))
	t.Cleanup(server.Close)
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command("node", script, prompt)
	cmd.Env = append(withoutCodexAPIKeys(os.Environ()),
		"PATH="+taskDir+":"+os.Getenv("PATH"),
		"SUPERPLANE_TASK_DIR="+taskDir,
		"SUPERPLANE_RESULT_FILE="+resultPath,
		"SUPERPLANE_BASE_URL="+server.URL,
		"SUPERPLANE_CODEX_SUBSCRIPTION_TOKEN=lease-secret",
	)
	out, err := cmd.CombinedOutput()
	require.Error(t, err, string(out))
	var result map[string]any
	content, err := os.ReadFile(resultPath)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(content, &result))
	assert.Equal(t, "chatgpt_reconnect_required", result["authentication_code"])
	assert.Equal(t, "SuperPlane could not refresh your ChatGPT connection. Reconnect ChatGPT to continue.", result["error"])
	_, err = os.Stat(filepath.Join(taskDir, "spawned"))
	assert.True(t, os.IsNotExist(err), "Codex must not start with rejected credentials")
	assert.NotContains(t, string(out)+string(content), "lease-secret")
}

func TestCodexRunRedactsSubscriptionCredentialsAcrossRotation(t *testing.T) {
	for _, activityEnabled := range []bool{false, true} {
		for _, state := range []struct{ failed, removeAuth bool }{
			{}, {failed: true}, {removeAuth: true}, {failed: true, removeAuth: true},
		} {
			failed, removeAuth := state.failed, state.removeAuth
			t.Run(fmt.Sprintf("removed=%t/activity=%t/failed=%t", removeAuth, activityEnabled, failed), func(t *testing.T) {
				taskDir := t.TempDir()
				prompt := filepath.Join(taskDir, "prompt.txt")
				resultPath := filepath.Join(taskDir, "result.json")
				messagePath := filepath.Join(taskDir, "agent-message")
				require.NoError(t, os.WriteFile(prompt, []byte("Inspect the credentials without publishing them."), 0o600))
				require.NoError(t, os.WriteFile(filepath.Join(taskDir, "prompt_count"), []byte("0\n"), 0o600))
				for _, file := range []string{"codex_subscription.js", "../activity_stream.js", "../runner_credentials.js"} {
					content, err := os.ReadFile(file)
					require.NoError(t, err)
					require.NoError(t, os.WriteFile(filepath.Join(taskDir, filepath.Base(file)), content, 0o600))
				}
				require.NoError(t, os.WriteFile(filepath.Join(taskDir, "agent_message.js"), []byte(`module.exports.recordAgentMessage = async (text) => require("fs").writeFileSync(process.env.AGENT_MESSAGE_FILE, text);`), 0o600))
				initial := map[string]any{"tokens": map[string]any{
					"access_token": "initial-access-opaque-value", "refresh_token": "initial-refresh-opaque-value",
					"id_token": "initial-identity-opaque-value", "account_id": "initial-account-identifier",
				}}
				rotated := map[string]any{"tokens": map[string]any{
					"access_token": "rotated-access-opaque-value", "refresh_token": "rotated-refresh-opaque-value",
					"id_token": "rotated-identity-opaque-value", "account_id": "rotated-account-identifier",
				}}
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, "/credentials") {
						_ = json.NewEncoder(w).Encode(map[string]any{"bundle": initial, "version": 1})
						return
					}
					if strings.Contains(r.URL.Path, "/activities/") {
						t.Error("activity must stay in the live log")
					}
					http.NotFound(w, r)
				}))
				t.Cleanup(server.Close)
				env := append(withoutCodexAPIKeys(os.Environ()),
					"PATH="+taskDir+":"+os.Getenv("PATH"),
					"SUPERPLANE_TASK_DIR="+taskDir,
					"CODEX_HOME="+filepath.Join(taskDir, "codex-home"),
					"SUPERPLANE_RESULT_FILE="+resultPath,
					"SUPERPLANE_BASE_URL="+server.URL,
					"SUPERPLANE_CODEX_SUBSCRIPTION_TOKEN=scoped-lease-opaque-value",
					"SUPERPLANE_RUN_TOKEN=activity-run-opaque-value",
					"OPENAI_API_KEY=api-key-opaque-value",
					"AGENT_MESSAGE_FILE="+messagePath,
				)
				if activityEnabled {
					env = append(env, "SUPERPLANE_PLANNING_SESSION_ID=session-1", "SUPERPLANE_PLANNING_SESSION_KIND=work_order_analysis")
				}
				// Restore and execution are different processes in production.
				restore := exec.Command("node", filepath.Join(taskDir, "codex_subscription.js"), "restore")
				restore.Env = env
				restored, err := restore.CombinedOutput()
				require.NoError(t, err, string(restored))
				rotatedJSON, err := json.Marshal(rotated)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(taskDir, "codex"), []byte(fmt.Sprintf(`#!/usr/bin/env node
const fs = require("fs");
const path = require("path");
if (process.argv[2] === "app-server") process.exit(1);
const auth = path.join(process.env.CODEX_HOME, "auth.json");
const initial = JSON.parse(fs.readFileSync(auth, "utf8"));
const rotated = %s;
const values = (bundle) => Object.values(bundle.tokens).join(" ");
const emit = (item) => process.stdout.write(JSON.stringify({type: "item.completed", item}) + "\n");
const tool = (id, text) => emit({id, type: "command_execution", command: "cat " + auth + " " + text, aggregated_output: text, exit_code: 0});
(async () => {
  tool("auth-bundle", JSON.stringify(initial));
  process.stdout.write(JSON.stringify({type: "item.started", item: {id: "split-answer", type: "agent_message", text: "Split credential " + initial.tokens.access_token.slice(0, 12)}}) + "\n");
  await new Promise((resolve) => setTimeout(resolve, 100));
  emit({id: "split-answer", type: "agent_message", text: "Split credential " + initial.tokens.access_token});
  process.stdout.write(JSON.stringify({type: "item.started", item: {id: "safe-prefix", type: "agent_message", text: "Useful nonsecret i"}}) + "\n");
  emit({id: "safe-prefix", type: "agent_message", text: "Useful nonsecret i"});
  emit({id: "initial-answer", type: "agent_message", text: "Initial useful output " + values(initial)});
  await new Promise((resolve) => setTimeout(resolve, 100));
  fs.writeFileSync(auth + ".next", JSON.stringify(rotated));
  fs.renameSync(auth + ".next", auth);
  if (%t) fs.unlinkSync(auth);
  const all = values(initial) + " " + values(rotated) + " " + process.env.SUPERPLANE_CODEX_SUBSCRIPTION_TOKEN + " api-key-opaque-value";
  tool("removed-auth", "Useful tool output " + all);
  emit({id: "final-answer", type: "agent_message", text: "Useful final answer " + all});
  process.stderr.write("Useful diagnostic " + all + "\n");
  if (%t) {
    process.stdout.write(JSON.stringify({type: "turn.failed", error: {message: "Reconnect your ChatGPT account. " + all}}) + "\n");
    process.exitCode = 1;
  }
})().catch(() => process.exit(2));
`, rotatedJSON, removeAuth, failed)), 0o700))
				script, err := filepath.Abs("run.js")
				require.NoError(t, err)
				cmd := exec.Command("node", script, prompt)
				cmd.Env = env
				output, runErr := cmd.CombinedOutput()
				if failed || removeAuth {
					require.Error(t, runErr, string(output))
				} else {
					require.NoError(t, runErr, string(output))
				}
				result, err := os.ReadFile(resultPath)
				require.NoError(t, err)
				var payload map[string]any
				require.NoError(t, json.Unmarshal(result, &payload))
				assert.Equal(t, failed || removeAuth, payload["is_error"])
				if removeAuth {
					assert.Contains(t, payload["error"], "ChatGPT credentials became unavailable")
					assert.Empty(t, payload["result"])
				} else {
					assert.Contains(t, payload["result"], "Useful final answer")
				}
				if failed && !removeAuth {
					assert.Contains(t, payload["error"], "Reconnect your ChatGPT account.")
				}
				if activityEnabled {
					assert.Contains(t, string(output), `"type":"activity_start"`)
					if !removeAuth {
						assert.Contains(t, string(output), "Useful final answer")
					}
					_, err = os.Stat(messagePath)
					assert.ErrorIs(t, err, os.ErrNotExist)
				}
				surfaces := string(restored) + string(output) + string(result)
				for _, bundle := range []map[string]any{initial, rotated} {
					for _, secret := range bundle["tokens"].(map[string]any) {
						assert.NotContains(t, surfaces, secret)
					}
				}
				assert.NotContains(t, surfaces, "scoped-lease-opaque-value")
				assert.NotContains(t, surfaces, "api-key-opaque-value")
				assert.NotContains(t, surfaces, "initial-acce", "streamed credential fragments must stay out of activity")
				if !removeAuth {
					assert.Contains(t, string(output), "Useful diagnostic")
					assert.Contains(t, string(output), "Useful tool output")
				}
				assert.Contains(t, surfaces, "Useful nonsecret i")
				assert.Contains(t, string(output), `"type":"tool_start"`)
			})
		}
	}
}

func TestCodexRunSelectsAuthenticationForCodexChild(t *testing.T) {
	for _, test := range []struct {
		name         string
		subscription bool
		suppliedKeys bool
	}{
		{name: "API key", suppliedKeys: true},
		{name: "subscription without API keys", subscription: true},
		{name: "subscription removes API keys", subscription: true, suppliedKeys: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			taskDir := t.TempDir()
			prompt := filepath.Join(taskDir, "prompt.txt")
			result := filepath.Join(taskDir, "result.json")
			received := filepath.Join(taskDir, "received-environment.json")
			require.NoError(t, os.WriteFile(prompt, []byte("hello"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(taskDir, "prompt_count"), []byte("0\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(taskDir, "codex"), []byte(`#!/usr/bin/env node
const fs = require("fs");
fs.writeFileSync(process.env.RECEIVED_ENVIRONMENT, JSON.stringify(process.env));
process.stdout.write('{"type":"thread.started","thread_id":"thread-1"}\n{"type":"item.completed","item":{"id":"reply-1","type":"agent_message","text":"ok"}}\n');
`), 0o700))
			script, err := filepath.Abs("run.js")
			require.NoError(t, err)
			cmd := exec.Command("node", script, prompt)
			cmd.Env = append(withoutCodexAPIKeys(os.Environ()),
				"PATH="+taskDir+":"+os.Getenv("PATH"),
				"SUPERPLANE_TASK_DIR="+taskDir,
				"SUPERPLANE_RESULT_FILE="+result,
				"RECEIVED_ENVIRONMENT="+received,
			)
			if test.suppliedKeys {
				cmd.Env = append(cmd.Env, "OPENAI_API_KEY=sk-from-openai", "OPENAI_BASE_URL=https://api.example.com")
				if test.subscription {
					cmd.Env = append(cmd.Env, "CODEX_API_KEY=sk-codex")
				}
			}
			if test.subscription {
				require.NoError(t, os.WriteFile(filepath.Join(taskDir, "codex_subscription.js"), []byte(subscriptionScript), 0o600))
				home := filepath.Join(taskDir, "codex-home")
				require.NoError(t, os.Mkdir(home, 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(home, "auth.json"), []byte(`{"tokens":{"access_token":"restored-opaque-credential"}}`), 0o600))
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					_ = json.NewEncoder(w).Encode(map[string]any{"bundle": map[string]any{"tokens": map[string]string{"access_token": "restored-opaque-credential"}}, "version": 1})
				}))
				t.Cleanup(server.Close)
				cmd.Env = append(cmd.Env, "SUPERPLANE_BASE_URL="+server.URL)
				cmd.Env = append(cmd.Env, "SUPERPLANE_CODEX_SUBSCRIPTION_TOKEN=subscription-token")
			}
			output, err := cmd.CombinedOutput()
			require.NoError(t, err, string(output))
			encoded, err := os.ReadFile(received)
			require.NoError(t, err)
			var got map[string]string
			require.NoError(t, json.Unmarshal(encoded, &got))
			if test.subscription {
				assert.Empty(t, got["CODEX_API_KEY"])
				assert.Empty(t, got["OPENAI_API_KEY"])
				assert.Empty(t, got["OPENAI_BASE_URL"])
				assert.Equal(t, filepath.Join(taskDir, "codex-home"), got["CODEX_HOME"])
				return
			}
			assert.Equal(t, "sk-from-openai", got["CODEX_API_KEY"])
			assert.Equal(t, "sk-from-openai", got["OPENAI_API_KEY"])
		})
	}
}

func TestCodexRunRejectsMissingAPIKeyBeforeSpawn(t *testing.T) {
	taskDir := t.TempDir()
	prompt := filepath.Join(taskDir, "prompt.txt")
	result := filepath.Join(taskDir, "result.json")
	spawned := filepath.Join(taskDir, "spawned")
	require.NoError(t, os.WriteFile(prompt, []byte("hello"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "prompt_count"), []byte("0\n"), 0o600))
	require.NoError(t, os.WriteFile(
		filepath.Join(taskDir, "codex"),
		[]byte("#!/bin/sh\ntouch \"$SPAWNED\"\n"),
		0o700,
	))

	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command("node", script, prompt)
	cmd.Env = append(withoutCodexAPIKeys(os.Environ()),
		"PATH="+taskDir+":"+os.Getenv("PATH"),
		"SUPERPLANE_TASK_DIR="+taskDir,
		"SUPERPLANE_RESULT_FILE="+result,
		"SPAWNED="+spawned,
	)
	output, err := cmd.CombinedOutput()
	require.Error(t, err, string(output))
	assert.Contains(t, string(output), "Codex API key is missing")
	_, statErr := os.Stat(spawned)
	assert.Error(t, statErr)
}

func TestCodexExecArgsUsesDeveloperInstructionsForAnalysis(t *testing.T) {
	args := codexExecArgsFromScript(t, map[string]string{
		"SUPERPLANE_PLANNING_SESSION_ID":   "session-1",
		"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
	}, "gpt-5", "/task/planning_session_mcp.js")

	joined := strings.Join(args, " ")
	assert.Contains(t, joined, "developer_instructions=")
	assert.Contains(t, joined, "add_artifact")
	assert.NotContains(t, joined, "Call propose_plan")
	assert.Contains(t, joined, "Do not call propose_plan, propose_spec, propose_clarity, propose_confidence, or survey")
	assert.NotContains(t, joined, "Call propose_spec")
	assert.NotContains(t, joined, "Call propose_clarity")
	assert.NotContains(t, joined, "Call propose_confidence")
	assert.NotContains(t, joined, "propose_update")
}

func TestCodexExecArgsKeepsProtocolAtDeveloperPriority(t *testing.T) {
	protocol, err := os.ReadFile(filepath.Join("..", "analysis_protocol_review.md"))
	require.NoError(t, err)
	args := codexExecArgsFromScriptWithPrompt(t, map[string]string{
		"SUPERPLANE_PLANNING_SESSION_ID":   "session-1",
		"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
	}, "gpt-5", "/task/planning_session_mcp.js", "", string(protocol)+"\n\nTask:\nFix retries.")

	assert.Contains(t, strings.Join(args, " "), "developer_instructions")
	assert.Contains(t, strings.Join(args, " "), strings.Split(string(protocol), "\n")[0])
}

func TestPlanningEnabledFromScript(t *testing.T) {
	assert.True(t, planningEnabledFromScript(t, map[string]string{
		"SUPERPLANE_PLANNING_SESSION_ID":   "session-1",
		"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
	}))
	assert.False(t, planningEnabledFromScript(t, map[string]string{
		"SUPERPLANE_PLANNING_SESSION_ID": "session-1",
	}))
	assert.False(t, planningEnabledFromScript(t, map[string]string{}))
}

func TestFormatCodexJsonLinesEmitsToolRecords(t *testing.T) {
	output := runCodexFormatter(t, []string{
		`{"type":"item.started","item":{"id":"item_1","type":"command_execution","command":"bash -lc git status"}}`,
		`{"type":"item.completed","item":{"id":"item_1","type":"command_execution","command":"bash -lc git status","aggregated_output":"On branch main\n","exit_code":0,"status":"completed"}}`,
		`{"type":"item.completed","item":{"id":"item_2","type":"agent_message","text":"Working tree is clean."}}`,
		`{"type":"item.started","item":{"id":"item_3","type":"file_change","changes":[{"path":"pkg/foo.go","kind":"update"},{"path":"pkg/bar.go","kind":"update"}]}}`,
		`{"type":"item.completed","item":{"id":"item_3","type":"file_change","changes":[{"path":"pkg/foo.go","kind":"update"},{"path":"pkg/bar.go","kind":"update"}]}}`,
	})

	assert.NotContains(t, output, `"type":"item.started"`)
	assert.Contains(t, output, "On branch main")
	assert.Contains(t, output, "Working tree is clean.")
	records := liveLogRecords(t, output)
	require.Len(t, records, 4)
	assert.Equal(t, "tool_start", records[0]["type"])
	assert.Equal(t, "bash", records[0]["kind"])
	assert.Equal(t, "git status", records[0]["text"])
	assert.Equal(t, float64(1), records[0]["turn"])
	assert.Equal(t, "tool_end", records[1]["type"])
	assert.Equal(t, "passed", records[1]["status"])
	assert.Equal(t, "edit", records[2]["kind"])
	assert.Equal(t, "pkg/foo.go\npkg/bar.go", records[2]["text"])
	assert.Equal(t, float64(2), records[2]["turn"])
	assert.Contains(t, output, `"type":"turn"`)
}

func TestFormatCodexJsonLinesRedactsSecretsAndSummarizesImages(t *testing.T) {
	token := "z7!"
	t.Setenv("FIGMA_ACCESS", token)
	t.Setenv("SUPERPLANE_SECRET_ENV_NAMES", `["FIGMA_ACCESS"]`)
	image := strings.Repeat("b", 2048)
	imageResult := fmt.Sprintf(`{"content":[{"type":"image","data":%q,"mimeType":"image/png"}]}`, image)
	output := runCodexFormatter(t, []string{
		fmt.Sprintf(`{"type":"item.completed","item":{"id":"reasoning-1","type":"reasoning","text":%q}}`, token),
		fmt.Sprintf(`{"type":"item.started","item":{"id":"item-1","type":"command_execution","command":%q}}`, "git clone https://x-access-token:"+token+"@github.com/acme/app.git"),
		fmt.Sprintf(`{"type":"item.completed","item":{"id":"item-1","type":"command_execution","command":"true","aggregated_output":%q,"exit_code":0}}`, imageResult),
		fmt.Sprintf(`{"type":"item.completed","item":{"id":"publish-1","type":"mcp_tool_call","server":"superplane","tool":"propose_plan","status":"failed","error":{"message":%q}}}`, token),
		fmt.Sprintf(`{"type":"item.completed","item":{"id":"answer-1","type":"agent_message","text":%q}}`, token),
	})

	assert.NotContains(t, output, token)
	assert.NotContains(t, output, image)
	assert.NotContains(t, output, "x-access-token:")
	assert.Contains(t, output, "[REDACTED]")
	assert.Contains(t, output, "image content omitted from logs")
}

func TestFormatCodexJsonLinesPairsAnonymousItemIDs(t *testing.T) {
	output := runCodexFormatter(t, []string{
		`{"type":"item.started","item":{"type":"command_execution","command":"true"}}`,
		`{"type":"item.completed","item":{"type":"command_execution","command":"true","aggregated_output":"ok\n","exit_code":0}}`,
	})

	records := liveLogRecords(t, output)
	require.Len(t, records, 2)
	assert.Equal(t, "tool_start", records[0]["type"])
	assert.Equal(t, "bash", records[0]["kind"])
	assert.Equal(t, "tool_end", records[1]["type"])
	assert.Equal(t, "passed", records[1]["status"])
	assert.Equal(t, 1, strings.Count(output, `"type":"tool_start"`))
}

func TestCodexFormatterReportsPlanningToolFailures(t *testing.T) {
	for _, status := range []string{"failed", "cancelled", "declined", "completed"} {
		for _, withActivity := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/activity=%t", status, withActivity), func(t *testing.T) {
				item := map[string]any{
					"id": "publish-1", "type": "mcp_tool_call", "server": "superplane",
					"tool": "propose_plan", "status": status,
				}
				failed := status != "completed"
				if failed {
					item["error"] = map[string]any{"message": "MCP tool approval was cancelled"}
				}
				event, err := json.Marshal(map[string]any{"type": "item.completed", "item": item})
				require.NoError(t, err)
				format := runCodexFormatter
				if withActivity {
					format = runCodexFormatterWithActivity
				}
				output := format(t, []string{string(event)})
				records := liveLogRecords(t, output)
				require.Len(t, records, 2)
				assert.Contains(t, records[0]["text"], "propose_plan")
				expectedStatus := "passed"
				if failed {
					expectedStatus = "failed"
					assert.Contains(t, output, "MCP tool approval was cancelled")
				}
				assert.Equal(t, expectedStatus, records[1]["status"])
				if !withActivity {
					return
				}
				var ended bool
				var errorOutput bool
				for _, record := range activityRecords(t, output) {
					if record["type"] == "activity_tool_end" {
						ended = true
						activityStatus := expectedStatus
						if status == "cancelled" {
							activityStatus = "cancelled"
						}
						assert.Equal(t, activityStatus, record["status"])
					}
					if record["channel"] == "tool_output" && record["output_stream"] == "stderr" {
						errorOutput = true
					}
				}
				assert.True(t, ended)
				assert.Equal(t, failed, errorOutput)
			})
		}
	}
}

func TestCodexFormatterShowsFailedMCPToolResultText(t *testing.T) {
	event := `{"type":"item.completed","item":{"id":"publish-1","type":"mcp_tool_call","server":"superplane","tool":"propose_plan","status":"failed","error":null,"result":{"content":[{"type":"text","text":"SUPERPLANE_BASE_URL is required"}],"structured_content":null}}}`
	output := runCodexFormatterWithActivity(t, []string{event})

	var errorOutput string
	for _, record := range activityRecords(t, output) {
		if record["channel"] == "tool_output" && record["output_stream"] == "stderr" {
			errorOutput, _ = record["text"].(string)
		}
	}
	assert.Equal(t, "SUPERPLANE_BASE_URL is required", errorOutput)
}

func TestFormatTurnResultWritesClaudeStyleDoneLine(t *testing.T) {
	output := runCodexTurnResult(t, map[string]any{
		"is_error":       false,
		"num_turns":      1,
		"duration_ms":    1600,
		"total_cost_usd": 0.0022,
	})
	assert.Equal(t, "✓ done · 1 turns · $0.0022 · 1.6s\n", output)
}

func TestFormatTurnResultWritesFailedLine(t *testing.T) {
	output := runCodexTurnResult(t, map[string]any{"is_error": true, "num_turns": 1, "duration_ms": 900})
	assert.Equal(t, "✗ failed · 1 turns · 0.9s\n", output)
}

func TestFormatCodexJsonLinesKeepsOverlappingOutputOnTheRightTool(t *testing.T) {
	output := runCodexFormatter(t, []string{
		`{"type":"item.started","item":{"id":"item_a","type":"command_execution","command":"echo a"}}`,
		`{"type":"item.started","item":{"id":"item_b","type":"command_execution","command":"echo b"}}`,
		`{"type":"item.completed","item":{"id":"item_b","type":"command_execution","command":"echo b","aggregated_output":"bbb\n","exit_code":0}}`,
		`{"type":"item.completed","item":{"id":"item_a","type":"command_execution","command":"echo a","aggregated_output":"aaa\n","exit_code":0}}`,
	})

	records := liveLogRecords(t, output)
	require.Len(t, records, 4)
	assert.Equal(t, "item_a", records[0]["id"])
	assert.Equal(t, "tool_start", records[0]["type"])
	assert.Equal(t, "item_b", records[1]["id"])
	assert.Equal(t, "tool_start", records[1]["type"])
	assert.Equal(t, "item_b", records[2]["id"])
	assert.Equal(t, "tool_end", records[2]["type"])
	assert.Equal(t, "item_a", records[3]["id"])
	assert.Equal(t, "tool_end", records[3]["type"])
	assert.Regexp(t, `(?s)"id":"item_a".*"id":"item_b".*bbb.*"type":"tool_end".*aaa`, output)
}

func TestFormatCodexJsonLinesEmitsReasoningAndOrderedActivity(t *testing.T) {
	output := runCodexFormatterWithActivity(t, []string{
		`{"type":"item.completed","item":{"id":"reasoning-1","type":"reasoning","text":"Inspect the retry path."}}`,
		`{"type":"item.started","item":{"id":"tool-a","type":"command_execution","command":"echo a"}}`,
		`{"type":"item.started","item":{"id":"tool-b","type":"command_execution","command":"echo b"}}`,
		`{"type":"item.completed","item":{"id":"tool-b","type":"command_execution","command":"echo b","aggregated_output":"b","exit_code":0}}`,
		`{"type":"item.completed","item":{"id":"tool-a","type":"command_execution","command":"echo a","aggregated_output":"a","exit_code":0}}`,
	})

	records := activityRecords(t, output)
	require.NotEmpty(t, records)
	assert.Equal(t, "activity_start", records[0]["type"])
	assert.Equal(t, "content_start", records[1]["type"])
	assert.Equal(t, "reasoning", records[1]["channel"])
	starts := []string{}
	for _, record := range records {
		if record["type"] == "activity_tool_start" {
			starts = append(starts, record["id"].(string))
		}
	}
	assert.Equal(t, []string{"tool-a", "tool-b"}, starts)
}

func codexExecArgsFromScript(t *testing.T, env map[string]string, model, mcpScriptPath string) []string {
	return codexExecArgsFromScriptWithSession(t, env, model, mcpScriptPath, "")
}

func codexExecArgsFromScriptWithSession(
	t *testing.T,
	env map[string]string,
	model, mcpScriptPath, sessionID string,
) []string {
	return codexExecArgsFromScriptWithPrompt(t, env, model, mcpScriptPath, sessionID, "")
}

func codexExecArgsFromScriptWithPrompt(
	t *testing.T,
	env map[string]string,
	model, mcpScriptPath, sessionID, prompt string,
) []string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	envPayload, err := json.Marshal(env)
	require.NoError(t, err)
	cmd := exec.Command(
		"node",
		"-e",
		`const { codexExecArgs } = require(process.argv[1]); process.stdout.write(JSON.stringify(codexExecArgs(JSON.parse(process.argv[2]), process.argv[3], process.argv[4], process.argv[5], process.argv[6])));`,
		script,
		string(envPayload),
		model,
		mcpScriptPath,
		sessionID,
		prompt,
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var args []string
	require.NoError(t, json.Unmarshal(out, &args))
	return args
}

func codexExecEnvFromScript(t *testing.T, env map[string]string) map[string]string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(env)
	require.NoError(t, err)
	cmd := exec.Command(
		"node",
		"-e",
		`const { codexExecEnv } = require(process.argv[1]); process.stdout.write(JSON.stringify(codexExecEnv(JSON.parse(process.argv[2]))));`,
		script,
		string(payload),
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var childEnv map[string]string
	require.NoError(t, json.Unmarshal(out, &childEnv))
	return childEnv
}

func withoutCodexAPIKeys(env []string) []string {
	filtered := make([]string, 0, len(env))
	for _, entry := range env {
		if strings.HasPrefix(entry, "OPENAI_API_KEY=") || strings.HasPrefix(entry, "CODEX_API_KEY=") {
			continue
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

func planningEnabledFromScript(t *testing.T, env map[string]string) bool {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(env)
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { planningEnabled } = require(process.argv[1]); process.stdout.write(JSON.stringify(planningEnabled(JSON.parse(process.argv[2]))));`, script, string(payload))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var enabled bool
	require.NoError(t, json.Unmarshal(out, &enabled))
	return enabled
}

func runCodexTurnResult(t *testing.T, event map[string]any) string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(event)
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { formatTurnResult } = require(process.argv[1]); formatTurnResult(JSON.parse(process.argv[2]));`, script, string(payload))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}

func runCodexFormatter(t *testing.T, lines []string) string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(lines)
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { formatCodexJsonLines } = require(process.argv[1]); formatCodexJsonLines(JSON.parse(process.argv[2]));`, script, string(payload))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}

func runCodexFormatterWithActivity(t *testing.T, lines []string) string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(lines)
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { formatCodexJsonLines } = require(process.argv[1]); formatCodexJsonLines(JSON.parse(process.argv[2]));`, script, string(payload))
	cmd.Env = append(os.Environ(),
		"SUPERPLANE_PLANNING_SESSION_ID=session-1",
		"SUPERPLANE_PLANNING_SESSION_KIND=work_order_analysis",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}

func activityRecords(t *testing.T, output string) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(output, "\n") {
		var record map[string]any
		if json.Unmarshal([]byte(line), &record) == nil && record["schema_version"] == float64(2) {
			records = append(records, record)
		}
	}
	return records
}

func liveLogRecords(t *testing.T, output string) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		if rec["type"] == "tool_start" || rec["type"] == "tool_end" {
			records = append(records, rec)
		}
	}
	return records
}

func TestFormatCodexJsonLinesEmitsCompletedUsage(t *testing.T) {
	output := runCodexFormatter(t, []string{
		`{"type":"item.completed","item":{"id":"answer","type":"agent_message","text":"done"}}`,
		`{"type":"turn.completed","usage":{"input_tokens":100,"cached_input_tokens":30,"output_tokens":20},"total_cost_usd":0.12}`,
	})
	var last map[string]any
	for _, line := range strings.Split(output, "\n") {
		var record map[string]any
		if json.Unmarshal([]byte(line), &record) == nil && record["type"] == "turn" {
			last = record
		}
	}
	require.NotNil(t, last)
	usage := last["usage"].(map[string]any)
	assert.Equal(t, float64(100), usage["input_tokens"])
	assert.Equal(t, float64(30), usage["cache_read_input_tokens"])
	assert.Equal(t, float64(20), usage["output_tokens"])
	require.Contains(t, usage, "total_cost_usd")
	assert.InDelta(t, 0.12, usage["total_cost_usd"], 1e-9)
}
