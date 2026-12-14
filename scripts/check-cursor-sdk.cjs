#!/usr/bin/env node

const assert = require("node:assert/strict");
const { execFileSync } = require("node:child_process");
const { mkdtemp, rm } = require("node:fs/promises");
const { createRequire } = require("node:module");
const { tmpdir } = require("node:os");
const { dirname, join } = require("node:path");

const requireCursor = createRequire("/opt/cursor-sdk/package.json");

async function checkCursorSDK() {
  const { Agent, createAgentPlatform, JsonlLocalAgentStore, Cursor } =
    requireCursor("@cursor/sdk");
  assert.equal(
    typeof Agent?.create,
    "function",
    "Cursor Agent.create is unavailable",
  );
  assert.equal(
    typeof Cursor?.models?.list,
    "function",
    "Cursor.models.list is unavailable",
  );

  const storeDir = await mkdtemp(join(tmpdir(), "cursor-sdk-smoke-"));
  try {
    const platform = await createAgentPlatform({
      localStore: new JsonlLocalAgentStore(storeDir),
    });
    const { items } = await platform.listAgents();
    assert.deepEqual(items, [], "The new local agent store must be empty");
  } finally {
    await rm(storeDir, { recursive: true, force: true });
  }

  // Use the SDK's own binaries so tools on PATH cannot mask a missing platform package.
  const platformPackage = `@cursor/sdk-${process.platform}-${process.arch}`;
  const platformDir = dirname(
    requireCursor.resolve(`${platformPackage}/package.json`),
  );
  execFileSync(join(platformDir, "bin", "rg"), ["--version"], {
    timeout: 5000,
  });
  execFileSync(join(platformDir, "bin", "cursorsandbox"), ["--help"], {
    timeout: 5000,
  });

  const Parser = requireCursor(join(platformDir, "vendor", "tree-sitter"));
  const parser = new Parser();
  parser.setLanguage(
    requireCursor(join(platformDir, "vendor", "tree-sitter-bash")),
  );
  assert.equal(
    parser.parse("echo test").rootNode.hasError,
    false,
    "The Cursor Bash parser failed",
  );

  console.log(
    "Cursor SDK local store, agent and model APIs, and platform helpers are available.",
  );
}

checkCursorSDK().catch((error) => {
  console.error("Cursor SDK smoke check failed:", error.message);
  process.exitCode = 1;
});
