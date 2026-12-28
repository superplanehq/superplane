const assert = require("node:assert/strict");
const fs = require("node:fs");
const Module = require("node:module");

const credential = "fixture-proxy-credential";
const model = { id: "grok-test", params: [{ id: "effort", value: "high" }], maxMode: false };
const sdk = {
  Cursor: { configure() {}, models: { async list({ apiKey }) {
    assert.equal(process.env.CURSOR_BACKEND_URL, "http://localhost/session");
    assert.equal(apiKey, credential);
    assert.equal(process.env.GITHUB_TOKEN, undefined);
    return [{ id: model.id, variants: [{ params: [] }, { params: model.params }] }];
  } } },
  JsonlLocalAgentStore: class {},
  async createAgentPlatform() {
    return { async createAgent({ local, tools, mcpServers, model: selected }) {
      assert.deepEqual(selected, model);
      assert.deepEqual(tools, []);
      assert.deepEqual(mcpServers, {});
      assert.deepEqual(local.settingSources, []);
      assert.equal(fs.existsSync(`${local.cwd}/.git`), false);
      return { model, async [Symbol.asyncDispose]() {}, async send(prompt) {
        const locations = prompt.includes("@@ -3 +3 @@") ? [3, 12, 100] : [29];
        return { async *stream() {}, async wait() {
          return { status: "finished", model, usage: { inputTokens: 20 }, result: JSON.stringify({
            schema_version: 4, verdict: "fail", findings: locations.map(line => ({
              kind: "defect", severity: "high", topic: "correctness", file: "service.go", start_line: line,
              problem: `Restore validation at ${line}. ${credential}`, fix: "LOCAL: Restore the guard.",
            })),
          }) };
        } };
      } };
    } };
  },
};

const load = Module._load;
Module._load = function (name, ...args) {
  return name === "/opt/cursor-sdk/node_modules/@cursor/sdk" ? sdk : load.call(this, name, ...args);
};
