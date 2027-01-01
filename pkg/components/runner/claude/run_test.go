package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPostFinalChatReplyPostsWhenTheTurnDidNot(t *testing.T) {
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `
const { chatReplyFromClaudeLines } = require(process.argv[1]);
const { codexReplyFromLines } = require(process.argv[2]);
const { postFinalChatReply } = require(process.argv[3]);
(async () => {
  const originalWrite = process.stdout.write.bind(process.stdout);
  process.stdout.write = () => true;
  const calls = [];
  const request = async (method, path, body) => { calls.push({ method, path, body }); };
  const env = { SUPERPLANE_TASK_CHAT_ID: "chat-1" };
  const tool = (text) => ({ type: "assistant", message: { content: [{ type: "tool_use", id: "call-1", name: "mcp__superplane_global__post_message", input: { text } }] } });
  const toolResult = (is_error) => ({ type: "user", message: { content: [{ type: "tool_result", tool_use_id: "call-1", is_error }] } });
  const result = (text) => ({ type: "result", result: text });
  const same = chatReplyFromClaudeLines([tool("Done."), toolResult(false), result("Done.")]);
  const different = chatReplyFromClaudeLines([tool("Working on it."), toolResult(false), result("The build passed.")]);
  const failed = chatReplyFromClaudeLines([tool("Done."), toolResult(true), result("Done.")]);
  const none = chatReplyFromClaudeLines([result("The build passed.")]);
  const posted = await postFinalChatReply({ env, text: none.finalText, lastPostedText: none.lastPostedText, request });
  const skipped = await postFinalChatReply({ env, text: same.finalText, lastPostedText: same.lastPostedText, request });
  const both = await postFinalChatReply({ env, text: different.finalText, lastPostedText: different.lastPostedText, request });
  const item = { id: "call-1", type: "mcp_tool_call", server: "superplane_global", tool: "post_message" };
  const codex = (status) => codexReplyFromLines([
    { type: "item.started", item: { ...item, arguments: { text: "Done." } } },
    { type: "item.completed", item: { ...item, status } },
  ], "Done.");
  originalWrite(JSON.stringify({ same, different, failed, none, posted, skipped, both, codex: codex("completed"), codexFailed: codex("failed"), calls }));
})().catch((err) => { console.error(err); process.exit(1); });
`, script, filepath.Join(filepath.Dir(script), "..", "codex", "run.js"), filepath.Join(filepath.Dir(script), "..", "task_chat_final_reply.js"))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var got struct {
		Same struct {
			ShouldPost bool `json:"shouldPost"`
		} `json:"same"`
		Different struct {
			ShouldPost bool `json:"shouldPost"`
		} `json:"different"`
		Failed struct {
			ShouldPost bool `json:"shouldPost"`
		} `json:"failed"`
		None struct {
			ShouldPost bool `json:"shouldPost"`
		} `json:"none"`
		Posted  bool `json:"posted"`
		Skipped bool `json:"skipped"`
		Both    bool `json:"both"`
		Codex   struct {
			ShouldPost     bool   `json:"shouldPost"`
			LastPostedText string `json:"lastPostedText"`
		} `json:"codex"`
		CodexFailed struct {
			ShouldPost bool `json:"shouldPost"`
		} `json:"codexFailed"`
		Calls []struct {
			Body struct {
				Text string `json:"text"`
			} `json:"body"`
		} `json:"calls"`
	}
	require.NoError(t, json.Unmarshal(out, &got))
	assert.False(t, got.Same.ShouldPost)
	assert.True(t, got.Different.ShouldPost)
	assert.True(t, got.Failed.ShouldPost)
	assert.True(t, got.None.ShouldPost)
	assert.True(t, got.Posted)
	assert.False(t, got.Skipped)
	assert.True(t, got.Both)
	assert.False(t, got.Codex.ShouldPost)
	assert.Equal(t, "Done.", got.Codex.LastPostedText)
	assert.True(t, got.CodexFailed.ShouldPost)
	require.Len(t, got.Calls, 2)
	assert.Equal(t, "The build passed.", got.Calls[0].Body.Text)
	assert.Equal(t, "The build passed.", got.Calls[1].Body.Text)
}

func TestPostClaudeFinalReplyRedactsSecrets(t *testing.T) {
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `
const { postClaudeFinalReply } = require(process.argv[1]);
(async () => {
  const calls = [];
  const request = async (method, path, body) => { calls.push(body); };
  const env = { SUPERPLANE_TASK_CHAT_ID: "chat-1" };
  const posted = await postClaudeFinalReply({
    env,
    text: "the key is sk-abcdefghijklmnop",
    request,
  });
  process.stdout.write(JSON.stringify({ posted, calls }));
})().catch((err) => { console.error(err); process.exit(1); });
`, script)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var got struct {
		Posted bool `json:"posted"`
		Calls  []struct {
			Text string `json:"text"`
		} `json:"calls"`
	}
	require.NoError(t, json.Unmarshal(out, &got))
	assert.True(t, got.Posted)
	require.Len(t, got.Calls, 1)
	assert.NotContains(t, got.Calls[0].Text, "sk-abcdefghijklmnop")
	assert.Contains(t, got.Calls[0].Text, "[REDACTED]")
}

func TestReviewPromptRestrictsClaudeTools(t *testing.T) {
	env := map[string]string{"SUPERPLANE_REVIEW_PROMPT": "1", "SUPERPLANE_RUNNER_TOKEN": "mock"}
	tools := allowedClaudeToolsFromScript(t, env)
	assert.Equal(t, "mcp__superplane_global", tools)
	assert.Equal(t, "default", claudePermissionModeFromScript(t, env))
}

func TestClaudePassesExplicitEffortToTheCLI(t *testing.T) {
	for _, level := range []string{"low", "MEDIUM", "high", "xhigh", "max"} {
		t.Run(level, func(t *testing.T) {
			run := runClaudeWithFakeCLI(t, level)
			expected := strings.ToLower(level)
			assert.Equal(t, &expected, run.effort)
		})
	}
	for _, level := range []string{"", "default"} {
		run := runClaudeWithFakeCLI(t, level)
		assert.Nil(t, run.effort)
	}
}

