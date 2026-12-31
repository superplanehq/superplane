package openrouter

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenCodeRuntimeConfiguration(t *testing.T) {
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	command := exec.Command("node", "-e", `
const assert = require("node:assert/strict");
const run = require(process.argv[1]);
for (const version of [1, 2]) {
  const env = {
    OPENROUTER_API_KEY: "fixture",
    OPENROUTER_BASE_URL: "https://model.invalid/api/v1",
  };
  const config = run.buildOpenCodeConfig({
    env,
    models: ["openai/test"],
    version,
    planning: true,
  });
  const args = run.opencodeRunArgs({
    env,
    model: "openai/test",
    thinking: "high",
    prompt: "--literal prompt",
    sessionID: "session-fixture",
    version,
  });
  assert(args.includes("--session"));
  assert(args.includes("session-fixture"));
  if (version === 1) {
    assert(config.permission.edit === "deny");
    assert(args.includes("--variant"));
  } else {
    assert(Array.isArray(config.permissions));
    assert(
      config.permissions.some(
        (x) => x.action === "edit" && x.effect === "deny",
      ),
    );
    assert(config.providers.openrouter.settings.apiKey === "fixture");
    assert(!("permission" in config));
    assert(!("provider" in config));
    assert(args.includes("--standalone"));
    assert(args.includes("openrouter/openai/test#high"));
    assert(!args.includes("--variant"));
    assert.equal(args.at(-2), "--");
  }
}
console.log("{}");
`, script)
	output, err := command.CombinedOutput()
	require.NoError(t, err, "%s", output)
	var result map[string]any
	require.NoError(t, json.Unmarshal(output, &result))
}

func TestOpenCodeReviewRuntimeArguments(t *testing.T) {
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	command := exec.Command("node", "-e", `
const assert = require("node:assert/strict"),
  run = require(process.argv[1]);
for (const version of [1, 2]) {
  const args = run.reviewOpenCodeArgs(
    [
      "run",
      "--format",
      "json",
      "--model",
      "openrouter/openai/test",
      "--session",
      "fixture",
    ],
    version,
  );
  assert(args.includes("--session"));
  assert(args.includes("fixture"));
  if (version === 2) {
    assert(args.includes("--standalone"));
    assert(args.includes("openrouter/openai/test#high"));
    assert(!args.includes("--variant"));
  } else {
    assert(args.includes("--variant"));
    assert(args.includes("high"));
  }
}
`, script)
	output, err := command.CombinedOutput()
	require.NoError(t, err, "%s", output)
}

