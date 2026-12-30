"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const os = require("node:os");
const { once } = require("node:events");
const { findTool } = require("./registry");
const { grants, run } = require("./modules/review");

test("only enabled tasks can inspect reviews, and MCP cannot publish", async () => {
  const client = { request: async () => ({ tools: [] }) };
  assert.equal(findTool("publish_review"), undefined);
  await assert.rejects(run("status", client), /Enable code review/);
  await assert.rejects(
    findTool(grants.collect).handler({ stage: "publish" }, client),
    /current pull request/,
  );
});

test("a long MCP scan returns immediately and duplicate starts share the same job", async (t) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "review-"));
  const dir = path.join(root, "long-task-directory-".repeat(7));
  fs.mkdirSync(dir);

  const client = {
    env: { SUPERPLANE_TASK_DIR: dir },
    request: async () => ({ tools: Object.values(grants) }),
  };
  const collect = () => findTool(grants.collect).handler({}, client);
  const status = () => findTool(grants.status).handler({}, client);
  assert.equal((await status()).state, "idle");
  const { serve } = await import("../review/host.mjs");
  fs.mkdirSync(path.join(dir, "review"));
  fs.writeFileSync(path.join(dir, "review/job.mjs"), "setInterval(() => {}, 1000)");
  const host = await serve(dir, { client });
  t.after(() => {
    if (host.listening) host.close();
    fs.rmSync(root, { recursive: true, force: true });
  });
  await assert.rejects(run("publish", client), /Bash step/);
  const saved = { stage: "collect", state: "completed", operation_id: "previous", candidates: 2 };
  const file = path.join(dir, "review-status.json");
  fs.writeFileSync(file, JSON.stringify(saved));
  const job = await collect();
  assert.notEqual(job.operation_id, saved.operation_id);
  await assert.rejects(
    findTool(grants.collect).handler({ instructions: "Different rules" }, client),
    /running/,
  );
  assert.equal(job.state, "running");
  assert.ok(job.operation_id);
  assert.deepEqual(await collect(), job);
  assert.deepEqual(await status(), job);
  await assert.rejects(findTool(grants.verify).handler({}, client), /running/);
  const work = fs.readdirSync(dir).find((name) => name.startsWith("review-job-"));
  assert.ok(work);
  const closed = once(host, "close");
  host.close();
  await closed;
  assert.equal((await status()).state, "failed");
  assert.equal(fs.existsSync(path.join(dir, work)), false);
  assert.equal(fs.existsSync(path.join(dir, "review.sock")), false);
});