func TestAllowedClaudeToolsRejectsUnknownPlanningKind(t *testing.T) {
	tools := allowedClaudeToolsFromScript(t, map[string]string{
		"SUPERPLANE_PLANNING_SESSION_ID": "session-1",
		"SUPERPLANE_RUN_TOKEN":           "token",
		"SUPERPLANE_BASE_URL":            "http://localhost:8000",
	})

	assert.Contains(t, tools, "Read")
	assert.Contains(t, tools, "Bash")
	assert.NotContains(t, tools, "mcp__superplane")
	assert.NotContains(t, tools, "mcp__superplane__propose_plan")
	assert.NotContains(t, tools, "mcp__superplane__propose_spec")
	assert.NotContains(t, tools, "mcp__superplane__propose_clarity")
	assert.NotContains(t, tools, "mcp__superplane__propose_confidence")
	assert.Contains(t, tools, "Edit")
	assert.Contains(t, tools, "Write")
	assert.NotContains(t, tools, "mcp__superplane__say")
	assert.NotContains(t, tools, "mcp__superplane__wait_for_user")
	assert.NotContains(t, tools, "mcp__superplane__ask")
}

func TestAllowedClaudeToolsAllowsAnalysisPublishTools(t *testing.T) {
	tools := allowedClaudeToolsFromScript(t, map[string]string{
		"SUPERPLANE_PLANNING_SESSION_ID":   "session-1",
		"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
		"SUPERPLANE_RUN_TOKEN":             "token",
		"SUPERPLANE_BASE_URL":              "http://localhost:8000",
	})

	assert.Contains(t, tools, "Read")
	assert.Contains(t, tools, "Bash")
	assert.NotContains(t, tools, "mcp__superplane")
	assert.NotContains(t, tools, "mcp__superplane__propose_update")
	assert.NotContains(t, tools, "mcp__superplane__inspect_attachment")
	assert.NotContains(t, tools, "mcp__superplane__suggest_owners")
	assert.NotContains(t, tools, "mcp__superplane__assign_owner")
	assert.NotContains(t, tools, "mcp__superplane_global")
	assert.NotContains(t, tools, "mcp__superplane__propose_spec")
	assert.NotContains(t, tools, "mcp__superplane__propose_clarity")
	assert.NotContains(t, tools, "mcp__superplane__propose_confidence")
	assert.NotContains(t, tools, "mcp__superplane__survey")
	assert.NotContains(t, tools, "mcp__superplane__create_task")
	assert.NotContains(t, tools, "mcp__superplane__propose_draft")
	assert.NotContains(t, tools, "Edit")
	assert.NotContains(t, tools, "Write")
}

func TestClaudeStartsOnlyTheGlobalMCPServerWithARunnerToken(t *testing.T) {
	for _, tc := range []struct {
		name  string
		env   []string
		tools string
	}{
		{name: "task run", env: []string{"SUPERPLANE_ARTIFACT_TOKEN=artifact-token", "SUPERPLANE_PUBLISH_LINKS=yes"}, tools: "Bash,Read,Edit,Write,mcp__superplane_global"},
		{name: "planning", env: []string{"SUPERPLANE_PLANNING_SESSION_ID=session-1", "SUPERPLANE_PLANNING_SESSION_KIND=work_order_analysis"}, tools: "Read,Bash,mcp__superplane_global"},
		{name: "merge confidence", env: nil, tools: "Bash,Read,Edit,Write,mcp__superplane_global"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := runClaudeWithFakeCLI(t, "", append(tc.env, "SUPERPLANE_RUNNER_TOKEN=runner-token")...)

			assert.Equal(t, tc.tools, run.allowedTools)
			assert.Equal(t, map[string]any{
				"superplane_global": map[string]any{"command": "node", "args": []any{filepath.Join(run.taskDir, "superplane_mcp", "server.js")}},
			}, run.mcpServers)
		})
	}
}

func TestClaudeStartsTheLegacyMCPServerWithoutARunnerToken(t *testing.T) {
	run := runClaudeWithFakeCLI(t, "")

	assert.Equal(t, "Bash,Read,Edit,Write", run.allowedTools)
	assert.Nil(t, run.mcpServers)
}

type claudeRun struct {
	taskDir      string
	allowedTools string
	mcpServers   map[string]any
	effort       *string
}

func runClaudeWithFakeCLI(t *testing.T, thinking string, env ...string) claudeRun {
	t.Helper()
	taskDir := t.TempDir()
	prompt := filepath.Join(taskDir, "prompt.txt")
	argsFile := filepath.Join(taskDir, "claude-args")
	configCopy := filepath.Join(taskDir, "mcp-config-copy.json")
	require.NoError(t, os.WriteFile(prompt, []byte("Do the task."), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "prompt_count"), []byte("0\n"), 0o600))
	require.NoError(t, os.WriteFile(
		filepath.Join(taskDir, "agent_message.js"),
		[]byte(`module.exports.recordAgentMessage = async () => {};`),
		0o600,
	))
	require.NoError(t, os.WriteFile(
		filepath.Join(taskDir, "claude"),
		[]byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$CLAUDE_ARGS_FILE\"\n"+
			"while [ $# -gt 0 ]; do if [ \"$1\" = \"--mcp-config\" ]; then cp \"$2\" \"$MCP_CONFIG_COPY\"; fi; shift; done\n"+
			"printf '%s\\n' '{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"result\":\"Done.\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}'\n"),
		0o700,
	))

	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command("node", script, prompt, "", thinking)
	cmd.Env = append(append(os.Environ(),
		"PATH="+taskDir+":"+os.Getenv("PATH"),
		"SUPERPLANE_TASK_DIR="+taskDir,
		"SUPERPLANE_RESULT_FILE="+filepath.Join(taskDir, "result.json"),
		"CLAUDE_ARGS_FILE="+argsFile,
		"MCP_CONFIG_COPY="+configCopy,
	), env...)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, string(output))

	rawArgs, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	args := strings.Split(strings.TrimSpace(string(rawArgs)), "\n")
	run := claudeRun{taskDir: taskDir}
	for i, arg := range args {
		if i+1 == len(args) {
			break
		}
		switch arg {
		case "--allowedTools":
			run.allowedTools = args[i+1]
		case "--effort":
			run.effort = &args[i+1]
		}
	}
	content, err := os.ReadFile(configCopy)
	if err != nil {
		return run
	}
	var config map[string]any
	require.NoError(t, json.Unmarshal(content, &config))
	run.mcpServers, _ = config["mcpServers"].(map[string]any)
	return run
}

