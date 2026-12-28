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
        const locations = prompt.includes("completeFirstBatch") ? [3] : prompt.includes("@@ -3 +3 @@") ? [3, 12, 100] : [29];
        const findings = locations.map(line => ({
          kind: "defect", severity: "high", topic: "correctness", file: "service.go", start_line: line,
          problem: `Restore validation at ${line}. ${credential} /callback?token=fixture-value`,
          fix: "LOCAL: Restore the guard. /callback?token=fixture-value",
        }));
        if (prompt.includes("incompleteBatch")) delete findings[0].kind;
        if (prompt.includes("-deletedFunction()")) findings.splice(0, findings.length, {
          ...findings[0], file: "deleted.go", start_line: 0, problem: "The deleted function is still called.",
        });
        const fileWithMissingGuard = prompt.match(/^File: (.+)\n@@[^\n]*\n\+1 const missingGuard/m);
        if (fileWithMissingGuard) findings.push({
          ...findings[0], file: JSON.parse(fileWithMissingGuard[1]), start_line: 1, problem: "Restore the missing guard.",
        });
        return { async *stream() {}, async wait() {
          return { status: "finished", model, usage: { inputTokens: 20 },
            result: prompt.includes("malformedBatch") ? "{invalid" :
              "```json\n" + JSON.stringify({ schema_version: 4, verdict: "fail", findings }) + "\n```" };
        } };
      } };
    } };
  },
};

const load = Module._load;
Module._load = function (name, ...args) {
  return name === "/opt/cursor-sdk/node_modules/@cursor/sdk" ? sdk : load.call(this, name, ...args);
};
