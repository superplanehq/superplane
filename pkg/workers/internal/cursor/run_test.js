"use strict";

const assert = require("node:assert/strict");
const { spawn } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { once } = require("node:events");
const { test } = require("node:test");

const fixture = `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const standard = { id: "native-model", params: [{id: "thinking", value: "high"}], maxMode: true };
const custom = { id: "native-model", params: [{id: "style", value: "a+b & c"}, {id: "effort", value: "low"}], maxMode: true };
const credential = "fixture-cursor-proxy-token";
const scenario = process.env.FIXTURE_SCENARIO || process.argv[3];
const failingPlan = scenario.startsWith("plan-");
const planning = failingPlan || scenario === "planning" || scenario === "rewind";
const planningDescendant = scenario === "planning-descendant";
const task = scenario === "task";
const noDefault = scenario === "no-default" || scenario === "parameters-only";
const expected = scenario === "saved-empty" ? { id: "native-model", params: [], maxMode: false }
  : scenario === "parameters-only" ? { id: "native-model", params: [{id: "effort", value: "high"}], maxMode: false }
  : scenario === "variant" || noDefault ? custom : standard;
if (planning) {
  process.env.SUPERPLANE_BASE_URL = "http://localhost";
  let finalSaveFailed = false;
  global.fetch = async (url, options) => {
    if (url.includes("/activities/")) {
      const status = JSON.parse(options.body).status;
      if (!finalSaveFailed && status === "failed") {
        if (scenario === "plan-reject") {
          finalSaveFailed = true;
          return {ok: false, status: 503};
        }
        if (scenario === "plan-stuck") {
          finalSaveFailed = true;
          return new Promise((_, reject) => {
            options.signal.addEventListener("abort", () => reject(options.signal.reason), {once: true});
          });
        }
      }
      fs.writeFileSync("snapshot", options.body);
      return {ok: true};
    }
    assert.equal(url, "http://localhost/api/v1/runner/planning-sessions/agent-messages");
    fs.writeFileSync("published", options.body);
    return { ok: true, text: async () => "{}" };
  };
}
class FileNotFoundError extends Error {}
const sdk = {
  FileNotFoundError,
  WriteFailedError: class extends Error {},
  JsonlLocalAgentStore: class {},
  Cursor: { configure(options) {
    assert.deepEqual(options, { local: { useHttp1ForAgent: true } });
    assert.equal(process.env.CURSOR_BACKEND_URL, "http://127.0.0.1:12345/session");
    assert.equal(process.env.CURSOR_API_BASE_URL, undefined);
  }, models: { list: async ({apiKey}) => {
    assert.equal(apiKey, credential);
    if (["quota", "expired", "server", "selection-rejected"].includes(scenario)) {
      throw Object.assign(new Error(credential), { status: {quota: 429, expired: 401, server: 502, "selection-rejected": 422}[scenario] });
    }
    if (scenario === "parameters-only") {
      return [{id: "native-model", parameters: [{id: "effort", values: [{value: "high"}]}]}];
    }
    if (scenario === "model-removed") return [];
    return [{id: "native-model", variants: [
      {params: custom.params, displayName: "Custom", isMaxMode: true},
      {isDefault: !noDefault, params: standard.params, displayName: "High", isMaxMode: true},
    ]}];
  } } },
  createAgentPlatform: async () => ({
    createAgent: (options) => agent(options, false),
    resumeAgent: (id, options) => { assert.equal(id, "local-agent"); return agent(options, true); },
  }),
};
function agent(options, resumed) {
  assert.deepEqual(options.model, expected);
  assert.equal(options.apiKey, credential);
  assert.equal(options.mode, planning || planningDescendant ? "plan" : "agent");
  if (planning || planningDescendant) {
    assert.equal(resumed, false);
    assert.deepEqual(options.tools, ["read", "grep", "glob", "ls", "mcp"]);
  }
  assert.deepEqual(options.local.settingSources, []);
  assert.deepEqual(Object.keys(options.mcpServers), ["superplane_global"]);
  assert.equal(options.mcpServers.superplane_global.env.CURSOR_BACKEND_URL, undefined);
  assert.equal(options.tools.includes("shell"), task);
  const env = options.mcpServers.superplane_global.env;
  assert.equal(env.GITHUB_TOKEN, task ? "fixture-git" : undefined);
  assert.equal(env.BITBUCKET_TOKEN, task ? "fixture-bb" : undefined);
  assert.equal(env.BASE, task ? "main" : undefined);
  assert.equal(env.DRAFT_PULL_REQUESTS, task ? "true" : undefined);
  assert.equal(env.UNRELATED_SECRET, undefined);
  assert.equal(env.SUPERPLANE_CURSOR_SUBSCRIPTION_PROXY, undefined);
  if (scenario === "planning") {
    for (const name of ["HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy", "NODE_USE_ENV_PROXY"]) {
      assert.equal(env[name], process.env[name], name);
    }
  }
  if (task) {
    // SDK 1.5.3 rejects shell with local.fs and mounts an in-memory /tmp there.
    assert.equal(options.local.fs, undefined);
    assert.equal(options.local.cwd, process.cwd());
  }
  return {
    model: expected, agentId: "local-agent",
    [Symbol.asyncDispose]: async () => {
      if (scenario === "plan-reject") throw new Error("secondary disposal error " + credential);
      if (scenario === "plan-stuck") await new Promise(() => {});
      if (scenario === "plan-handle") setInterval(() => {}, 1000);
    },
    async send(prompt, send) {
      assert.deepEqual(send.model, expected);
      assert.equal(send.mode, options.mode);
      assert.deepEqual(send.mcpServers, options.mcpServers);
      if (planning && !failingPlan) {
        const resultBeforeTurn = fs.readFileSync(process.env.SUPERPLANE_RESULT_FILE, "utf8");
        assert.equal(resultBeforeTurn, scenario === "planning" ? "" : "{}");
      }
      let stop;
      const canceled = new Promise((resolve) => { stop = resolve; });
      return {
        usage: scenario === "stream-failed" ? { inputTokens: 8 } : undefined,
        async *stream() {
          if (failingPlan) {
            yield {type: "usage", usage: {inputTokens: 8}};
            yield {type: "tool_call", call_id: "pending", name: "mcp", status: "running", args: {query: "a local-token", password: "omit-this-password"}};
            yield {type: "tool_call", call_id: "unknown", name: "glob", status: "future_status"};
            yield {type: "tool_call", call_id: "passed", name: "read", status: "completed", args: {path: "file.txt"},
              result: {text: "some fixture-task-access", content: [{image: {data: "omit-this-image"}}]}};
            yield {type: "tool_call", call_id: "failed", name: "grep", status: "error", args: {query: "index"},
              result: {status: "error", error: {message: "Cannot read local-token", headers: {authorization: "omit-this-header"}}}, truncated: {result: true}};
            if (scenario === "plan-cancel") {
              setInterval(() => {}, 1000);
              process.send("running");
              await new Promise(() => {});
            }
            const message = "Provider lost the stream: " + credential + " local-token fixture-task-access " + "漢".repeat(1000) + "\\n    at omit-this-stack";
            if (scenario === "plan-handle") {
              yield {type: "status", status: "ERROR"};
              return;
            }
            if (scenario === "plan-stuck") {
              yield {type: "status", status: "ERROR", message};
              await new Promise(() => {});
            }
            throw new Error(message);
          }
          if (task) {
            const [diff, output] = prompt.split(" ");
            assert.equal(fs.readFileSync(diff, "utf8"), "change");
            const evidence = require("node:path").join(process.env.SUPERPLANE_TASK_DIR, "evidence");
            assert.equal(process.env.PLAYWRIGHT_MCP_OUTPUT_DIR, evidence);
            assert.equal(process.env.PLAYWRIGHT_MCP_BROWSER, "chromium");
            assert.ok(fs.statSync(evidence).isDirectory());
            const shell = require("node:child_process").spawn("bash",
              ["-ec", 'test "$SUPERPLANE_REVIEW_REQUEST_THRESHOLD" = caution && printf "{}" > "$1"', "review", output],
              {cwd: options.local.cwd, stdio: "ignore"});
            assert.equal((await require("node:events").once(shell, "exit"))[0], 0);
            return;
          }
          if (scenario === "merge") {
            assert.ok(!prompt.startsWith("/tmp/"));
            assert.equal(String(await options.local.fs.read(prompt)), "change");
            await assert.rejects(options.local.fs.write(prompt, "forged"));
            return;
          }
          if (planning) {
            assert.match(prompt, /^Managed protocol/);
            assert.match(prompt, /Continuation notes/);
            assert.equal(prompt.split("Project instructions").length, 2);
            await assert.rejects(options.local.fs.write("/fixture.txt", "edited"));
            await assert.rejects(options.local.fs.delete("/fixture.txt"));
            for (const text of ["Checking ", credential.slice(0, 8), credential.slice(8)]) {
              yield {type: "assistant", message: {content: [{type: "text", text}]}};
            }
            return;
          }
          if (planningDescendant) {
            assert.equal(prompt, "Read the checkout");
            await assert.rejects(options.local.fs.write("/fixture.txt", "edited"));
            await assert.rejects(options.local.fs.delete("/fixture.txt"));
            return;
          }
          if (scenario === "stream-failed") {
            for (const text of ["Checking", " the", " repository.\\n", "Reading", " files"]) {
              yield { type: "assistant", message: {content: [{type: "text", text}]} };
            }
            yield {type: "tool_call", call_id: "read", name: "read", status: "running"};
            for (const text of ["Using ", credential.slice(0, 8), credential.slice(8)]) {
              yield { type: "assistant", message: {content: [{type: "text", text}]} };
            }
            throw new Error(credential);
          }
          if (scenario === "provider-error") throw new Error(credential);
          if (scenario !== "no-usage") yield { type: "usage", usage: { inputTokens: 3, outputTokens: 7, reasoningTokens: 2 } };
          if (scenario === "cancel") {
            const keepAlive = setInterval(() => {}, 1000);
            try { process.send("running"); await canceled; } finally { clearInterval(keepAlive); }
            return;
          }

          assert.equal(prompt, resumed ? "second" : "first");
          assert.equal((await options.local.fs.stat("/.superplane/private")).kind, "missing");
          await assert.rejects(options.local.fs.read("/outside-link"), FileNotFoundError);
          const text = String(await options.local.fs.read("/fixture.txt"));
          assert.equal(text, resumed ? "first-shell" : "initial");
          await options.local.fs.write("/fixture.txt", resumed ? text + "-second" : "first");
          yield { type: "assistant", message: {content: [{type: "text", text: credential}]} };
        },
        async cancel() {
          fs.writeFileSync("canceled", "yes");
          if (scenario === "plan-cancel") await new Promise(() => {});
          stop();
        },
        async wait() {
          if (scenario === "plan-handle") return {status: "error", error: {message: "Provider lost the stream"}};
          if (scenario === "no-usage") return { status: "finished", model: expected };
          if (scenario === "zero-usage") return { status: "finished", model: expected,
            usage: { inputTokens: 0, outputTokens: 0, cacheReadTokens: 0, cacheWriteTokens: 0 } };
          if (scenario === "failed-turn") return {status: "failed", model: expected,
            usage: {inputTokens: 5, outputTokens: 3, cacheReadTokens: 2, cacheWriteTokens: 1, reasoningTokens: 2}};
          return {status: scenario === "cancel" ? "cancelled" : "finished",
            model: scenario === "mismatch" ? {id: "another-model"} : scenario === "unconfirmed" ? undefined : expected,
            result: "Done " + credential, usage: {inputTokens: 3, outputTokens: 7, reasoningTokens: 2} };
        },
      };
    },
  };
}
if (failingPlan) {
  const Module = require("node:module");
  const load = Module._load;
  Module._load = function(name, ...args) {
    return name === "/opt/cursor-sdk/node_modules/@cursor/sdk" ? sdk : load.call(this, name, ...args);
  };
} else {
const variant = {
  "saved-empty": "",
  variant: "effort=low&maxMode=true&style=a%2Bb+%26+c",
  removed: "effort=low&style=a%2Bb+%26+c",
  unsupported: "maxMode=true&thinking=missing",
}[scenario];
require("./run").runPrompt(() => sdk, process.argv[2], "native-model",
  {url: "http://127.0.0.1:12345/session", credential}, variant).then((code) => { process.exitCode = code; });
}
`;

