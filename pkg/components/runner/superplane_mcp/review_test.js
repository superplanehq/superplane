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
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "review-"));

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
  const host = await serve(dir);
  t.after(() => {
    if (host.listening) host.close();
    fs.rmSync(dir, { recursive: true, force: true });
  });
  await assert.rejects(run("publish", client), /Bash step/);
  const saved = { stage: "collect", state: "completed", operation_id: "previous", candidates: 2 };
  const file = path.join(dir, "review-status.json");
  fs.writeFileSync(file, JSON.stringify(saved));
  assert.deepEqual(await collect(), saved);
  fs.rmSync(file);
  const job = await collect();
  assert.equal(job.state, "running");
  assert.ok(job.operation_id);
  assert.deepEqual(await collect(), job);
  assert.deepEqual(await status(), job);
  await assert.rejects(findTool(grants.verify).handler({}, client), /running/);
  const closed = once(host, "close");
  host.close();
  await closed;
  assert.equal((await status()).state, "failed");
});
