"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { test } = require("node:test");

test("restricted prompts read merge evidence outside the SDK's temporary overlay", async (t) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "cursor-task-"));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const repo = path.join(root, "repo");
  fs.mkdirSync(repo);
  fs.copyFileSync(require.resolve("./checkout_fs"), path.join(root, "checkout_fs.js"));
  const { checkoutFS } = require(path.join(root, "checkout_fs.js"));
  const view = checkoutFS(repo, { FileNotFoundError: class extends Error {}, WriteFailedError: class extends Error {} });
  const diff = path.join(root, "cursor-pr.diff");
  fs.writeFileSync(diff, "change");
  assert.equal(String(await view.read("/superplane-input/pr.diff")), "change");
  await assert.rejects(view.write("/superplane-input/pr.diff", "forged"));
  await assert.rejects(view.delete("/superplane-input/pr.diff"));

  fs.writeFileSync(path.join(root, "cursor-merge-confidence.snapshot"), "Base SHA: pinned");
  assert.equal(String(await view.read("/superplane-input/merge-confidence.snapshot")), "Base SHA: pinned");
  await assert.rejects(view.write("/superplane-input/merge-confidence.snapshot", "forged"));
  await assert.rejects(view.delete("/superplane-input/merge-confidence.snapshot"));

  const privateFile = path.join(root, "private");
  fs.writeFileSync(privateFile, "untouched");
  await assert.rejects(view.read("/superplane-input/../private"));
  fs.unlinkSync(diff);
  fs.symlinkSync(privateFile, diff);
  await assert.rejects(view.read("/superplane-input/pr.diff"));
  await assert.rejects(view.write("/superplane-input/pr.diff", "forged"));
  fs.unlinkSync(diff);
  fs.linkSync(privateFile, diff);
  await assert.rejects(view.read("/superplane-input/pr.diff"));
  assert.equal(fs.readFileSync(privateFile, "utf8"), "untouched");
});