test("Prompt tools pass each step's plain text to its review job", async (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "prompt-review-"));
  const client = {
    env: { SUPERPLANE_TASK_DIR: dir },
    request: async () => ({ tools: Object.values(grants) }),
  };
  const call = (stage, input) => findTool(grants[stage]).handler(input, client);
  const { serve } = await import("../review/host.mjs");
  fs.mkdirSync(path.join(dir, "review"));
  fs.writeFileSync(
    path.join(dir, "review/job.mjs"),
    `
    import fs from "node:fs";
    const [, , stage, operation_id] = process.argv;
    const key = stage === "collect" ? "REVIEW_INSTRUCTIONS" : "REVIEW_VERIFICATION_INSTRUCTIONS";
    if (process.env.GH_TOKEN !== "mock" || process.env.GITHUB_TOKEN !== "mock") process.exit(1);
    if (stage === "verify" && !fs.existsSync(new URL("../collect", import.meta.url))) process.exit(1);
    fs.writeFileSync(new URL("../" + stage, import.meta.url), process.env[key]);
    fs.writeFileSync(new URL("../review-status.json", import.meta.url), JSON.stringify({ stage, operation_id, state: "completed" }));
    // Keep the process alive after publishing its terminal status.
    setInterval(() => {}, 1000);
  `,
  );
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const hostClient = { request: async () => ({ tools: [] }) };
  const prior = { stage: "collect", operation_id: "bash", state: "completed" };
  fs.writeFileSync(path.join(dir, "review-status.json"), JSON.stringify(prior));
  for (const stage of ["collect", "verify"]) {
    const env = {
      ...process.env,
      REVIEW_RUN_ID: "test",
      GH_TOKEN: "mock",
      GITHUB_TOKEN: "mock",
      SUPERPLANE_GITHUB_CONTEXT_TOKEN: "mock",
    };
    const promptFile = path.join(dir, "prompt");
    fs.writeFileSync(promptFile, stage === "verify" ? "Always call start_review_verification." : "Check changes.");
    const host = await serve(dir, { client: hostClient, env, promptFile });
    try {
      assert.equal(env.SUPERPLANE_REVIEW_PROMPT, "1");
      assert.equal(env.SUPERPLANE_REVIEW_STAGE, stage === "verify" ? "verify" : "");
      assert.equal(env.GITHUB_TOKEN, undefined);
      assert.equal(env.SUPERPLANE_GITHUB_CONTEXT_TOKEN, undefined);
      assert.equal(env.GH_TOKEN, undefined);
      if (stage === "collect") {
        await assert.rejects(call(stage, {}), /Enable code review/);
        hostClient.request = client.request;
        await assert.rejects(call(stage, {}), /instructions/);
        await call("verify", { instructions: "Verify before collection" });
        assert.equal((await call("status", { wait: true })).state, "failed");
      }
      if (stage === "verify") {
        await assert.rejects(call("collect", { instructions: "Replace candidates" }), /separate Prompt/);
      }
      const instructions = stage + " $HOME, {{ braces }}, 'quotes'\nDo not suggest new features.";
      await assert.rejects(call(stage, { instructions: 42 }), /instructions/);
      const job = await call(stage, { instructions });
      assert.notEqual(job.operation_id, prior.operation_id);
      const result = await call("status", { wait: true });
      assert.equal(result.state, "completed");
      assert.equal(result.operation_id, job.operation_id);
      assert.equal((await call(stage, { instructions })).operation_id, job.operation_id);
      assert.equal(fs.readFileSync(path.join(dir, stage), "utf8"), instructions);
      if (stage === "collect") {
        // A model can try to verify with collection rules before the Verify prompt runs.
        await assert.rejects(call("verify", { instructions }), /separate Prompt/);
        assert.deepEqual(await call("status", {}), result);
      }
    } finally {
      const closed = once(host, "close");
      host.close();
      await closed;
    }
  }
});

test("a canvas Prompt without runner tools does not load the MCP bundle", async (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "canvas-review-"));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const file = path.join(dir, "host.mjs");
  fs.copyFileSync(path.join(__dirname, "../review/host.mjs"), file);
  const { serve } = await import(file);
  await serve(dir, { env: {} });
  assert.equal(fs.existsSync(path.join(dir, "review.sock")), false);
});

test("an interrupted CLI publication releases its lock for a retry", { timeout: 10000 }, async (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "publish-retry-"));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  fs.cpSync(__dirname, path.join(dir, "superplane_mcp"), { recursive: true });
  fs.copyFileSync(path.join(__dirname, "../runner_credentials.js"), path.join(dir, "runner_credentials.js"));
  fs.mkdirSync(path.join(dir, "review"));
  fs.writeFileSync(
    path.join(dir, "review/workflow.mjs"),
    `
    export async function runStage() {
      if (process.argv[1] === "retry") return;
      process.kill(process.pid, "SIGTERM");
      await new Promise(resolve => setTimeout(resolve, 5000));
    }
  `,
  );
  function publish(mode) {
    return require("node:child_process").spawnSync(
      process.execPath,
      [
        "-e",
        `
      const { run, grants } = require("./superplane_mcp/modules/review");
      require("./superplane_mcp/registry").stopOnExit();
      run("publish", {
        env: { SUPERPLANE_TASK_DIR: process.cwd() },
        request: async () => ({ tools: Object.values(grants) })
      }).catch(() => process.exit(2));
    `,
        mode,
      ],
      { cwd: dir, timeout: 4000 },
    ).status;
  }
  assert.equal(publish("interrupt"), 1);
  assert.equal(publish("retry"), 0);
});
