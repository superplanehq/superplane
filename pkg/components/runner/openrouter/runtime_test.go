package openrouter

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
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
