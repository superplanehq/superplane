"use strict";

// Preload in the adapter and task CLI. Keep Git, tool dispatch and the runner
// client real, with no requests to either Cursor or SuperPlane.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const { execFileSync } = require("node:child_process");
const Module = require("node:module");
const task = process.env.SUPERPLANE_TASK_DIR;
const published = path.join(task, "published.json");
const tools = JSON.parse(process.env.TEST_TOOLS);

global.fetch = async (url, { headers, method, body }) => {
  assert.equal(headers.Authorization, "Bearer test-token");
  if (url === "http://127.0.0.1:1/api/v1/runner/tools") return Response.json({ tools });
  assert.equal(url, "http://127.0.0.1:1/api/v1/runner/task/pull-requests");
  if (method === "POST") {
    fs.writeFileSync(published, body);
    return Response.json(JSON.parse(body));
  }
  assert.equal(method, "GET");
  assert.ok(tools.includes("list_pull_requests"));
  return Response.json({ pull_requests: [JSON.parse(fs.readFileSync(published, "utf8"))] });
};

async function createAgent({ model, local, tools, mcpServers }) {
  const expected = { id: "native", params: [], maxMode: false };
  assert.deepEqual(model, expected);
  return {
    model, agentId: "fixture",
    async send(_prompt, options) {
      assert.deepEqual(options.model, expected);
      assert.ok(tools.includes("shell") && tools.includes("mcp") && !local.fs);
      execFileSync("git", ["switch", "-c", "feature"], { cwd: local.cwd });
      fs.writeFileSync(path.join(local.cwd, "proof.txt"), "proof-of-edit");
      const server = mcpServers.superplane_global;
      const client = require(path.join(task, "superplane_mcp/client")).createClient(server.env);
      const handle = require(server.args[0]).createHandler({ client });
      const params = { name: "open_pull_request", arguments: { title: "Change" } };
      await handle({ id: 1, method: "tools/call", params }, {
        sendError(id, code, message) { assert.fail(message); },
        sendResult(id, result) { assert.ok(!result.isError, result.content[0].text); },
      });
      return { async *stream() {}, wait: async () => ({ status: "finished", model }) };
    },
  };
}

const load = Module._load;
Module._load = function (id, ...args) {
  if (id !== "/opt/cursor-sdk/node_modules/@cursor/sdk") return load.call(this, id, ...args);
  return {
    Cursor: { configure() {}, models: { list: async () => [{ id: "native", variants: [
      { isDefault: true, isMaxMode: true, params: [{ id: "thinking", value: "high" }] },
    ] }] } },
    JsonlLocalAgentStore: class {},
    createAgentPlatform: async () => ({ createAgent }),
  };
};