test("Cursor adapter edits the checkout, resumes, cancels and rejects provider failures", async (t) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "sp-cursor-test-"));
  t.after(() => fs.rmSync(root, {recursive: true, force: true}));
  const task = path.join(root, "assets");
  const checkout = path.join(root, "checkout");
  fs.mkdirSync(task);
  fs.mkdirSync(checkout);
  fs.writeFileSync(path.join(task, "task_cwd"), checkout);
  for (const name of ["run.js", "checkout_fs.js"]) fs.copyFileSync(path.join(__dirname, name), path.join(task, name));
  const runnerAssets = path.join(__dirname, "../../../components/runner");
  for (const name of ["activity_stream.js", "runner_credentials.js", "analysis_protocol.js", "agent_message.js"]) fs.copyFileSync(path.join(runnerAssets, name), path.join(task, name));
  fs.writeFileSync(path.join(task, "fixture.js"), fixture);
  fs.writeFileSync(path.join(task, "analysis_protocol_review.md"), "Managed protocol");
  fs.writeFileSync(path.join(task, "analysis_continuation.md"), "Continuation notes");
  fs.writeFileSync(path.join(task, "planning_additional_instructions.md"), "Project instructions");
  fs.writeFileSync(path.join(root, "tool-token"), "local-token");
  fs.writeFileSync(path.join(task, "workspace_mcp.json"), JSON.stringify({servers: [{name: "restricted", disabledTools: ["delete_everything"], url: "http://localhost"}]}));
  fs.symlinkSync(path.join(task, "fixture.js"), path.join(checkout, "outside-link"));
  fs.mkdirSync(path.join(checkout, ".superplane"));
  fs.writeFileSync(path.join(checkout, ".superplane", "private"), "hidden");
  const resultFile = path.join(root, "result.json");

  async function prompt(text, scenario) {
    const promptPath = path.join(task, "prompt");
    fs.writeFileSync(promptPath, text);
    const failingPlan = scenario.startsWith("plan-");
    const fixturePath = path.join(task, "fixture.js");
    const args = failingPlan ? ["--require", fixturePath, path.join(task, "run.js"), promptPath, "native-model"]
      : [fixturePath, promptPath, scenario];
    const child = spawn(process.execPath, args, {
      cwd: checkout, stdio: ["ignore", "pipe", "pipe", "ipc"],
      env: {...process.env, SUPERPLANE_TASK_DIR: task, SUPERPLANE_RESULT_FILE: resultFile,
        SUPERPLANE_CURSOR_TASK_TOOLS: ["task", "planning", "planning-descendant"].includes(scenario) ? "yes" : "no",
        SUPERPLANE_CURSOR_PLANNING_READ_ONLY: scenario === "planning-descendant" ? "yes" : "no",
        SUPERPLANE_VISUAL_EVIDENCE: scenario === "task" ? "yes" : "",
        SUPERPLANE_REVIEW_REQUEST_THRESHOLD: "caution", GITHUB_TOKEN: "fixture-git", BITBUCKET_TOKEN: "fixture-bb",
        BASE: "main", DRAFT_PULL_REQUESTS: "true", UNRELATED_SECRET: "unused",
        ...(scenario === "planning" && {
          HTTP_PROXY: "http://127.0.0.1:3128", HTTPS_PROXY: "http://127.0.0.1:3128", NO_PROXY: "localhost,127.0.0.1",
          http_proxy: "http://127.0.0.1:3128", https_proxy: "http://127.0.0.1:3128", no_proxy: "localhost,127.0.0.1",
          NODE_USE_ENV_PROXY: "1",
        }),
        ...((failingPlan || ["planning", "rewind"].includes(scenario)) && {
          SUPERPLANE_PLANNING_SESSION_KIND: "work_order_analysis", SUPERPLANE_PLANNING_SESSION_ID: "session",
          SUPERPLANE_ANALYSIS_REWIND: scenario === "rewind" ? "yes" : "",
        }),
        ...(failingPlan && {
          FIXTURE_SCENARIO: scenario,
          SUPERPLANE_CURSOR_SUBSCRIPTION_PROXY: JSON.stringify({url: "http://127.0.0.1:12345/session", credential: "fixture-cursor-proxy-token"}),
          SUPERPLANE_SECRET_ENV_NAMES: '["DESIGN_ACCESS"]', DESIGN_ACCESS: "fixture-task-access",
        }),
        CURSOR_API_BASE_URL: "http://untrusted.test", CURSOR_BACKEND_URL: "http://untrusted.test",
        SUPERPLANE_RUNNER_TOKEN_FILE: path.join(root, "tool-token")},
    });
    t.after(() => child.kill("SIGKILL"));
    let stdout = "";
    let stderr = "";
    child.stdout.on("data", (chunk) => { stdout += chunk; });
    child.stderr.on("data", (chunk) => { stderr += chunk; });
    if (scenario === "cancel" || scenario === "plan-cancel") child.once("message", () => child.kill("SIGTERM"));
    const deadline = setTimeout(() => child.kill("SIGKILL"), 17500);
    const [exit] = await once(child, "close");
    clearTimeout(deadline);
    const result = JSON.parse(fs.readFileSync(resultFile, "utf8"));
    assert.doesNotMatch(stdout + stderr + JSON.stringify(result), /fixture-cursor-proxy-token/);
    return {exit, result, stdout, stderr};
  }

  function afterShell(output) {
    return afterRawShell(JSON.stringify(output));
  }

  function afterRawShell(raw) {
    fs.writeFileSync(resultFile, raw);
    const merge = require(path.join(task, "run.js")).mergeUsage;
    merge(resultFile);
    merge(resultFile);
    return JSON.parse(fs.readFileSync(resultFile, "utf8"));
  }

  const reset = () => {
    fs.writeFileSync(path.join(checkout, "fixture.txt"), "initial");
    fs.writeFileSync(path.join(task, "prompt_count"), "0");
    fs.rmSync(path.join(task, "cursor_usage.json"), {force: true});
  };
  fs.writeFileSync(path.join(task, "cursor-pr.diff"), "change");
  reset();
  assert.equal((await prompt("/tmp/pr.diff /tmp/review-request.json", "task")).exit, 0);
  assert.equal(fs.readFileSync(path.join(task, "cursor-review-request.json"), "utf8"), "{}");
  reset();
  assert.equal((await prompt("/tmp/pr.diff", "merge")).exit, 0);
  reset();
  const body = {title: "Review issue", description: "Create a task", result: {id: 42}};
  const fabricated = {...body, usage: {input_tokens: 500}, model: "spoof", model_id: "spoof",
    failure_reason: "cursor_connection", output_tokens: 500, total_cost_usd: 500, usage_partial: true};
  assert.deepEqual(afterShell(fabricated), body);
  for (const output of [null, true, 42, "completed", [fabricated]]) {
    assert.deepEqual(afterShell(output), output);
  }
  const raw = "Step completed\n";
  assert.equal(afterRawShell(raw), raw);
  const first = await prompt("first", "ok");
  assert.equal(first.exit, 0);
  assert.deepEqual(afterShell(first.result), first.result);
  for (const output of [raw, [fabricated]]) {
    const merged = typeof output === "string" ? afterRawShell(output) : afterShell(output);
    assert.deepEqual(merged.result, output);
    assert.deepEqual(merged.usage, first.result.usage);
    assert.equal(merged.model, first.result.model);
  }
  const shell = spawn("bash", ["-c", "printf -- '-shell' >> fixture.txt"], {cwd: checkout});
  assert.equal((await once(shell, "exit"))[0], 0);
  const {exit: secondExit, result: secondResult} = await prompt("second", "ok");
  assert.equal(secondExit, 0);
  assert.deepEqual(secondResult, {
    type: "result", model: "native-model", is_error: false, result: "Done [REDACTED]",
    usage: {input_tokens: 6, output_tokens: 10, reasoning_tokens: 4}, usage_partial: true,
  });
  assert.equal(fs.readFileSync(path.join(checkout, "fixture.txt"), "utf8"), "first-shell-second");

  assert.deepEqual(afterShell(fabricated), {
    ...body, model: "native-model", usage: {input_tokens: 6, output_tokens: 10, reasoning_tokens: 4}, usage_partial: true,
  });
  const failedAfterSuccess = await prompt("third", "provider-error");
  assert.equal(failedAfterSuccess.exit, 1);
  assert.equal(failedAfterSuccess.result.is_error, true);
  assert.equal(failedAfterSuccess.result.usage_partial, true);
  assert.equal(failedAfterSuccess.result.model, "native-model");
  assert.deepEqual(failedAfterSuccess.result.usage, {input_tokens: 6, output_tokens: 10, reasoning_tokens: 4});

  for (const [scenario, error] of [["cancel", /canceled/], ["provider-error", /could not run/], ["mismatch", /different model/]]) {
    reset();
    const failed = await prompt("first", scenario);
    assert.equal(failed.exit, 1);
    assert.equal(failed.result.is_error, true);
    assert.match(failed.result.error, error);
    if (scenario === "mismatch") {
      assert.equal(failed.result.model, "another-model");
      assert.equal(failed.result.failure_reason, "cursor_model");
    }
  }
  assert.equal(fs.readFileSync(path.join(checkout, "canceled"), "utf8"), "yes");
  for (const [scenario, reason] of [
    ["removed", "cursor_model"], ["model-removed", "cursor_model"], ["unsupported", "cursor_model"], ["quota", "cursor_quota"],
    ["selection-rejected", "cursor_model"], ["expired", "cursor_connection"], ["server", "cursor_retry"],
  ]) {
    reset();
    const {exit, result} = await prompt("first", scenario);
    assert.equal(exit, 1, scenario);
    assert.equal(result.failure_reason, reason);
    assert.deepEqual(afterShell(fabricated), {...body, failure_reason: reason});
    assert.equal(result.usage, undefined);
    assert.equal(result.model, undefined);
  }

  for (const scenario of ["variant", "no-default", "parameters-only"]) {
    reset();
    assert.equal((await prompt("first", scenario)).exit, 0, scenario);
  }
  reset();
  assert.equal((await prompt("first", "no-default")).exit, 0);
  fs.writeFileSync(path.join(checkout, "fixture.txt"), "first-shell");
  assert.equal((await prompt("second", "saved-empty")).exit, 0);
  reset();
  assert.equal((await prompt("first", "unconfirmed")).result.model, undefined);
  reset();
  const failed = await prompt("first", "failed-turn");
  assert.equal(failed.exit, 1);
  // Cursor's five input tokens already include two cache reads and one write.
  assert.deepEqual(failed.result.usage, {input_tokens: 2, output_tokens: 1, cache_read_input_tokens: 2,
    cache_creation_input_tokens: 1, reasoning_tokens: 2});
  assert.equal(failed.result.usage_partial, true);
  reset();
  const interrupted = await prompt("first", "stream-failed");
  assert.equal(interrupted.stdout, "Checking the repository.\nReading files\nUsing [REDACTED]\n");
  assert.deepEqual(interrupted.result.usage, {input_tokens: 8});
  assert.equal(interrupted.result.usage_partial, true);

  reset();
  const unknown = await prompt("first", "no-usage");
  assert.equal(unknown.exit, 0);
  assert.deepEqual(afterShell(fabricated), {...body, model: "native-model"});
  reset();
  assert.equal((await prompt("first", "model-removed")).result.failure_reason, "cursor_model");
  const measured = await prompt("first", "zero-usage");
  assert.equal(measured.exit, 0);
  assert.deepEqual(afterShell(fabricated), {...body, model: "native-model", usage: {
    input_tokens: 0, output_tokens: 0, cache_read_input_tokens: 0, cache_creation_input_tokens: 0,
  }});

  reset();
  // Both paths must keep referring to the same result file, as with a bind mount.
  const hostResultFile = path.join(root, "host-result.json");
  fs.writeFileSync(resultFile, "");
  fs.linkSync(resultFile, hostResultFile);
  for (const scenario of ["planning", "rewind"]) {
    const {exit, result, stdout} = await prompt(scenario === "planning" ? "first" : "follow up\nProject instructions", scenario);
    assert.equal(exit, 0, JSON.stringify(result));
    assert.deepEqual(JSON.parse(fs.readFileSync(hostResultFile, "utf8")), result);
    const activity = stdout.trim().split("\n").map((line) => JSON.parse(line));
    assert.equal(activity.filter((event) => event.type === "line").map((event) => event.text).join(""), "Checking [REDACTED]");
    const file = path.join(checkout, "published");
    assert.deepEqual(JSON.parse(fs.readFileSync(file, "utf8")), {text: "Done [REDACTED]"});
    fs.unlinkSync(file);
    assert.equal(fs.readFileSync(path.join(checkout, "fixture.txt"), "utf8"), "initial");
  }
  reset();
  const descendant = await prompt("Read the checkout", "planning-descendant");
  assert.equal(descendant.exit, 0, JSON.stringify(descendant.result));
  assert.equal(fs.existsSync(path.join(checkout, "published")), false);

  for (const scenario of ["plan-reject", "plan-stuck", "plan-handle", "plan-cancel"]) {
    reset();
    fs.rmSync(path.join(checkout, "snapshot"), { force: true });
    const {exit, result, stdout, stderr} = await prompt("Read the checkout", scenario);
    assert.equal(exit, 1, scenario);
    const canceled = scenario === "plan-cancel";
    assert.match(result.error, canceled ? /canceled/ : /Provider lost the stream/);
    assert.ok(Buffer.byteLength(result.error) <= 2048);
    assert.deepEqual(result.usage, {input_tokens: 8});
    assert.equal(result.usage_partial, true);
    const saved = fs.readFileSync(path.join(checkout, "snapshot"), "utf8");
    assert.doesNotMatch(stdout + stderr + saved + JSON.stringify(result), /fixture-cursor-proxy-token|local-token|fixture-task-access|omit-this-|secondary disposal error/);
    const snapshot = JSON.parse(saved);
    assert.equal(snapshot.status, canceled ? "cancelled" : "failed");
    assert.ok(snapshot.items.some((item) => item.type === "notice" && item.text === result.error));
    const tools = Object.fromEntries(snapshot.items.filter((item) => item.type === "tool").map((item) => [item.id, item]));
    assert.equal(tools.pending.status, canceled ? "cancelled" : "interrupted");
    assert.match(tools.pending.input, /a \[REDACTED\]/);
    assert.equal(tools.unknown.status, tools.pending.status);
    assert.equal(tools.unknown.provider_status, "future_status");
    assert.equal(tools.passed.status, "passed");
    assert.match(tools.passed.input, /file\.txt/);
    assert.match(tools.passed.output, /some \[REDACTED\]/);
    assert.equal(tools.failed.status, "failed");
    assert.equal(tools.failed.truncated, true);
    assert.equal(tools.failed.output_streams[0].stream, "stderr");
    assert.match(tools.failed.output_streams[0].text, /Cannot read \[REDACTED\]/);
    const records = stdout.trim().split("\n").map((line) => JSON.parse(line));
    assert.ok(records.some((event) => event.id === "unknown" && event.status === tools.unknown.status && event.provider_status === "future_status"));
  }
});