func TestAllowedClaudeToolsUsesProposeUpdateWithoutReviewEnv(t *testing.T) {
	tools := allowedClaudeToolsFromScript(t, map[string]string{
		"SUPERPLANE_PLANNING_SESSION_ID":   "session-1",
		"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
		"SUPERPLANE_RUN_TOKEN":             "token",
		"SUPERPLANE_BASE_URL":              "http://localhost:8000",
	})
	assert.NotContains(t, tools, "mcp__superplane__propose_update")
	assert.NotContains(t, tools, "mcp__superplane__propose_spec")
}

func TestAllowedClaudeToolsIgnoresLegacyScoreEnv(t *testing.T) {
	tools := allowedClaudeToolsFromScript(t, map[string]string{
		"SUPERPLANE_PLANNING_SESSION_ID":   "session-1",
		"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
		"SUPERPLANE_PLANNING_CLARITY":      "false",
		"SUPERPLANE_PLANNING_CONFIDENCE":   "false",
		"SUPERPLANE_RUN_TOKEN":             "token",
		"SUPERPLANE_BASE_URL":              "http://localhost:8000",
	})
	assert.NotContains(t, tools, "mcp__superplane__propose_update")
	assert.NotContains(t, tools, "mcp__superplane__propose_clarity")
	assert.NotContains(t, tools, "mcp__superplane__propose_confidence")
}

func TestAllowedClaudeToolsAllowsMergeConfidenceReport(t *testing.T) {
	tools := allowedClaudeToolsFromScript(t, map[string]string{
		"SUPERPLANE_BASE_URL": "https://app.example",
	})

	assert.Contains(t, tools, "Bash")
	assert.Contains(t, tools, "Read")
	assert.NotContains(t, tools, "mcp__superplane")
	assert.NotContains(t, tools, "mcp__superplane__report_merge_check")
	assert.NotContains(t, tools, "mcp__superplane__propose_spec")
	assert.NotContains(t, tools, "mcp__superplane__upload_artifact")
}

func TestAllowedClaudeToolsIncludesWorkspaceMCPNames(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "workspace_mcp.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{"servers":[{"name":"docs","url":"https://mcp.example.com/mcp"}]}`), 0o644))
	tools := allowedClaudeToolsFromScript(t, map[string]string{
		"SUPERPLANE_PLANNING_SESSION_ID":   "session-1",
		"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
		"SUPERPLANE_WORKSPACE_MCP_CONFIG":  configPath,
	})
	assert.Contains(t, tools, "mcp__docs")
	assert.NotContains(t, tools, "mcp__superplane")
}

func TestDisallowedClaudeToolsIncludesWorkspaceMCPTools(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "workspace_mcp.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{"servers":[{"name":"docs","url":"https://mcp.example.com/mcp","disabledTools":["create_issue"]}]}`), 0o644))
	tools := disallowedClaudeToolsFromScript(t, map[string]string{
		"SUPERPLANE_WORKSPACE_MCP_CONFIG": configPath,
	})
	assert.Equal(t, "mcp__docs__create_issue", tools)
}

func TestAllowedClaudeToolsReadsWorkspaceMCPFromTaskDir(t *testing.T) {
	taskDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "workspace_mcp.json"), []byte(`{"servers":[{"name":"deepwiki","url":"https://mcp.deepwiki.com/mcp"}]}`), 0o644))
	tools := allowedClaudeToolsFromScript(t, map[string]string{
		"SUPERPLANE_PLANNING_SESSION_ID":   "session-1",
		"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
		"SUPERPLANE_TASK_DIR":              taskDir,
		"SUPERPLANE_WORKSPACE_MCP_CONFIG":  "/task/workspace_mcp.json",
	})
	assert.Contains(t, tools, "mcp__deepwiki")
	assert.NotContains(t, tools, "mcp__superplane")
}

func TestPlanningSystemPromptUsesAnalysisCopy(t *testing.T) {
	analysis := planningSystemPromptFromScript(t, map[string]string{
		"SUPERPLANE_PLANNING_SESSION_ID":   "session-1",
		"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
	})
	assert.Contains(t, analysis, "add_artifact")
	assert.NotContains(t, analysis, "Call propose_plan")
	assert.NotContains(t, analysis, "Call propose_clarity")
	assert.NotContains(t, analysis, "Call propose_confidence")
	assert.NotContains(t, analysis, "propose_update")
	assert.Contains(t, analysis, "Use the managed refinement guidance")
	assert.Contains(t, analysis, "Do not call propose_plan, propose_spec, propose_clarity, propose_confidence, or survey")
	assert.Contains(t, analysis, "Do not paste the specification")
	assert.Contains(t, analysis, "does not publish the specification or the scores")
	assert.NotContains(t, analysis, "Do not leave a written plan unpublished")
	assert.NotContains(t, analysis, "Call propose_spec when the task prompt says")
	assert.Contains(t, analysis, "get_artifact")
	assert.Contains(t, analysis, "Do not curl a signed URL")
	assert.Contains(t, analysis, "Do not use OCR")
	assert.Contains(t, analysis, "Do not name files")
	assert.NotContains(t, analysis, "Do not add an Open questions section")
	assert.NotContains(t, analysis, "how suitable the work is for an agent")
	assert.NotContains(t, analysis, "check copy")
	assert.NotContains(t, analysis, "## Workflow")
	assert.NotContains(t, analysis, "Why not start")
	assert.NotContains(t, analysis, "you must ask")
	assert.NotContains(t, analysis, "## Executive summary")
	assert.NotContains(t, analysis, "## Files and seams")
	assert.NotContains(t, analysis, "Key architecture decisions")

	unknown := planningSystemPromptFromScript(t, map[string]string{
		"SUPERPLANE_PLANNING_SESSION_ID": "session-1",
	})
	assert.Empty(t, unknown)
}

func TestPlanningSystemPromptKeepsProtocolAtSystemPriority(t *testing.T) {
	protocol, err := os.ReadFile(filepath.Join("..", "analysis_protocol_review.md"))
	require.NoError(t, err)

	analysis := planningSystemPromptFromScriptWithPrompt(t, map[string]string{
		"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
	}, string(protocol)+"\n\nTask:\nFix retries.")
	assert.Contains(t, analysis, "Call mcp__superplane_global__list_members.")
	assert.Contains(t, analysis, "call mcp__superplane_global__add_checks")
	assert.NotContains(t, analysis, "Call list_members.")
	assert.NotContains(t, analysis, "Fix retries.")
}

func TestAllowedClaudeToolsAllowsFullAccessOutsidePlanning(t *testing.T) {
	tools := allowedClaudeToolsFromScript(t, map[string]string{})
	assert.Equal(t, "Bash,Read,Edit,Write", tools)
}

