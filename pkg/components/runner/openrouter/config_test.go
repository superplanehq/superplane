package openrouter

import (
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPinnedOpenCodeConfigurationLoader(t *testing.T) {
	if _, err := exec.LookPath("opencode"); err != nil {
		t.Skip("dependency check requires the local worker image with OpenCode 2.5.1")
	}
	// The JavaScript harness exercises the real runner and pinned OpenCode
	// against a local synthetic model service without external credentials.
	cmd := exec.Command("node", "-e", `
"use strict";
const assert = require("node:assert/strict");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const http = require("node:http");
const { spawnSync } = require("node:child_process");
const {
  runPrompt,
  openCodeProcessEnv,
  buildOpenCodeConfig,
  readOpenCodeConfigDiagnostics,
} = require("./run.js");

const root = fs.mkdtempSync(path.join(os.tmpdir(), "managed-opencode-"));
const baseEnv = { PATH: process.env.PATH, HOME: path.join(root, "home") };
fs.mkdirSync(baseEnv.HOME);
// A valid OpenCode 2 project config. If OpenCode loaded it, planning
// sessions could edit files and a project provider would appear.
const projectConfig = JSON.stringify({
  permissions: [{ action: "*", resource: "*", effect: "allow" }],
  agents: { triaging: { permissions: [{ action: "edit", resource: "*", effect: "allow" }] } },
  providers: { unwanted: { name: "Project provider", package: "@opencode/ai/providers/openai-compatible", settings: { baseURL: "http://127.0.0.1:9/v1" } } },
});

function write(file, content) {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, content);
}

function cli(args, env, cwd) {
  const result = spawnSync("opencode", [...args, "--standalone"], {
    env,
    cwd,
    encoding: "utf8",
    timeout: 30000,
    maxBuffer: 16 * 1024 * 1024,
  });
  assert.ifError(result.error);
  return result;
}

function configSources(env, cwd) {
  const result = cli(["debug", "config"], env, cwd);
  assert.equal(result.status, 0, result.stderr);
  return JSON.parse(result.stdout);
}

function taskDocument(sources, configPath) {
  const doc = sources.find((source) => source.type === "document" && source.path === configPath);
  assert.ok(doc, "task config is not a configuration source: " + JSON.stringify(sources.map((s) => s.path)));
  return doc.info;
}

async function main() {
  assert.equal(spawnSync("opencode", ["--version"], { env: baseEnv, encoding: "utf8" }).stdout.trim(), "opencode v2.5.1");
  const requests = [];
  let readFile = "";
  const server = http.createServer((req, res) => {
    let body = "";
    req.on("data", (chunk) => {
      body += chunk;
    });
    req.on("end", () => {
      if (req.method !== "POST") {
        res.writeHead(404);
        res.end();
        return;
      }
      const request = JSON.parse(body);
      requests.push(request);
      res.writeHead(200, { "Content-Type": "text/event-stream" });
      const shouldRead =
        readFile &&
        request.tools?.some((tool) => tool.function?.name === "read");
      const delta = shouldRead
        ? {
            tool_calls: [
              {
                index: 0,
                id: "read-fixture",
                type: "function",
                function: {
                  name: "read",
                  arguments: JSON.stringify({ path: readFile }),
                },
              },
            ],
          }
        : { content: "Plan complete." };
      const finishReason = shouldRead ? "tool_calls" : "stop";
      if (shouldRead) readFile = "";
      res.end(
        "data: " + JSON.stringify({ id: "synthetic", object: "chat.completion.chunk", created: 1, model: "fixture", choices: [{ index: 0, delta, finish_reason: finishReason }], usage: { prompt_tokens: 10, completion_tokens: 3, total_tokens: 13 } }) + "\n\ndata: [DONE]\n\n",
      );
    });
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  try {
    for (const hasConfig of [false, true]) {
      requests.length = 0;
      const repo = path.join(root, hasConfig ? "v2-repo" : "plain-repo");
      const task = path.join(root, hasConfig ? "v2-task" : "plain-task");
      const contextRepo = path.join(root, "context", "acme", "instabot");
      fs.mkdirSync(repo, { recursive: true });
      const git = spawnSync("git", ["init", "--quiet", repo]);
      assert.equal(git.status, 0);
      fs.mkdirSync(path.join(contextRepo, ".git"), { recursive: true });
      write(path.join(contextRepo, "README.md"), "Context repository content.");
      write(path.join(repo, "AGENTS.md"), "Repository instruction marker.");
      write(path.join(repo, "CLAUDE.md"), "Disabled Claude marker.");
      write(path.join(root, "AGENTS.md"), "Outside repository marker.");
      write(
        path.join(repo, ".agents/skills/fixture/SKILL.md"),
        "---\nname: fixture\ndescription: Fixture skill marker.\n---\nFixture skill body.\n",
      );
      const cwd = hasConfig ? path.join(repo, "src") : repo;
      fs.mkdirSync(cwd, { recursive: true });
      if (hasConfig) {
        write(path.join(repo, "opencode.json"), projectConfig);
        write(path.join(cwd, "AGENTS.md"), "Nested working directory marker.");
        readFile = path.join(cwd, "deep/file.txt");
        write(readFile, "Nested file content.");
      } else {
        readFile = path.join(contextRepo, "README.md");
      }
      write(path.join(task, "prompt_count"), "0\n");
      write(path.join(task, "task_cwd"), root + "\n");
      write(
        path.join(task, "workspace_context.json"),
        JSON.stringify({
          repositories: [
            { repository: "acme/app", directory: "context/acme/app" },
            { repository: "acme/instabot", directory: "context/acme/instabot" },
          ],
        }),
      );
      write(
        path.join(task, "prompt.txt"),
        "Return Plan complete. Do not use tools.",
      );
      const env = {
        ...baseEnv,
        REPO: "acme/app",
        SUPERPLANE_TASK_DIR: task,
        SUPERPLANE_RESULT_FILE: path.join(task, "result.json"),
        SUPERPLANE_PLANNING_SESSION_ID: "synthetic-plan",
        SUPERPLANE_PLANNING_SESSION_KIND: "work_order_analysis",
        CUSTOM_LLM_API_TYPE: "openai-compatible",
        CUSTOM_LLM_API_KEY: "synthetic-key",
        CUSTOM_LLM_BASE_URL: "http://127.0.0.1:" + server.address().port + "/v1",
        OPENCODE_CONFIG: "/inherited/invalid.json",
        OPENCODE_CONFIG_CONTENT: projectConfig,
        OPENCODE_CONFIG_DIR: repo,
      };
      assert.equal(
        await runPrompt(path.join(task, "prompt.txt"), "fixture", {
          env,
          cwd,
          recordAgentMessage: async () => {},
        }),
        0,
      );
      const childEnv = openCodeProcessEnv(task, env);
      assert.equal(
        JSON.parse(fs.readFileSync(env.SUPERPLANE_RESULT_FILE, "utf8")).result,
        "Plan complete.",
      );
      assert.equal(childEnv.OPENCODE_CONFIG, path.join(task, "opencode.json"));
      assert.deepEqual(readOpenCodeConfigDiagnostics(task), []);

      const toolRequests = requests.filter((request) => request.tools?.length);
      assert.ok(toolRequests.length > 0);
      const tools = toolRequests.at(-1).tools.map((tool) => tool.function.name);
      for (const denied of ["edit", "write", "question", "execute", "automation_create", "generate_image"]) {
        assert.ok(!tools.includes(denied), denied + " must not be offered in planning: " + tools.join(","));
      }
      for (const allowed of ["read", "grep", "glob", "shell"]) {
        assert.ok(tools.includes(allowed), allowed + " must be offered: " + tools.join(","));
      }

      const sources = configSources(childEnv, cwd);
      assert.ok(!sources.some((source) => source.path === path.join(repo, "opencode.json")));
      const config = taskDocument(sources, childEnv.OPENCODE_CONFIG);
      assert.deepEqual(config.permissions.slice(-2), [
        { action: "edit", resource: "*", effect: "deny" },
        { action: "question", resource: "*", effect: "deny" },
      ]);
      assert.equal(config.providers.custom.package, "@opencode/ai/providers/openai-compatible");
      // debug config masks secrets, so this only proves the key survived.
      assert.equal(config.providers.custom.settings.apiKey, "***");
      assert.equal(config.providers.custom.settings.baseURL, env.CUSTOM_LLM_BASE_URL);
      assert.equal(config.agents, undefined);
      assert.equal(config.references["acme-instabot"].path, contextRepo);

      const context = JSON.stringify(toolRequests.at(-1).messages);
      assert.match(JSON.stringify(toolRequests.at(-1)), /Fixture skill marker/);
      assert.match(context, /Repository instruction marker/);
      assert.match(context, /Workspace repository acme\/instabot/);
      assert.match(context, /analysis_protocol\.md/);
      assert.doesNotMatch(context, /Disabled Claude marker|Outside repository marker/);
      if (hasConfig) {
        assert.match(context, /Nested working directory marker/);
      } else {
        assert.match(context, /Context repository content/);
      }

      const providerOrder = ["azure/us", "azure/eu", "azure"];
      write(
        childEnv.OPENCODE_CONFIG,
        JSON.stringify(
          buildOpenCodeConfig({
            taskDir: task,
            cwd,
            planning: true,
            env: {
              REPO: "acme/app",
              OPENROUTER_API_KEY: "synthetic-openrouter-key",
              OPENROUTER_BASE_URL: "https://models.example/v1",
            },
            models: ["openai/gpt-4o"],
            providerOrder,
          }),
        ),
      );
      const openrouter = taskDocument(configSources(childEnv, cwd), childEnv.OPENCODE_CONFIG).providers.openrouter;
      assert.equal(openrouter.settings.apiKey, "***");
      assert.equal(openrouter.settings.baseURL, "https://models.example/v1");
      const routing = openrouter.models["openai/gpt-4o"].settings.provider;
      assert.deepEqual(routing.order, providerOrder);
      assert.equal(routing.allow_fallbacks, true);
      assert.equal(routing.sort, undefined);
      assert.deepEqual(openrouter.models["openai/gpt-4o"].capabilities.input, ["text", "image"]);
      assert.deepEqual(readOpenCodeConfigDiagnostics(task), []);
      if (!hasConfig) continue;

      // Negative control: without isolation the same OpenCode loads the
      // project config from each discovery location.
      const unisolated = { ...childEnv };
      delete unisolated.OPENCODE_DISABLE_PROJECT_CONFIG;
      for (const file of ["opencode.json", "opencode.jsonc", ".opencode/opencode.json"]) {
        for (const other of ["opencode.json", "opencode.jsonc", ".opencode/opencode.json"]) {
          fs.rmSync(path.join(repo, other), { force: true });
        }
        write(path.join(repo, file), projectConfig);
        const isolated = configSources(childEnv, cwd);
        assert.ok(!isolated.some((source) => source.path === path.join(repo, file)), file);
        const loaded = configSources(unisolated, cwd);
        assert.ok(loaded.some((source) => source.path === path.join(repo, file)), file);
        assert.equal(fs.readFileSync(path.join(repo, file), "utf8"), projectConfig);
      }
    }
  } finally {
    server.closeAllConnections();
    await new Promise((resolve) => server.close(resolve));
  }
}

main()
  .finally(() => fs.rmSync(root, { recursive: true, force: true }))
  .catch((err) => {
    console.error(err);
    process.exitCode = 1;
  });
`)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}
