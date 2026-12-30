"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");

const { createHandler } = require("./server");

function fakeClient(allowed, calls = []) {
  return {
    request: async (method, path, body) => {
      calls.push({ method, path, body });
      if (path === "/api/v1/runner/tools") {
        if (allowed instanceof Error) throw allowed;
        return { tools: allowed };
      }
      return { status: "ok", path };
    },
  };
}

function recorder() {
  const replies = [];
  return {
    replies,
    sendResult: (id, result) => replies.push({ id, result }),
    sendError: (id, code, message) => replies.push({ id, error: { code, message } }),
  };
}

test("tools/list shows only the tools that the backend allows", async () => {
  const transport = recorder();
  const handle = createHandler({ client: fakeClient(["suggest_task_owner"]) });

  await handle({ id: 1, method: "tools/list" }, transport);

  assert.deepEqual(
    transport.replies[0].result.tools.map((tool) => tool.name),
    ["suggest_task_owner"],
  );
});

test("a managed review prompt can only call granted review tools", async () => {
  const client = fakeClient(["start_review_collection", "start_review_verification", "get_review_status", "suggest_task_owner"]);
  client.env = { SUPERPLANE_REVIEW_PROMPT: "1", SUPERPLANE_REVIEW_STAGE: "collect" };
  const transport = recorder();
  const handle = createHandler({ client });
  await handle({ id: 1, method: "tools/list" }, transport);
  assert.deepEqual(
    transport.replies[0].result.tools.map((tool) => tool.name),
    ["start_review_collection", "get_review_status"],
  );
  const [collect, status] = transport.replies[0].result.tools;
  assert.deepEqual(collect.inputSchema.required, ["instructions"]);
  assert.equal(status.inputSchema.required, undefined);
  await handle({ id: 2, method: "tools/call", params: { name: "suggest_task_owner" } }, transport);
  assert.equal(transport.replies[1].error.code, -32601);
  await handle({ id: 3, method: "tools/call", params: { name: collect.name } }, transport);
  assert.equal(transport.replies[2].result.isError, true);
  assert.match(transport.replies[2].result.content[0].text, /instructions/);
});

test("task label inputs follow current read and write grants across discovery refreshes", async () => {
  const allowed = ["list_tasks", "create_task"];
  const transport = recorder();
  const handle = createHandler({ client: fakeClient(allowed) });
  async function schemas() {
    await handle({ id: 1, method: "tools/list" }, transport);
    return Object.fromEntries(transport.replies.pop().result.tools.map((tool) => [tool.name, tool.inputSchema.properties]));
  }
  const disabled = await schemas();
  assert.equal(disabled.list_tasks.labels, undefined);
  assert.equal(disabled.create_task.labels, undefined);
  allowed.push("list_task_labels");
  const read = await schemas();
  assert.equal(read.list_tasks.labels.type, "array");
  assert.equal(read.create_task.labels, undefined);
  allowed.push("update_task_labels");
  assert.equal((await schemas()).create_task.labels.type, "array");
  allowed.splice(2);
  assert.deepEqual(await schemas(), disabled);
});

test("integration tools expose typed inputs and wrap array and null results", async () => {
  const transport = recorder();
  const calls = [];
  const handle = createHandler({ client: {
    request: async (method, path, body) => {
      if (path === "/api/v1/runner/tools") return { tools: ["github_add_issue_label", "github_find_pull_request", "jira_update_issue"] };
      calls.push({ method, path, body });
      return path.endsWith("addIssueLabel") ? [{ id: 1, name: "ready" }] : null;
    },
  }});
  await handle({ id: 1, method: "tools/list" }, transport);
  const definitions = transport.replies[0].result.tools;
  assert.equal(definitions.length, 3);
  const jira = definitions.find((tool) => tool.name === "jira_update_issue");
  assert.equal(jira.inputSchema.properties.notifyUsers.type, "boolean");
  assert.equal(jira.inputSchema.additionalProperties, false);
  assert.equal(jira.outputSchema.properties.result.properties.key.type, "string");
  const input = { repository: "acme/api", issueNumber: "42", labels: ["ready"] };
  await handle({ id: 2, method: "tools/call", params: { name: "github_add_issue_label", arguments: input } }, transport);
  assert.deepEqual(transport.replies[1].result.structuredContent, { result: [{ id: 1, name: "ready" }] });
  assert.deepEqual(calls[0], { method: "POST", path: "/api/v1/runner/integrations/github/actions/addIssueLabel", body: input });
  await handle({ id: 3, method: "tools/call", params: { name: "github_find_pull_request", arguments: { repository: "acme/api", head: "topic" } } }, transport);
  assert.deepEqual(transport.replies[2].result.structuredContent, { result: null });
  await handle({ id: 4, method: "tools/call", params: { name: "github_create_issue" } }, transport);
  assert.equal(transport.replies[3].error.code, -32601);
  assert.equal(calls.length, 2);
});