func TestAllowedClaudeToolsAddsPublishLinkWithoutScreenshotTools(t *testing.T) {
	tools := allowedClaudeToolsFromScript(t, map[string]string{
		"SUPERPLANE_ARTIFACT_TOKEN": "artifact-token",
		"SUPERPLANE_PUBLISH_LINKS":  "yes",
	})

	assert.Equal(t, "Bash,Read,Edit,Write", tools)
	assert.NotContains(t, tools, "mcp__superplane__publish_link")
	assert.NotContains(t, tools, "mcp__superplane__upload_artifact")
	assert.NotContains(t, tools, "mcp__superplane__inspect_screenshot")
}

func TestAllowedClaudeToolsAddsArtifactToolsOutsidePlanning(t *testing.T) {
	tools := allowedClaudeToolsFromScript(t, map[string]string{
		"SUPERPLANE_ARTIFACT_TOKEN": "artifact-token",
	})

	assert.Equal(t, "Bash,Read,Edit,Write", tools)
	assert.NotContains(t, tools, "mcp__superplane__inspect_screenshot")
	assert.NotContains(t, tools, "mcp__superplane__upload_artifact")
	assert.NotContains(t, tools, "mcp__superplane__report_visual_evidence_unavailable")
	assert.NotContains(t, tools, "mcp__superplane__propose_spec")
}

func TestFormatStreamJsonLinesRedactsSecretsAndSummarizesImages(t *testing.T) {
	token := "z7!"
	t.Setenv("FIGMA_ACCESS", token)
	t.Setenv("SUPERPLANE_SECRET_ENV_NAMES", `["FIGMA_ACCESS"]`)
	image := strings.Repeat("a", 2048)
	output := runClaudeFormatter(t, []string{
		fmt.Sprintf(`{"type":"assistant","message":{"content":[{"type":"text","text":%q},{"type":"thinking","thinking":%q},{"type":"tool_use","id":"toolu_a","name":"Bash","input":{"command":%q}}]}}`, token, token, "git remote set-url origin https://x-access-token:"+token+"@github.com/acme/app.git"),
		fmt.Sprintf(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_a","content":[{"type":"image","data":%q,"mimeType":"image/png"},{"type":"text","text":%q}]}]}}`, image, token),
	})

	assert.NotContains(t, output, token)
	assert.NotContains(t, output, image)
	assert.NotContains(t, output, "x-access-token:")
	assert.Contains(t, output, "[REDACTED]")
	assert.Contains(t, output, "[image: image/png; content omitted from logs]")
}

func TestClaudePermissionModeUsesDefaultModeForAnalysisSession(t *testing.T) {
	// Planning sessions must use "default" (not "plan"): plan mode blocks the
	// planning MCP tools. Read-only is enforced
	// by allowedClaudeTools dropping Edit/Write instead.
	assert.Equal(t, "default", claudePermissionModeFromScript(t, map[string]string{
		"SUPERPLANE_PLANNING_SESSION_ID":   "session-1",
		"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
	}))
	assert.Equal(t, "acceptEdits", claudePermissionModeFromScript(t, map[string]string{
		"SUPERPLANE_PLANNING_SESSION_ID": "session-1",
	}))
	assert.Equal(t, "acceptEdits", claudePermissionModeFromScript(t, map[string]string{
		"SUPERPLANE_RUN_TOKEN": "token",
		"SUPERPLANE_BASE_URL":  "http://localhost:8000",
	}))
	assert.Equal(t, "acceptEdits", claudePermissionModeFromScript(t, map[string]string{}))
}

func TestClaudeContinuationUsesExactSession(t *testing.T) {
	assert.Empty(t, claudeContinuationArgsFromScript(t, 0, ""))
	assert.Equal(t, []string{"--resume", "session-123"}, claudeContinuationArgsFromScript(t, 1, "session-123"))
	assert.Equal(t, []string{"--resume", "session-123"}, claudeContinuationArgsFromScript(t, 4, "session-123"))
}

func TestClaudePlanningFollowUpDoesNotResume(t *testing.T) {
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command(
		"node",
		"-e",
		`const { claudeContinuationArgs } = require(process.argv[1]); process.stdout.write(JSON.stringify(claudeContinuationArgs(4, "session-123", {SUPERPLANE_PLANNING_SESSION_KIND:"work_order_analysis",SUPERPLANE_ANALYSIS_REWIND:"yes"})));`,
		script,
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var args []string
	require.NoError(t, json.Unmarshal(out, &args))
	assert.Empty(t, args)
}

func TestClaudePlanningPromptStepsStillResume(t *testing.T) {
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command(
		"node",
		"-e",
		`const { claudeContinuationArgs } = require(process.argv[1]); process.stdout.write(JSON.stringify(claudeContinuationArgs(2, "session-123", {SUPERPLANE_PLANNING_SESSION_KIND:"work_order_analysis"})));`,
		script,
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var args []string
	require.NoError(t, json.Unmarshal(out, &args))
	assert.Equal(t, []string{"--resume", "session-123"}, args)
}

func TestClaudeContinuationRejectsMissingSession(t *testing.T) {
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `require(process.argv[1]).claudeContinuationArgs(1, "")`, script)
	out, err := cmd.CombinedOutput()
	require.Error(t, err)
	assert.Contains(t, string(out), "Claude session ID is missing")
}

func TestClaudeSessionIDFromInitEvent(t *testing.T) {
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command(
		"node",
		"-e",
		`const { claudeSessionIDFromEvent } = require(process.argv[1]); process.stdout.write(claudeSessionIDFromEvent({type:"system", subtype:"init", session_id:"session-123"}));`,
		script,
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Equal(t, "session-123", string(out))
}

func TestClaudeAnalysisRunRecordsTheAgentMessage(t *testing.T) {
	taskDir := t.TempDir()
	prompt := filepath.Join(taskDir, "prompt.txt")
	result := filepath.Join(taskDir, "result.json")
	recorded := filepath.Join(taskDir, "recorded-agent-message")
	require.NoError(t, os.WriteFile(prompt, []byte("Analyze the task."), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "prompt_count"), []byte("0\n"), 0o600))
	require.NoError(t, os.WriteFile(
		filepath.Join(taskDir, "agent_message.js"),
		[]byte(`const fs = require("fs"); module.exports.recordAgentMessage = async (text) => fs.writeFileSync(process.env.RECORDED_AGENT_MESSAGE, text);`),
		0o600,
	))
	fakeClaude := filepath.Join(taskDir, "claude")
	require.NoError(t, os.WriteFile(
		fakeClaude,
		[]byte("#!/bin/sh\nprintf '%s\\n' '{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"result\":\"The plan is ready.\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}'\n"),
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
	)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, string(output))

	_, err = os.Stat(recorded)
	assert.ErrorIs(t, err, os.ErrNotExist)
	_, err = os.Stat(result)
	require.NoError(t, err)
}

func TestClaudeAnalysisRunRecordsAgentMessageFromFailedTurn(t *testing.T) {
	taskDir := t.TempDir()
	prompt := filepath.Join(taskDir, "prompt.txt")
	result := filepath.Join(taskDir, "result.json")
	recorded := filepath.Join(taskDir, "recorded-agent-message")
	require.NoError(t, os.WriteFile(prompt, []byte("Analyze the task."), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "prompt_count"), []byte("0\n"), 0o600))
	require.NoError(t, os.WriteFile(
		filepath.Join(taskDir, "agent_message.js"),
		[]byte(`const fs = require("fs"); module.exports.recordAgentMessage = async (text) => fs.writeFileSync(process.env.RECORDED_AGENT_MESSAGE, text);`),
		0o600,
	))
	fakeClaude := filepath.Join(taskDir, "claude")
	require.NoError(t, os.WriteFile(
		fakeClaude,
		[]byte("#!/bin/sh\nprintf '%s\\n' '{\"type\":\"result\",\"subtype\":\"error\",\"is_error\":true,\"result\":\"I found useful context before the tool failed.\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}'\n"),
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
	)
	output, err := cmd.CombinedOutput()
	require.Error(t, err, string(output))

	_, err = os.Stat(recorded)
	assert.ErrorIs(t, err, os.ErrNotExist)
	_, err = os.Stat(result)
	require.NoError(t, err)
}

func TestFormatStreamJsonLinesEmitsToolRecords(t *testing.T) {
	output := runClaudeFormatter(t, []string{
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"git status"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"On branch main"}]}}`,
	})

	assert.NotContains(t, output, "-> [Bash]")
	records := liveLogRecords(t, output)
	require.GreaterOrEqual(t, len(records), 2)
	assert.Equal(t, "tool_start", records[0]["type"])
	assert.Equal(t, "bash", records[0]["kind"])
	assert.Equal(t, "git status", records[0]["text"])
	assert.Equal(t, float64(1), records[0]["turn"])
	assert.NotEmpty(t, records[0]["id"])
	assert.Contains(t, output, "On branch main")
	assert.Contains(t, output, `"type":"turn"`)
	end := records[len(records)-1]
	assert.Equal(t, "tool_end", end["type"])
	assert.Equal(t, "passed", end["status"])
}

func TestFormatStreamJsonLinesMatchesToolUseID(t *testing.T) {
	output := runClaudeFormatter(t, []string{
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_a","name":"Read","input":{"file_path":"a.go"}},{"type":"tool_use","id":"toolu_b","name":"Bash","input":{"command":"git status"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_b","is_error":true,"content":"boom"},{"type":"tool_result","tool_use_id":"toolu_a","content":"package a"}]}}`,
	})

	records := liveLogRecords(t, output)
	require.Len(t, records, 4)
	assert.Equal(t, "tool_start", records[0]["type"])
	assert.Equal(t, "bash", records[0]["kind"])
	assert.Equal(t, "tool_end", records[1]["type"])
	assert.Equal(t, "bash", records[1]["kind"])
	assert.Equal(t, "failed", records[1]["status"])
	assert.Equal(t, "read", records[2]["kind"])
	assert.Equal(t, "tool_end", records[3]["type"])
	assert.Equal(t, "read", records[3]["kind"])
	assert.Equal(t, "passed", records[3]["status"])
	assert.Regexp(t, `(?s)"kind":"bash".*boom.*"type":"tool_end".*"kind":"read".*package a`, output)
	assert.Equal(t, float64(1), records[0]["turn"])
	assert.Equal(t, float64(1), records[1]["turn"])
}