func TestOpenCodeRuntimeWithMockProvider(t *testing.T) {
	binary := os.Getenv("SUPERPLANE_TEST_OPENCODE_BIN")
	if binary == "" {
		var err error
		binary, err = exec.LookPath("opencode")
		if err != nil {
			t.Skip("set SUPERPLANE_TEST_OPENCODE_BIN to test OpenCode 2")
		}
		version, err := exec.Command(binary, "--version").Output()
		require.NoError(t, err)
		if !strings.HasPrefix(strings.TrimSpace(string(version)), "opencode v2.") {
			t.Skip("runtime integration check requires OpenCode 2")
		}
	}
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	command := exec.Command("node", "-e", `
const assert = require("node:assert/strict"),
  fs = require("node:fs"),
  os = require("node:os"),
  path = require("node:path"),
  http = require("node:http"),
  { spawn } = require("node:child_process");
const run = require(process.argv[1]),
  binary = process.argv[2];
const root = fs.mkdtempSync(path.join(os.tmpdir(), "opencode-runtime-"));
let calls = 0,
  session = "",
  stall = false,
  readOnly = true,
  mcpCalls = 0,
  activeChild,
  serverError;
fs.writeFileSync(path.join(root, "evidence.txt"), "A bounded test result.");
async function handleRequest(req, res) {
  if (req.url === "/mcp" && req.method !== "POST") {
    res.writeHead(405);
    res.end();
    return;
  }
  let raw = "";
  for await (const chunk of req) raw += chunk;
  const request = JSON.parse(raw);
  if (req.url === "/mcp") {
    if (request.id === undefined) {
      res.writeHead(202);
      res.end();
      return;
    }
    let result;
    if (request.method === "initialize")
      result = {
        protocolVersion: request.params.protocolVersion,
        capabilities: { tools: {} },
        serverInfo: { name: "fixture", version: "1.0.0" },
      };
    else if (request.method === "tools/list")
      result = {
        tools: ["lookup", "mutate"].map((name) => ({
          name,
          description: "Fixture " + name,
          inputSchema: { type: "object", properties: {} },
        })),
      };
    else if (request.method === "tools/call") {
      assert.equal(request.params.name, "lookup");
      mcpCalls++;
      result = { content: [{ type: "text", text: "fixture evidence" }] };
    } else result = {};
    res.writeHead(200, { "Content-Type": "application/json" });
    res.end(JSON.stringify({ jsonrpc: "2.0", id: request.id, result }));
    return;
  }
  if (stall) {
    res.writeHead(200, { "Content-Type": "text/event-stream" });
    res.flushHeaders();
    setTimeout(() => activeChild.kill("SIGTERM"), 300);
    return;
  }
  calls++;
  if (!readOnly) {
    assert(
      request.tools.some((t) => t.function?.name === "docs_lookup"),
      JSON.stringify(request.tools.map((tool) => tool.function?.name)),
    );
    assert(!request.tools.some((t) => t.function?.name === "docs_mutate"));
  }
  if (readOnly)
    assert(
      !request.tools?.some((t) =>
        ["edit", "write", "apply_patch", "shell", "execute"].includes(
          t.function?.name,
        ),
      ),
      JSON.stringify(request.tools.map((tool) => tool.function?.name)),
    );
  assert.equal(request.model, "fixture");
  res.writeHead(200, { "Content-Type": "text/event-stream" });
  const delta =
    calls === 4
      ? {
          tool_calls: [
            {
              index: 0,
              id: "mcp-fixture",
              type: "function",
              function: { name: "docs_lookup", arguments: "{}" },
            },
          ],
        }
      : calls === 1
        ? {
            tool_calls: [
              {
                index: 0,
                id: "read-fixture",
                type: "function",
                function: {
                  name: "read",
                  arguments: JSON.stringify({
                    filePath: path.join(root, "evidence.txt"),
                  }),
                },
              },
            ],
          }
        : { content: "fixture complete" };
  const deltas = delta.content
    ? [
        { content: "fixture " },
        { content: "fixture " },
        { content: "complete" },
      ]
    : [delta];
  for (const [index, part] of deltas.entries())
    res.write(
      "data: " +
        JSON.stringify({
          id: "fixture-" + calls,
          object: "chat.completion.chunk",
          created: 1,
          model: "fixture",
          choices: [
            {
              index: 0,
              delta: part,
              finish_reason:
                index === deltas.length - 1
                  ? [1, 4].includes(calls)
                    ? "tool_calls"
                    : "stop"
                  : null,
            },
          ],
          ...(index === deltas.length - 1
            ? {
                usage: {
                  prompt_tokens: 100,
                  completion_tokens: 10,
                  total_tokens: 110,
                },
              }
            : {}),
        }) +
        "\n\n",
    );
  res.end("data: [DONE]\n\n");
}
const server = http.createServer((req, res) => {
  handleRequest(req, res).catch((error) => {
    serverError = error;
    activeChild?.kill("SIGTERM");
    res.destroy();
  });
});
async function main() {
  await new Promise((r) => server.listen(0, "127.0.0.1", r));
  const env = {
    ...process.env,
    PATH: path.dirname(binary) + path.delimiter + process.env.PATH,
    HOME: root,
    CUSTOM_LLM_BASE_URL: "http://127.0.0.1:" + server.address().port + "/v1",
    CUSTOM_LLM_API_KEY: "fixture",
    CUSTOM_LLM_API_TYPE: "openai-compatible",
  };
  const config = run.buildOpenCodeConfig({
    cwd: root,
    env,
    models: ["fixture"],
    version: 2,
  });
  config.snapshots = false;
  config.permissions = [
    { action: "*", resource: "*", effect: "deny" },
    { action: "read", resource: "*", effect: "allow" },
  ];
  fs.writeFileSync(path.join(root, "opencode.json"), JSON.stringify(config));
  const childEnv = run.openCodeProcessEnv(root, env, 2);
  assert.equal(run.openCodeVersion(childEnv), 2);
  run.validateOpenCodeConfig(root, childEnv);
  async function prompt(text) {
    const args = run.opencodeRunArgs({
      model: "fixture",
      sessionID: session || undefined,
      prompt: text,
      env,
      version: 2,
    });
    const child = spawn(binary, args, {
      cwd: root,
      env: run.openCodeProcessEnv(root, env, 2),
      stdio: ["ignore", "pipe", "pipe"],
    });
    activeChild = child;
    let stdout = "",
      stderr = "";
    child.stdout.on("data", (b) => (stdout += b));
    child.stderr.on("data", (b) => (stderr += b));
    const timer = setTimeout(() => child.kill("SIGKILL"), 45000);
    const code = await new Promise((resolve, reject) => {
      child.on("error", reject);
      child.on("close", resolve);
    });
    clearTimeout(timer);
    if (stall) {
      assert.equal(code, 143, stderr + "\n" + stdout);
      return [];
    }
    assert.equal(code, 0, stderr + "\n" + stdout);
    const events = stdout
      .trim()
      .split("\n")
      .map((l) => JSON.parse(l));
    assert(
      events.some((e) => e.type === "text" && e.part.text.includes("complete")),
      stdout,
    );
    const ids = events.map((e) => e.sessionID).filter(Boolean);
    assert(ids.length > 0);
    if (session) assert(ids.every((id) => id === session));
    else session = ids[0];
    return events;
  }
  const first = await prompt("Read evidence.txt then say fixture complete.");
  assert(first.some((e) => e.type === "tool_use" && e.part.tool === "read"));
  await prompt("Say fixture complete again.");
  assert.equal(calls, 3);
  stall = true;
  await prompt("Wait for the mock provider.");
  stall = false;
  const usage = run.readSessionUsage(root);
  assert(usage.input_tokens >= 300, JSON.stringify(usage));
  assert(usage.output_tokens >= 30, JSON.stringify(usage));
  // Exercise the complete task path with the production configuration and formatter.
  readOnly = false;
  const task = path.join(root, "task");
  fs.mkdirSync(task);
  const promptFile = path.join(task, "prompt.txt"),
    resultFile = path.join(task, "result.json");
  fs.writeFileSync(
    path.join(task, "workspace_mcp.json"),
    JSON.stringify({
      servers: [
        {
          name: "docs",
          url: "http://127.0.0.1:" + server.address().port + "/mcp",
          disabledTools: ["mutate"],
        },
      ],
    }),
  );
  fs.writeFileSync(path.join(task, "prompt_count"), "0");
  fs.writeFileSync(promptFile, "Say fixture complete.");
  const taskEnv = {
    ...env,
    SUPERPLANE_TASK_DIR: task,
    SUPERPLANE_RESULT_FILE: resultFile,
  };
  for (let turn = 0; turn < 2; turn++) {
    assert.equal(
      await run.runPrompt(promptFile, "fixture", {
        env: taskEnv,
        cwd: root,
        spawnOpenCode(args, options) {
          activeChild = spawn(binary, args, {...options, stdio: ["pipe", "pipe", "pipe"]});
          return activeChild;
        },
      }),
      0,
    );
    assert.ifError(serverError);
    const result = JSON.parse(fs.readFileSync(resultFile, "utf8"));
    assert.equal(result.result, "fixture fixture complete");
    assert.equal(result.usage.input_tokens, turn === 0 ? 200 : 100);
    assert.equal(result.usage.output_tokens, turn === 0 ? 20 : 10);
    const currentSession = fs
      .readFileSync(path.join(task, "opencode_session"), "utf8")
      .trim();
    if (turn === 0) session = currentSession;
    else assert.equal(currentSession, session);
  }
  assert.equal(mcpCalls, 1);
  fs.writeFileSync(
    path.join(root, "opencode.json"),
    JSON.stringify({ permissions: "invalid" }),
  );
  assert.throws(
    () => run.validateOpenCodeConfig(root, childEnv),
    /OpenCode configuration/,
  );
}
main()
  .finally(() => {
    activeChild?.kill("SIGTERM");
    server.closeAllConnections();
    server.close();
    fs.rmSync(root, { recursive: true, force: true });
  })
  .catch((e) => {
    console.error(e);
    process.exitCode = 1;
  });
`, script, binary)
	output, err := command.CombinedOutput()
	require.NoError(t, err, "%s", output)
}