test("tools/list fails on a failed lookup and retries on the next request", async () => {
  const lookups = [new Error("Service Unavailable"), ["suggest_task_owner"]];
  const client = {
    request: async () => {
      const next = lookups.shift();
      if (next instanceof Error) throw next;
      return { tools: next };
    },
  };
  const transport = recorder();
  const handle = createHandler({ client });

  await assert.rejects(handle({ id: 1, method: "tools/list" }, transport), /Service Unavailable/);
  await handle({ id: 2, method: "tools/list" }, transport);

  assert.deepEqual(
    transport.replies[0].result.tools.map((tool) => tool.name),
    ["suggest_task_owner"],
  );
});

test("tools/call rejects a hidden tool and runs an allowed tool", async () => {
  const calls = [];
  const transport = recorder();
  const handle = createHandler({ client: fakeClient(["suggest_task_owner"], calls) });

  await handle(
    { id: 1, method: "tools/call", params: { name: "assign_task_owner", arguments: { user: "u", reason: "r" } } },
    transport,
  );
  await handle({ id: 2, method: "tools/call", params: { name: "suggest_task_owner", arguments: {} } }, transport);
  await handle({ id: 3, method: "tools/call", params: { name: "drop_database", arguments: {} } }, transport);

  assert.equal(transport.replies[0].error.code, -32601);
  assert.equal(transport.replies[1].result.structuredContent.path, "/api/v1/runner/task/suggest-owners");
  assert.equal(transport.replies[2].error.code, -32601);
  assert.equal(calls.filter((call) => call.path === "/api/v1/runner/task/owner").length, 0);
  assert.equal(calls.filter((call) => call.path === "/api/v1/runner/tools").length, 1);
});

test("tools/call returns a backend error as a tool error", async () => {
  const transport = recorder();
  const client = {
    request: async (_method, path) => {
      if (path === "/api/v1/runner/tools") return { tools: ["assign_task_owner"] };
      throw new Error("Task is closed or archived");
    },
  };
  const handle = createHandler({ client });

  await handle(
    { id: 1, method: "tools/call", params: { name: "assign_task_owner", arguments: { user: "u", reason: "r" } } },
    transport,
  );

  assert.equal(transport.replies[0].result.isError, true);
  assert.equal(transport.replies[0].result.content[0].text, "Task is closed or archived");
});

test("tools/call returns a tool error when a tool does not finish in time and keeps serving", async () => {
  const transport = recorder();
  const stuck = { definition: { name: "stuck_tool" }, handler: () => new Promise(() => {}) };
  const quick = { definition: { name: "quick_tool" }, handler: async () => ({ status: "ok" }) };
  const handle = createHandler({
    client: fakeClient(["stuck_tool", "quick_tool"]),
    tools: [stuck, quick],
    prepare: () => {},
    toolCallTimeoutMs: 20,
  });

  await handle({ id: 1, method: "tools/call", params: { name: "stuck_tool", arguments: {} } }, transport);
  await handle({ id: 2, method: "tools/call", params: { name: "quick_tool", arguments: {} } }, transport);

  assert.equal(transport.replies[0].result.isError, true);
  assert.match(transport.replies[0].result.content[0].text, /stuck_tool did not finish/);
  assert.equal(transport.replies[1].result.structuredContent.status, "ok");
});

test("initialize names the global server", async () => {
  const transport = recorder();
  await createHandler({ client: fakeClient([]) })({ id: 1, method: "initialize" }, transport);
  assert.equal(transport.replies[0].result.serverInfo.name, "superplane_global");
});