func TestFormatStreamJsonLinesEmitsThinkingAndStartsToolsBeforeResults(t *testing.T) {
	output := runClaudeFormatterWithActivity(t, []string{
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"message-1"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"thinking"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Inspect the repository."}}}`,
		`{"type":"stream_event","event":{"type":"content_block_stop","index":0}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tool-a","name":"Bash","input":{}}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"command\":\"printf ok\"}"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_stop","index":1}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tool-a","content":"ok"}]}}`,
	})

	records := activityRecords(t, output)
	require.NotEmpty(t, records)
	assert.Equal(t, "activity_start", records[0]["type"])
	assert.Equal(t, "reasoning", records[1]["channel"])
	toolStart := typedActivityRecord(t, records, "activity_tool_start")
	assert.Equal(t, "tool-a", toolStart["id"])
	var input map[string]any
	for _, record := range records {
		if record["type"] == "tool_input_delta" && record["complete"] == true {
			input = record
			break
		}
	}
	require.NotNil(t, input)
	assert.Equal(t, "printf ok", input["input"])
	assert.NotContains(t, input, "partial_json")
	inputRecords := []map[string]any{}
	for _, record := range records {
		if record["type"] == "tool_input_delta" {
			inputRecords = append(inputRecords, record)
		}
	}
	assert.Len(t, inputRecords, 1)
	toolEnd := typedActivityRecord(t, records, "activity_tool_end")
	assert.Equal(t, "passed", toolEnd["status"])
}

func TestFormatStreamJsonLinesPreservesBufferedToolInputWhenStreamEnds(t *testing.T) {
	output := runClaudeFormatterWithActivity(t, []string{
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"message-1"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"tool-a","name":"Bash","input":{}}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"command\":\"git status\"}"}}}`,
	})

	input := typedActivityRecord(t, activityRecords(t, output), "tool_input_delta")
	assert.Equal(t, "git status", input["input"])
	assert.Equal(t, true, input["complete"])
}

func TestFormatStreamJsonLinesReportsMalformedPartialToolInput(t *testing.T) {
	output := runClaudeFormatterWithActivity(t, []string{
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"message-1"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"tool-a","name":"Bash","input":{}}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{broken"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_stop","index":0}}`,
	})

	notice := typedActivityRecord(t, activityRecords(t, output), "activity_notice")
	assert.Equal(t, "malformed_tool_input", notice["code"])
}

