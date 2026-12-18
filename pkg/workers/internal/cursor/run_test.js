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
const expected = { id: "native-model", params: [{id: "thinking", value: "high"}], maxMode: true };
const credential = "fixture-cursor-proxy-token";
const scenario = process.argv[3];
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
    return [{id: "native-model", variants: [{params: []}, {isDefault: true, params: expected.params, isMaxMode: true}]}];
  } } },
  createAgentPlatform: async () => ({
    createAgent: (options) => agent(options, false),
    resumeAgent: (id, options) => { assert.equal(id, "local-agent"); return agent(options, true); },
  }),
};
function agent(options, resumed) {
  assert.deepEqual(options.model, expected);
  assert.equal(options.apiKey, credential);
  assert.equal(options.mode, "agent");
  assert.deepEqual(options.local.settingSources, []);
  assert.deepEqual(Object.keys(options.mcpServers), ["superplane_global"]);
  assert.equal(options.mcpServers.superplane_global.env.CURSOR_BACKEND_URL, undefined);
  assert.equal(options.tools.includes("shell"), false);
  return {
    model: expected, agentId: "local-agent",
    [Symbol.asyncDispose]: async () => {},
    async send(prompt, send) {
      assert.deepEqual(send.model, expected);
      assert.equal(send.mode, "agent");
      assert.deepEqual(send.mcpServers, options.mcpServers);
      let stop;
      const canceled = new Promise((resolve) => { stop = resolve; });
      return {
        async *stream() {
          if (scenario === "cancel") {
            const keepAlive = setInterval(() => {}, 1000);
            try { process.send("running"); await canceled; } finally { clearInterval(keepAlive); }
            return;
          }
          if (scenario === "provider-error") throw new Error(credential);
          assert.equal(prompt, resumed ? "second" : "first");
          assert.equal((await options.local.fs.stat("/.superplane/private")).kind, "missing");
          await assert.rejects(options.local.fs.read("/outside-link"), FileNotFoundError);
          const text = String(await options.local.fs.read("/fixture.txt"));
          assert.equal(text, resumed ? "first-shell" : "initial");
          await options.local.fs.write("/fixture.txt", resumed ? text + "-second" : "first");
          yield { type: "assistant", message: {content: [{type: "text", text: credential}]} };
        },
        async cancel() { fs.writeFileSync("canceled", "yes"); stop(); },
        async wait() {
          return {status: scenario === "cancel" ? "cancelled" : "finished",
            model: scenario === "mismatch" ? {id: "another-model"} : expected,
            result: "Done " + credential, usage: {inputTokens: 3, outputTokens: 7, reasoningTokens: 2} };
        },
      };
    },
  };
}
require("./run").runPrompt(() => sdk, process.argv[2], "native-model",
  {url: "http://127.0.0.1:12345/session", credential}).then((code) => { process.exitCode = code; });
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
  for (const name of ["activity_stream.js", "runner_credentials.js"]) fs.copyFileSync(path.join(runnerAssets, name), path.join(task, name));
  fs.writeFileSync(path.join(task, "fixture.js"), fixture);
  fs.writeFileSync(path.join(task, "workspace_mcp.json"), JSON.stringify({servers: [{name: "restricted", disabledTools: ["delete_everything"], url: "http://localhost"}]}));
  fs.symlinkSync(path.join(task, "fixture.js"), path.join(checkout, "outside-link"));
  fs.mkdirSync(path.join(checkout, ".superplane"));
  fs.writeFileSync(path.join(checkout, ".superplane", "private"), "hidden");
  const resultFile = path.join(root, "result.json");

  async function prompt(text, scenario) {
    const promptPath = path.join(task, "prompt");
    fs.writeFileSync(promptPath, text);
    const child = spawn(process.execPath, [path.join(task, "fixture.js"), promptPath, scenario], {
      cwd: checkout, stdio: ["ignore", "pipe", "pipe", "ipc"],
      env: {...process.env, SUPERPLANE_TASK_DIR: task, SUPERPLANE_RESULT_FILE: resultFile,
        CURSOR_API_BASE_URL: "http://untrusted.test", CURSOR_BACKEND_URL: "http://untrusted.test",
        SUPERPLANE_RUNNER_TOKEN_FILE: path.join(root, "tool-token")},
    });
    t.after(() => child.kill("SIGKILL"));
    let output = "";
    child.stdout.on("data", (chunk) => { output += chunk; });
    child.stderr.on("data", (chunk) => { output += chunk; });
    if (scenario === "cancel") child.once("message", () => child.kill("SIGTERM"));
    const [exit] = await once(child, "close");
    const result = JSON.parse(fs.readFileSync(resultFile, "utf8"));
    assert.doesNotMatch(output + JSON.stringify(result), /fixture-cursor-proxy-token/);
    return {exit, result};
  }

  const reset = () => {
    fs.writeFileSync(path.join(checkout, "fixture.txt"), "initial");
    fs.writeFileSync(path.join(task, "prompt_count"), "0");
    fs.rmSync(path.join(task, "cursor_usage.json"), {force: true});
  };
  reset();
  assert.equal((await prompt("first", "ok")).exit, 0);
  const shell = spawn("bash", ["-c", "printf -- '-shell' >> fixture.txt"], {cwd: checkout});
  assert.equal((await once(shell, "exit"))[0], 0);
  assert.deepEqual(await prompt("second", "ok"), {exit: 0, result: {
    type: "result", model: "native-model", is_error: false, result: "Done [REDACTED]",
    usage: {input_tokens: 6, output_tokens: 10, reasoning_tokens: 4},
  }});
  assert.equal(fs.readFileSync(path.join(checkout, "fixture.txt"), "utf8"), "first-shell-second");

  const failedAfterSuccess = await prompt("third", "provider-error");
  assert.equal(failedAfterSuccess.exit, 1);
  assert.equal(failedAfterSuccess.result.is_error, true);
  assert.deepEqual(failedAfterSuccess.result.usage, {input_tokens: 6, output_tokens: 10, reasoning_tokens: 4});

  for (const [scenario, error] of [["cancel", /canceled/], ["provider-error", /could not run/], ["mismatch", /different model/]]) {
    reset();
    const failed = await prompt("first", scenario);
    assert.equal(failed.exit, 1);
    assert.equal(failed.result.is_error, true);
    assert.match(failed.result.error, error);
  }
  assert.equal(fs.readFileSync(path.join(checkout, "canceled"), "utf8"), "yes");
});