test("review isolates the selected Grok Build variant and accounts for each turn", async (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "sp-cursor-review-"));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  for (const file of ["run.js", "checkout_fs.js"]) fs.copyFileSync(path.join(__dirname, file), path.join(dir, file));
  for (const file of ["activity_stream.js", "runner_credentials.js"]) {
    fs.copyFileSync(path.join(__dirname, "../../../components/runner", file), path.join(dir, file));
  }
  const script = `
    const assert = require("node:assert/strict");
    const { review } = require("../run");
    const model = { id: "model", params: [{id:"effort", value:"high"}], maxMode: false };
    const sdk = {
      Cursor: { configure() {}, models: {list: async () => [{id:model.id, variants:[model]}]} },
      JsonlLocalAgentStore: class {},
      createAgentPlatform: async () => ({ createAgent: async options => {
        assert.deepEqual(options.model, model);
        assert.deepEqual(options.tools, []);
        assert.deepEqual(options.mcpServers, {});
        assert.equal(options.mode, "plan");
        return {
          model, [Symbol.asyncDispose]: async () => {},
          send: async () => ({
            async *stream() {},
            wait: async () => ({status:"finished", result:"{}", model, usage:{inputTokens:10, cacheReadTokens:3, outputTokens:5}}),
          }),
        };
      }}),
    };
    review(() => sdk, "evidence", {model:"model",cursor_variant:"effort=high"})
      .then(result => assert.equal(result.text,"{}"));
  `;
  for (const stage of ["candidates", "verdicts"]) {
    const cwd = path.join(dir, stage);
    fs.mkdirSync(cwd);
    const child = spawn(process.execPath, ["-e", script], {
      cwd, stdio: "inherit", env: {SUPERPLANE_CURSOR_SUBSCRIPTION_PROXY: JSON.stringify({url:"http://localhost",credential:"fixture"})},
    });
    assert.equal((await once(child, "close"))[0], 0);
  }
  const state = JSON.parse(fs.readFileSync(path.join(dir, "cursor_usage.json")));
  assert.deepEqual(state.usage, {input_tokens:14, cache_read_input_tokens:6, output_tokens:10});
});