func TestFormatStreamJsonLinesEmitsTurnUsageAndStampsTools(t *testing.T) {
	output := runClaudeFormatter(t, []string{
		`{"type":"assistant","message":{"usage":{"input_tokens":100,"output_tokens":20},"content":[{"type":"text","text":"I will generate protobufs."},{"type":"tool_use","id":"toolu_a","name":"Bash","input":{"command":"make pb.gen"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_a","content":"ok"}]}}`,
		`{"type":"assistant","message":{"usage":{"input_tokens":80,"output_tokens":10},"content":[{"type":"text","text":"done"}]}}`,
		`{"type":"result","usage":{"input_tokens":180,"output_tokens":30},"num_turns":2}`,
	})

	turns := typedLiveLogRecords(t, output, "turn")
	require.Len(t, turns, 2)
	assert.Equal(t, float64(1), turns[0]["turn"])
	usage, ok := turns[0]["usage"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, float64(100), usage["input_tokens"])
	assert.Equal(t, float64(20), usage["output_tokens"])
	assert.Equal(t, "I will generate protobufs.", turns[0]["message"])
	assert.Equal(t, float64(2), turns[1]["turn"])
	assert.Equal(t, "done", turns[1]["message"])

	tools := liveLogRecords(t, output)
	require.GreaterOrEqual(t, len(tools), 2)
	assert.Equal(t, float64(1), tools[0]["turn"])
	assert.Equal(t, "make pb.gen", tools[0]["text"])
}

func TestFormatStreamJsonLinesReadsOutputFromMessageDelta(t *testing.T) {
	output := runClaudeFormatter(t, []string{
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"msg_a","usage":{"input_tokens":1,"output_tokens":1,"cache_read_input_tokens":1448,"cache_creation_input_tokens":815}}}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"text","text":""}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Checking the docs."}}}`,
		`{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":47}}}`,
		`{"type":"assistant","message":{"id":"msg_a","usage":{"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":1448,"cache_creation_input_tokens":815},"content":[{"type":"text","text":"Checking the docs."},{"type":"tool_use","id":"toolu_a","name":"Bash","input":{"command":"cat AGENTS.md"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_a","content":"ok"}]}}`,
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"msg_b","usage":{"input_tokens":2,"output_tokens":1,"cache_read_input_tokens":20409,"cache_creation_input_tokens":2663}}}}`,
		`{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":80}}}`,
		`{"type":"assistant","message":{"id":"msg_b","usage":{"input_tokens":2,"output_tokens":1,"cache_read_input_tokens":20409,"cache_creation_input_tokens":2663},"content":[{"type":"text","text":"Here is the answer."}]}}`,
		`{"type":"result","usage":{"input_tokens":3,"output_tokens":127,"cache_read_input_tokens":21857,"cache_creation_input_tokens":3478},"num_turns":2}`,
	})

	turns := typedLiveLogRecords(t, output, "turn")
	first := lastTurnRecord(t, turns, 1)
	second := lastTurnRecord(t, turns, 2)
	assert.Equal(t, float64(47), first["output_tokens"])
	assert.Equal(t, float64(1), first["input_tokens"])
	assert.Equal(t, float64(1448), first["cache_read_input_tokens"])
	assert.Equal(t, float64(80), second["output_tokens"])
	assert.Equal(t, float64(2), second["input_tokens"])
	assert.Equal(t, float64(20409), second["cache_read_input_tokens"])
	assert.NotContains(t, output, `"turn":3`)
	assert.Equal(t, "Checking the docs.", latestTurnMessage(t, turns, 1))
	assert.Equal(t, "Here is the answer.", latestTurnMessage(t, turns, 2))

	tools := liveLogRecords(t, output)
	require.GreaterOrEqual(t, len(tools), 1)
	assert.Equal(t, float64(1), tools[0]["turn"])
	assert.Equal(t, "cat AGENTS.md", tools[0]["text"])
}

func TestFormatStreamJsonLinesUpdatesUsageForTheSameMessageID(t *testing.T) {
	output := runClaudeFormatter(t, []string{
		`{"type":"assistant","message":{"id":"msg_1","usage":{"input_tokens":2,"output_tokens":1,"cache_read_input_tokens":20409},"content":[{"type":"text","text":"partial"}]}}`,
		`{"type":"assistant","message":{"id":"msg_1","usage":{"input_tokens":2,"output_tokens":2000,"cache_read_input_tokens":20409},"content":[{"type":"text","text":"full answer"}]}}`,
	})

	turns := typedLiveLogRecords(t, output, "turn")
	require.Len(t, turns, 2)
	assert.Equal(t, float64(1), turns[0]["turn"])
	assert.Equal(t, float64(1), turns[1]["turn"])
	usage, ok := turns[1]["usage"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, float64(2000), usage["output_tokens"])
	assert.Equal(t, float64(2), usage["input_tokens"])
	assert.Equal(t, "full answer", turns[1]["message"])
	assert.NotContains(t, output, `"turn":2`)
}

func TestFormatStreamJsonLinesAppliesBilledOutputGapToLastTurn(t *testing.T) {
	output := runClaudeFormatter(t, []string{
		`{"type":"assistant","message":{"usage":{"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":1448},"content":[{"type":"tool_use","id":"toolu_a","name":"Bash","input":{"command":"git status"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_a","content":"ok"}]}}`,
		`{"type":"assistant","message":{"usage":{"input_tokens":2,"output_tokens":1,"cache_read_input_tokens":20409},"content":[{"type":"text","text":"done"}]}}`,
		`{"type":"result","usage":{"input_tokens":13,"output_tokens":2057,"cache_read_input_tokens":71247},"num_turns":2}`,
	})

	turns := typedLiveLogRecords(t, output, "turn")
	require.GreaterOrEqual(t, len(turns), 3)
	last := turns[len(turns)-1]
	assert.Equal(t, float64(2), last["turn"])
	usage, ok := last["usage"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, float64(2055), usage["output_tokens"])
	assert.Equal(t, float64(2), usage["input_tokens"])
}

