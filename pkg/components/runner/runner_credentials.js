"use strict";

const fs = require("node:fs");

function hasRunnerCredentials(env = process.env) {
  return Boolean(env.SUPERPLANE_RUNNER_TOKEN_FILE || env.SUPERPLANE_RUNNER_TOKEN);
}

// Read on every request: MCP servers and planning loops outlive individual tokens.
function readRunnerToken(env = process.env, legacyName = "SUPERPLANE_RUNNER_TOKEN") {
  const file = String(env.SUPERPLANE_RUNNER_TOKEN_FILE || "").trim();
  if (file) {
    try {
      const token = fs.readFileSync(file, "utf8").trim();
      if (token) return token;
    } catch {}
    throw new Error("SuperPlane runner credentials are unavailable");
  }
  const token = String(env[legacyName] || "").trim();
  if (!token) throw new Error("SuperPlane runner credentials are required");
  return token;
}

module.exports = { hasRunnerCredentials, readRunnerToken };