func TestOpenCodeV2KeepsReviewJSONAndReplyTextIntact(t *testing.T) {
	dir := t.TempDir()
	writeTaskHelpers(t, dir)
	for name, data := range map[string]string{"prompt_count": "0", "prompt.txt": "Reply"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(data), 0600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "opencode"), []byte(`#!/bin/sh
case "$1" in
  --version) echo 'opencode v2.7.0' ;;
  debug)
    node -e '
      const path = process.env.OPENCODE_CONFIG;
      const info = JSON.parse(require("node:fs").readFileSync(path));
      if (process.env.DROP_PERMISSIONS) delete info.permissions;
      console.log(JSON.stringify([{type: "document", path, info}]));
    ' ;;
  run)
    if [ -n "$LOG_REPLY$WORKER_REPLY" ]; then
      node -e '
        for (let i=0; i<20; i++) {
          console.log(JSON.stringify({type: "text", part: {id: "p1", text: "a".repeat(8192)}}));
        }
      '
      exit 0
    fi
    if [ -n "$HTML_ACTIVITY" ]; then
      node -e 'console.log(JSON.stringify({type:"text",part:{id:"p1",text:"<".repeat(24*1024)}}))'
      exit 0
    fi
    if [ -n "$HTML_REPLY" ]; then
      node -e '
        console.log(JSON.stringify({type: "text", part: {id: "p1", text: "<".repeat(20000)+"a".repeat(430*1024)}}));
      '
    fi
    if [ -n "$LARGE_REPLY$ESCAPED_REPLY" ]; then
      node -e '
        const text = process.env.ESCAPED_REPLY
          ? String.fromCharCode(34).repeat(3840)
          : "a".repeat(8192);
        for (let i = 0; i < 80; i++) {
          console.log(JSON.stringify({type: "text", part: {id: "p1", text}}));
        }
      '
    fi
    if [ -n "$LARGE_TELEMETRY" ]; then
      node -e '
        for (let i=0; i<3000; i++) {
          console.log(JSON.stringify({type: "step_start"}));
          console.log(JSON.stringify({type: "step_finish", part: {tokens: {input: 1, output: 1}, reason: "stop"}}));
        }
      '
    fi
    if [ -n "$LARGE_STDERR" ]; then
      node -e '
        process.stderr.write(process.env.FIXTURE_TOKEN + "x".repeat(65522) + "\n");
      '
    fi
    if [ -n "$SPLIT_BOUNDARY" ]; then
      node -e '
        const token=process.env.FIXTURE_TOKEN;
        console.log(JSON.stringify({type: "text", part: {id: "t", text: token.slice(0,9)}}));
        console.log(JSON.stringify({type: "reasoning", part: {id: "r", text: token.slice(9)}}));
      '
      exit 0
    fi
    if [ -n "$SPLIT_REPLY" ]; then
      node -e '
        const credential = process.env.FIXTURE_TOKEN;
        for (const type of ["text", "reasoning"]) {
          for (const text of [credential.slice(0, 9), credential.slice(9)]) {
            console.log(JSON.stringify({type, part: {id: type, text}}));
          }
        }
      '
      exit 0
    fi
    node -e '
      for (const [id,text] of [["p1","hello "],["p1","hello "],["p2","world"]]) {
        if (id === "p2") console.log(JSON.stringify({type: "step_finish", part: {reason: "stop", tokens: {input: 1, output: 1}}}));
        console.log(JSON.stringify({type: "text", part: {type: "text", id, text}}));
      }
    '
    if [ -n "$LATE_EXIT" ]; then exit 7; fi
    echo '{"type":"step_finish","part":{"type":"step-finish","reason":"stop"}}'
    ;;
  *) exit 1 ;;
esac
`), 0700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".agents", "skills"), 0700))
	probe := exec.Command("node", "-e", `
const run = require("./run.js");
const config = run.buildOpenCodeConfig({
  version: run.openCodeVersion(),
  cwd: process.argv[1],
  env: {SUPERPLANE_REVIEW_PROMPT: "1"},
});
process.stdout.write(JSON.stringify({skills: config.skills, permissions: config.permissions}));
`, dir)
	out, err := probe.Output()
	require.NoError(t, err)
	require.JSONEq(t, `{"permissions":[
		{"action":"*","resource":"*","effect":"deny"},
		{"action":"superplane_global_*","resource":"*","effect":"allow"}
	]}`, string(out))

	runPrompt := func(flag string, env ...string) (string, []byte, error) {
		result := filepath.Join(dir, flag+"result.json")
		cmd := exec.Command("node", "run.js", filepath.Join(dir, "prompt.txt"), "fixture")
		cmd.Env = append(os.Environ(), "SUPERPLANE_TASK_DIR="+dir, "SUPERPLANE_RESULT_FILE="+result,
			"CUSTOM_LLM_API_TYPE=openai-compatible", "CUSTOM_LLM_API_KEY=fixture", "CUSTOM_LLM_BASE_URL=http://127.0.0.1:1")
		if flag != "" {
			cmd.Env = append(cmd.Env, flag+"=1")
		}
		cmd.Env = append(cmd.Env, env...)
		output, err := cmd.CombinedOutput()
		return result, output, err
	}
	t.Run("missing permissions without diagnostics", func(t *testing.T) {
		result, output, err := runPrompt("DROP_PERMISSIONS", "SUPERPLANE_PLANNING_SESSION_KIND=work_order_analysis", "SUPERPLANE_PLANNING_SESSION_ID=fixture")
		require.Error(t, err)
		require.Contains(t, string(output), "OpenCode configuration")
		require.NoFileExists(t, result)
		require.Contains(t, string(output), "\"type\":\"activity_end\",\"status\":\"failed\"")
	})
	t.Run("repeated fragments", func(t *testing.T) {
		result, output, err := runPrompt("")
		require.NoError(t, err, "%s", output)
		require.Equal(t, "hello hello world", resultPayload(t, result)["result"])
	})
	t.Run("oversized reply", func(t *testing.T) {
		result, output, err := runPrompt("LARGE_REPLY")
		require.Error(t, err)
		require.Contains(t, string(output), "reply exceeds")
		require.Empty(t, resultPayload(t, result)["result"])
	})
	t.Run("serialized reply exceeds result limit", func(t *testing.T) {
		result, output, err := runPrompt("ESCAPED_REPLY")
		require.Error(t, err)
		require.Contains(t, string(output), "payload exceeds")
		data, err := os.ReadFile(result)
		require.NoError(t, err)
		require.LessOrEqual(t, len(data), 512*1024)
		require.Empty(t, resultPayload(t, result)["result"])
	})
	t.Run("Go escaped reply exceeds event limit", func(t *testing.T) {
		result, output, err := runPrompt("HTML_REPLY")
		require.Error(t, err)
		require.Contains(t, string(output), "payload exceeds")
		require.Empty(t, resultPayload(t, result)["result"])
	})

	t.Run("worker payload limit", func(t *testing.T) {
		result, output, err := runPrompt("WORKER_REPLY", "SUPERPLANE_RESULT_SIZE_LIMIT=64512")
		require.Error(t, err)
		require.Contains(t, string(output), "payload exceeds")
		require.Empty(t, resultPayload(t, result)["result"])
	})
	t.Run("reply logs fit record limits", func(t *testing.T) {
		result, output, err := runPrompt("LOG_REPLY")
		require.NoError(t, err, "%s", output)
		want := strings.Repeat("a", 20*8192)
		require.Equal(t, want, resultPayload(t, result)["result"])
		var loggedReply strings.Builder
		for _, line := range strings.Split(string(output), "\n") {
			require.LessOrEqual(t, len(line), 128*1024)
			if strings.Trim(line, "a") == "" {
				loggedReply.WriteString(line)
			}
		}
		require.Equal(t, want, loggedReply.String())
	})

	t.Run("oversized telemetry preserves usage", func(t *testing.T) {
		result, output, promptErr := runPrompt("LARGE_TELEMETRY")
		require.NoError(t, promptErr, "%s", output)
		require.Equal(t, "hello hello world", resultPayload(t, result)["result"])
		merge := exec.Command("node", filepath.Join(dir, "llm_usage.js"), "merge")
		merge.Env = append(os.Environ(), "SUPERPLANE_TASK_DIR="+dir, "SUPERPLANE_RESULT_FILE="+result)
		mergedOutput, mergeErr := merge.CombinedOutput()
		require.NoError(t, mergeErr, "%s", mergedOutput)
		data, err := os.ReadFile(result)
		require.NoError(t, err, "%s", output)
		require.LessOrEqual(t, len(data), 512*1024)
		require.Greater(t, resultPayload(t, result)["usage"].(map[string]any)["input_tokens"].(float64), float64(0))
		require.NotEmpty(t, resultPayload(t, result)["modelCallOutcomes"])
		history, historyErr := os.ReadFile(filepath.Join(dir, "turn_telemetry_series.json"))
		require.NoError(t, historyErr)
		require.LessOrEqual(t, len(history), 512*1024-1024)
	})

	t.Run("oversized stderr suppresses partial lines", func(t *testing.T) {
		_, output, err := runPrompt("LARGE_STDERR", "FIXTURE_TOKEN=fixture42PrivateValue")
		require.NoError(t, err, "%s", output)
		require.NotContains(t, string(output), "PrivateValue")
	})

	t.Run("redacts a credential prefix across event types", func(t *testing.T) {
		_, output, err := runPrompt("SPLIT_BOUNDARY", "FIXTURE_TOKEN=fixture42PrivateValue")
		require.NoError(t, err)
		require.NotContains(t, string(output), "fixture42")
	})

	t.Run("planning reply uses message endpoint limit", func(t *testing.T) {
		recorder := filepath.Join(dir, "delivered.txt")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "agent_message.js"), []byte("exports.recordAgentMessage = async text => {require('fs').writeFileSync("+strconv.Quote(recorder)+",text)};"), 0600))
		_, output, err := runPrompt("LOG_REPLY", "SUPERPLANE_RESULT_SIZE_LIMIT=7168", "SUPERPLANE_PLANNING_SESSION_KIND=work_order_analysis", "SUPERPLANE_PLANNING_SESSION_ID=fixture")
		require.NoError(t, err, "%s", output)
		reply, err := os.ReadFile(recorder)
		require.NoError(t, err)
		require.Len(t, reply, 20*8192)
	})
	t.Run("late reply after a completed turn", func(t *testing.T) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "agent_message.js"), []byte("exports.recordAgentMessage = async () => {};"), 0600))
		result, output, err := runPrompt("LATE_EXIT", "SUPERPLANE_PLANNING_SESSION_KIND=work_order_analysis", "SUPERPLANE_PLANNING_SESSION_ID=fixture")
		require.NoError(t, err, "%s", output)
		require.Equal(t, "hello hello world", resultPayload(t, result)["result"])
	})

	t.Run("activity records fit Go log encoding", func(t *testing.T) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "agent_message.js"), []byte("exports.recordAgentMessage = async () => {};"), 0600))
		_, output, err := runPrompt("HTML_ACTIVITY", "SUPERPLANE_PLANNING_SESSION_KIND=work_order_analysis", "SUPERPLANE_PLANNING_SESSION_ID=fixture")
		require.NoError(t, err)
		for _, line := range strings.Split(string(output), "\n") {
			if !json.Valid([]byte(line)) {
				continue
			}
			encoded, err := json.Marshal(json.RawMessage(line))
			require.NoError(t, err)
			require.LessOrEqual(t, len(encoded), 128*1024)
		}
	})

	t.Run("reply delivery failure ends activity", func(t *testing.T) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "agent_message.js"), []byte("exports.recordAgentMessage = async () => {throw Error('delivery rejected')};"), 0600))
		_, output, err := runPrompt("", "SUPERPLANE_PLANNING_SESSION_KIND=work_order_analysis", "SUPERPLANE_PLANNING_SESSION_ID=fixture")
		require.Error(t, err)
		require.Contains(t, string(output), "delivery rejected")
		require.Contains(t, string(output), "\"type\":\"activity_end\",\"status\":\"failed\"")
	})

	for _, mode := range []string{"stdout", "activity"} {
		t.Run("redacts split text in "+mode, func(t *testing.T) {
			var env []string
			if mode == "activity" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "agent_message.js"), []byte("exports.recordAgentMessage = async () => {};"), 0600))
				env = []string{"SUPERPLANE_PLANNING_SESSION_KIND=work_order_analysis", "SUPERPLANE_PLANNING_SESSION_ID=fixture"}
			}
			const token = "fixture42PrivateValue"
			env = append(env, "FIXTURE_TOKEN="+token)
			result, output, err := runPrompt("SPLIT_REPLY", env...)
			require.NoError(t, err, "%s", output)
			require.Equal(t, "[REDACTED]", resultPayload(t, result)["result"])
			require.NotContains(t, string(output), token[:9])
			require.NotContains(t, string(output), token[9:])
			require.Contains(t, string(output), "[REDACTED]")
		})
	}
}