func TestFormatStreamJsonLinesSkipsDuplicateAssistantUsage(t *testing.T) {
	output := runClaudeFormatter(t, []string{
		`{"type":"assistant","message":{"usage":{"input_tokens":2,"output_tokens":5,"cache_read_input_tokens":1448},"content":[{"type":"text","text":"partial"}]}}`,
		`{"type":"assistant","message":{"usage":{"input_tokens":2,"output_tokens":5,"cache_read_input_tokens":1448},"content":[{"type":"text","text":"partial"}]}}`,
		`{"type":"assistant","message":{"usage":{"input_tokens":2,"output_tokens":21,"cache_read_input_tokens":5394},"content":[{"type":"tool_use","id":"toolu_a","name":"Bash","input":{"command":"git status"}}]}}`,
		`{"type":"result","usage":{"input_tokens":100,"output_tokens":14190,"cache_read_input_tokens":1505585},"total_cost_usd":0.88,"num_turns":2}`,
	})

	turns := typedLiveLogRecords(t, output, "turn")
	require.Len(t, turns, 3)
	assert.Equal(t, float64(1), turns[0]["turn"])
	assert.Equal(t, float64(2), turns[1]["turn"])
	assert.Equal(t, float64(2), turns[2]["turn"])
	usage, ok := turns[1]["usage"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, float64(21), usage["output_tokens"])
	billed, ok := turns[2]["usage"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, float64(14185), billed["output_tokens"])
	assert.NotContains(t, output, `"turn":3`)
}

// Claude Code's own "result" event is the authoritative verdict for a turn.
// Headless (`-p`) mode exits 0 even when that event reports is_error: an
// invalid API key still produces a "completed" turn, just one that says it
// failed. run.js must surface that failure instead of trusting the exit code
// alone, otherwise a failed analysis looks like a pass everywhere downstream.
func TestFormatStreamJsonLinesReportsFailedResult(t *testing.T) {
	failed := formatStreamJSONLinesFailed(t, []string{
		`{"type":"system","subtype":"init","model":"claude-opus-4"}`,
		`{"type":"result","is_error":true,"num_turns":1,"total_cost_usd":0,"duration_ms":185600,"result":"Failed to authenticate. API Error: 401 API key is invalid."}`,
	})
	assert.True(t, failed)
}

func TestFormatStreamJsonLinesReportsPassedResult(t *testing.T) {
	failed := formatStreamJSONLinesFailed(t, []string{
		`{"type":"system","subtype":"init","model":"claude-opus-4"}`,
		`{"type":"result","is_error":false,"num_turns":1,"total_cost_usd":0.01,"duration_ms":1200,"result":"Done."}`,
	})
	assert.False(t, failed)
}

func TestFormatStreamJsonLinesWithNoResultEventIsNotFailed(t *testing.T) {
	failed := formatStreamJSONLinesFailed(t, []string{
		`{"type":"assistant","message":{"content":[{"type":"text","text":"hi"}]}}`,
	})
	assert.False(t, failed)
}

func TestClaudeModelCallOutcomesMapsRetriesAndProviderFailures(t *testing.T) {
	stamp := time.Now().UTC().Truncate(time.Millisecond).Format(time.RFC3339Nano)
	assert.Equal(t, []any{
		map[string]any{"model": "claude-sonnet-4-6", "outcome": "attempt_1", "occurredAt": stamp},
	}, claudeModelCallOutcomesFromScript(t, map[string]any{
		"failed": false, "apiRetryCount": 0, "model": "claude-sonnet-4-6", "occurredAt": stamp,
	}))
	assert.Equal(t, []any{
		map[string]any{"model": "claude-sonnet-4-6", "outcome": "attempt_3", "occurredAt": stamp},
	}, claudeModelCallOutcomesFromScript(t, map[string]any{
		"failed": false, "apiRetryCount": 2, "model": "claude-sonnet-4-6", "occurredAt": stamp,
	}))
	assert.Equal(t, []any{
		map[string]any{"model": "claude-sonnet-4-6", "outcome": "error", "occurredAt": stamp},
	}, claudeModelCallOutcomesFromScript(t, map[string]any{
		"failed": true, "sawRateLimit": true, "model": "claude-sonnet-4-6", "occurredAt": stamp,
	}))
	assert.Empty(t, claudeModelCallOutcomesFromScript(t, map[string]any{
		"failed":     true,
		"errorText":  "Failed to authenticate. API Error: 401 API key is invalid.",
		"model":      "claude-sonnet-4-6",
		"occurredAt": stamp,
	}))
}

func TestClaudeResultRecordsOneOutcomePerAssistantCall(t *testing.T) {
	payload := claudeResultFromStream(t, []string{
		`{"type":"system","subtype":"init","model":"claude-sonnet-4-6"}`,
		`{"type":"assistant","message":{"id":"msg_a","content":[{"type":"text","text":"one"}]}}`,
		`{"type":"system","subtype":"api_retry","attempt":1,"max_retries":3}`,
		`{"type":"assistant","message":{"id":"msg_b","content":[{"type":"text","text":"two"}]}}`,
		`{"type":"result","is_error":false,"result":"done"}`,
	}, "claude-sonnet-4-6")
	assert.Equal(t, []map[string]string{
		{"model": "claude-sonnet-4-6", "outcome": "attempt_1"},
		{"model": "claude-sonnet-4-6", "outcome": "attempt_2"},
	}, modelCallOutcomePairs(t, payload["modelCallOutcomes"]))
}

func TestClaudeResultSkipsDuplicateAssistantMessageIDs(t *testing.T) {
	payload := claudeResultFromStream(t, []string{
		`{"type":"assistant","message":{"id":"msg_1","content":[{"type":"text","text":"partial"}]}}`,
		`{"type":"assistant","message":{"id":"msg_1","content":[{"type":"text","text":"full"}]}}`,
		`{"type":"result","is_error":false,"result":"done"}`,
	}, "claude-sonnet-4-6")
	assert.Equal(t, []map[string]string{
		{"model": "claude-sonnet-4-6", "outcome": "attempt_1"},
	}, modelCallOutcomePairs(t, payload["modelCallOutcomes"]))
}