func TestOpenCodeV2CatalogUsesTaskProxy(t *testing.T) {
	command := exec.Command("node", "-e", `
const assert = require("node:assert/strict");
const http = require("node:http");
const { ensureOpenCodeModelCatalog } = require("./run.js");
const proxy = http.createServer((req, res) => {
  assert.equal(req.url, "http://catalog.invalid/experimental/v2.0/api.json?type=chat");
  res.end(JSON.stringify({openrouter: {models: {fixture: {id: "fixture"}}}}));
});
proxy.listen(0, "127.0.0.1", async () => {
  const env = {
    PATH: process.env.PATH,
    OPENCODE_MODELS_URL: "http://catalog.invalid",
    HTTP_PROXY: "http://127.0.0.1:" + proxy.address().port,
  };
  try {
    const source = await ensureOpenCodeModelCatalog(process.argv[1], "fixture", env, () => ({}), 2);
    assert.equal(source, "cache");
  } finally {
    proxy.close();
  }
});`, t.TempDir())
	output, err := command.CombinedOutput()
	require.NoError(t, err, "%s", output)
}

func TestOpenCodeV2HTTPSCatalogUsesHTTPProxy(t *testing.T) {
	dir := t.TempDir()
	command := exec.Command("node", "-e", `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const http = require("node:http");
const https = require("node:https");
const net = require("node:net");
const path = require("node:path");
const { execFileSync } = require("node:child_process");
const { ensureOpenCodeModelCatalog } = require("./run.js");
const root = process.argv[1];
execFileSync("openssl", ["req", "-x509", "-newkey", "rsa:2048", "-nodes",
  "-keyout", root+"/key.pem", "-out", root+"/cert.pem", "-days", "1",
  "-subj", "/CN=catalog.invalid", "-addext", "subjectAltName=DNS:catalog.invalid"], {stdio:"ignore"});
const catalog = https.createServer({
  key: fs.readFileSync(root+"/key.pem"), cert: fs.readFileSync(root+"/cert.pem"),
}, (req,res) => res.end(JSON.stringify({openrouter:{models:{fixture:{id:"fixture"}}}})));
let connections = 0;
const proxy = http.createServer();
proxy.on("connect", (req, client, head) => {
  connections++;
  const upstream = net.connect(catalog.address().port, "127.0.0.1", () => {
    client.write("HTTP/1.1 200 Connection Established\r\n\r\n");
    upstream.write(head);
    client.pipe(upstream).pipe(client);
  });
  upstream.on("error", () => client.destroy());
  client.on("error", () => upstream.destroy());
});
(async () => {
  await new Promise(r=>catalog.listen(0,"127.0.0.1",r));
  await new Promise(r=>proxy.listen(0,"127.0.0.1",r));
  try {
    for (const name of ["HTTP_PROXY", "http_proxy"]) {
      const env = {PATH: process.env.PATH,
        NODE_EXTRA_CA_CERTS: root+"/cert.pem",
        OPENCODE_MODELS_URL: "https://catalog.invalid:"+catalog.address().port,
        [name]: "http://127.0.0.1:"+proxy.address().port};
      assert.equal(await ensureOpenCodeModelCatalog(path.join(root,name),"fixture",env,()=>({}),2), "cache");
    }
    assert.equal(connections,2);
  } finally {
    proxy.closeAllConnections(); proxy.close();
    catalog.closeAllConnections(); catalog.close();
  }
})().catch(e=>{console.error(e);process.exitCode=1});
`, dir)
	output, err := command.CombinedOutput()
	require.NoError(t, err, "%s", output)
}