func claudeResultFromStream(t *testing.T, lines []string, model string) map[string]any {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(lines)
	require.NoError(t, err)
	cmd := exec.Command(
		"node",
		"-e",
		`const { formatStreamJsonLines } = require(process.argv[1]);
const result = formatStreamJsonLines(JSON.parse(process.argv[2]), { model: process.argv[3] });
process.stderr.write(JSON.stringify(result.result || {}));`,
		script,
		string(payload),
		model,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	require.NoError(t, cmd.Run(), stdout.String())
	var parsed map[string]any
	require.NoError(t, json.Unmarshal(stderr.Bytes(), &parsed), stderr.String())
	return parsed
}

func modelCallOutcomePairs(t *testing.T, raw any) []map[string]string {
	t.Helper()
	rows, ok := raw.([]any)
	require.True(t, ok)
	out := make([]map[string]string, 0, len(rows))
	for _, item := range rows {
		row, ok := item.(map[string]any)
		require.True(t, ok)
		occurredAt, _ := row["occurredAt"].(string)
		require.NotEmpty(t, occurredAt)
		_, err := time.Parse(time.RFC3339Nano, occurredAt)
		require.NoError(t, err)
		out = append(out, map[string]string{
			"model":   fmt.Sprint(row["model"]),
			"outcome": fmt.Sprint(row["outcome"]),
		})
	}
	return out
}

func claudeModelCallOutcomesFromScript(t *testing.T, input map[string]any) []any {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(input)
	require.NoError(t, err)
	cmd := exec.Command(
		"node",
		"-e",
		`const { claudeModelCallOutcomes } = require(process.argv[1]); process.stdout.write(JSON.stringify(claudeModelCallOutcomes(JSON.parse(process.argv[2]))));`,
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

func claudePermissionModeFromScript(t *testing.T, env map[string]string) string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(env)
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { claudePermissionMode } = require(process.argv[1]); process.stdout.write(claudePermissionMode(JSON.parse(process.argv[2])));`, script, string(payload))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}

func claudeContinuationArgsFromScript(t *testing.T, promptCount int, sessionID string) []string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command(
		"node",
		"-e",
		`const { claudeContinuationArgs } = require(process.argv[1]); process.stdout.write(JSON.stringify(claudeContinuationArgs(Number(process.argv[2]), process.argv[3])));`,
		script,
		fmt.Sprint(promptCount),
		sessionID,
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var args []string
	require.NoError(t, json.Unmarshal(out, &args))
	return args
}

func planningSystemPromptFromScript(t *testing.T, env map[string]string) string {
	return planningSystemPromptFromScriptWithPrompt(t, env, "")
}

func planningSystemPromptFromScriptWithPrompt(t *testing.T, env map[string]string, prompt string) string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(env)
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { planningSystemPrompt } = require(process.argv[1]); process.stdout.write(planningSystemPrompt(JSON.parse(process.argv[2]), process.argv[3]));`, script, string(payload), prompt)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}

func allowedClaudeToolsFromScript(t *testing.T, env map[string]string) string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(env)
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { allowedClaudeTools } = require(process.argv[1]); process.stdout.write(allowedClaudeTools(JSON.parse(process.argv[2])));`, script, string(payload))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}

func disallowedClaudeToolsFromScript(t *testing.T, env map[string]string) string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(env)
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { disallowedClaudeTools } = require(process.argv[1]); process.stdout.write(disallowedClaudeTools(JSON.parse(process.argv[2])));`, script, string(payload))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}

func runClaudeFormatter(t *testing.T, lines []string) string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(lines)
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { formatStreamJsonLines } = require(process.argv[1]); formatStreamJsonLines(JSON.parse(process.argv[2]));`, script, string(payload))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}

func runClaudeFormatterWithActivity(t *testing.T, lines []string) string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(lines)
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { formatStreamJsonLines } = require(process.argv[1]); formatStreamJsonLines(JSON.parse(process.argv[2]));`, script, string(payload))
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

func typedActivityRecord(t *testing.T, records []map[string]any, recordType string) map[string]any {
	t.Helper()
	for _, record := range records {
		if record["type"] == recordType {
			return record
		}
	}
	require.FailNow(t, "activity record not found", recordType)
	return nil
}

// formatStreamJSONLinesFailed runs the formatter and reports the "failed"
// verdict it returns, without mixing it into the formatted log text. The
// script writes it to stderr, on its own, so the test does not have to parse
// it out of the log lines formatStreamJsonLines prints to stdout.
func formatStreamJSONLinesFailed(t *testing.T, lines []string) bool {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(lines)
	require.NoError(t, err)
	cmd := exec.Command(
		"node",
		"-e",
		`const { formatStreamJsonLines } = require(process.argv[1]);
const result = formatStreamJsonLines(JSON.parse(process.argv[2]));
process.stderr.write(JSON.stringify(result));`,
		script,
		string(payload),
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	require.NoError(t, cmd.Run(), stdout.String())

	var result struct {
		Failed bool `json:"failed"`
	}
	require.NoError(t, json.Unmarshal(stderr.Bytes(), &result), stderr.String())
	return result.Failed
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

func typedLiveLogRecords(t *testing.T, output string, recordType string) []map[string]any {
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
		if rec["type"] == recordType {
			records = append(records, rec)
		}
	}
	return records
}

func lastTurnRecord(t *testing.T, turns []map[string]any, turn float64) map[string]any {
	t.Helper()
	var usage map[string]any
	for _, rec := range turns {
		if rec["turn"] != turn {
			continue
		}
		next, ok := rec["usage"].(map[string]any)
		require.True(t, ok)
		usage = next
	}
	require.NotNil(t, usage, "missing usage for turn %v", turn)
	return usage
}

func latestTurnMessage(t *testing.T, turns []map[string]any, turn float64) string {
	t.Helper()
	message := ""
	found := false
	for _, rec := range turns {
		if rec["turn"] != turn {
			continue
		}
		found = true
		if text, ok := rec["message"].(string); ok && text != "" {
			message = text
		}
	}
	require.True(t, found, "missing turn %v", turn)
	return message
}

func TestFormatStreamJsonLinesReportsBilledCostWithoutNewTokens(t *testing.T) {
	output := runClaudeFormatter(t, []string{
		`{"type":"assistant","message":{"usage":{"input_tokens":100,"output_tokens":20},"content":[{"type":"text","text":"done"}]}}`,
		`{"type":"result","usage":{"input_tokens":100,"output_tokens":20},"total_cost_usd":0.88,"num_turns":1}`,
		`{"type":"result","usage":{"input_tokens":100,"output_tokens":20},"total_cost_usd":0.88,"num_turns":1}`,
	})

	turns := typedLiveLogRecords(t, output, "turn")
	last := turns[len(turns)-1]
	usage, ok := last["usage"].(map[string]any)
	require.True(t, ok)
	require.Contains(t, usage, "total_cost_usd")
	assert.InDelta(t, 0.88, usage["total_cost_usd"], 1e-9)
	assert.Equal(t, float64(100), usage["input_tokens"])
	assert.Equal(t, float64(20), usage["output_tokens"])
	require.Len(t, turns, 2, "the repeated result must not count cost twice")
}
