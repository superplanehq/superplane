"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");

const { createClient } = require("./client");
const registry = require("./registry");

function recordingFetch(calls, body = '{"tasks":[]}') {
  return async (url, init) => {
    calls.push({ url, method: init.method, body: init.body && JSON.parse(init.body) });
    return { ok: true, status: 200, text: async () => body };
  };
}

const env = {
  SUPERPLANE_BASE_URL: "https://superplane.example",
  SUPERPLANE_RUNNER_TOKEN: "runner-token",
};

function call(name, input, client) {
  return registry.findTool(name).handler(input, client);
}

function ownerFetch(calls) {
  return async (url, init) => {
    calls.push({ url, method: init.method, headers: init.headers, body: init.body && JSON.parse(init.body) });
    return { ok: true, status: 200, text: async () => '{"status":"assigned"}' };
  };
}

const ownerEnv = {
  SUPERPLANE_BASE_URL: "https://superplane.example/",
  SUPERPLANE_RUNNER_TOKEN: "runner-token",
};

test("list_tasks sends the page cursor with the original filters", async () => {
  const calls = [];
  const client = createClient(env, recordingFetch(calls));
  const beforeId = "32f98015-737f-4133-92dc-37053b74bfa0";

  await call("list_tasks", { state: [" Open ", "draft"], limit: 5, before_id: beforeId }, client);

  assert.equal(calls[0].method, "GET");
  const url = new URL(calls[0].url);
  assert.equal(url.pathname, "/api/v1/runner/tasks");
  assert.deepEqual(url.searchParams.getAll("state"), ["open", "draft"]);
  assert.equal(url.searchParams.get("limit"), "5");
  assert.equal(url.searchParams.get("before_id"), beforeId);
});

test("task label inputs reject a single string instead of splitting it into labels", async () => {
  const calls = [];
  const client = createClient(env, recordingFetch(calls));
  await assert.rejects(() => call("list_tasks", { labels: "security" }, client), /list of label names/);
  await assert.rejects(() => call("create_task", { title: "Fix", labels: "security" }, client), /list of label names/);
  await assert.rejects(() => call("update_task_labels", { add: "security" }, client), /list of label names/);
  await assert.rejects(() => call("update_task_labels", { add: [], remove: [] }, client), /at least one/);
  assert.equal(calls.length, 0);
});

test("create_task posts the title", async () => {
  const calls = [];
  const client = createClient(env, recordingFetch(calls, '{"id":"1","state":"draft"}'));

  await registry.findTool("create_task").handler({ title: " Ship it ", description: " Notes " }, client);

  assert.equal(calls[0].method, "POST");
  assert.equal(calls[0].url, "https://superplane.example/api/v1/runner/tasks");
  assert.deepEqual(calls[0].body, { title: "Ship it", description: "Notes" });

  await registry.findTool("create_task").handler({ title: "Ship it", origin: " https://alerts.example/1 " }, client);
  assert.deepEqual(calls[1].body, { title: "Ship it", description: "", origin: "https://alerts.example/1" });
  await registry.findTool("get_task").handler({ origin: "https://alerts.example/1" }, client);
  assert.equal(calls[2].url, "https://superplane.example/api/v1/runner/task/get?origin=https%3A%2F%2Falerts.example%2F1");
});

test("import_pull_request forwards explicit false", async () => {
  const calls = [];
  const client = createClient(env, recordingFetch(calls));
  const input = { pull_request_url: "https://github.com/acme/app/pull/42", line_id: "line-1", owner_from_pr: false };

  await call("import_pull_request", input, client);

  assert.deepEqual(calls[0].body, input);
});

test("list_tasks rejects a limit above 100", async () => {
  const client = createClient(env, recordingFetch([]));
  await assert.rejects(
    () => registry.findTool("list_tasks").handler({ limit: 101 }, client),
    /limit must be an integer from 1 to 100/,
  );
});

test("create_task counts an emoji as one character", async () => {
  const calls = [];
  const client = createClient(env, recordingFetch(calls, '{"id":"1","state":"draft"}'));
  const title = `${"a".repeat(255)}😀`;

  await registry.findTool("create_task").handler({ title }, client);

  assert.equal(calls[0].body.title, title);
  await assert.rejects(
    () => registry.findTool("create_task").handler({ title: `${title}b` }, client),
    /title must be at most 256 characters/,
  );
});

test("create_task requires a title", async () => {
  const client = createClient(env, recordingFetch([]));
  await assert.rejects(() => registry.findTool("create_task").handler({}, client), /title is required/);
});

test("close_task posts the result and defaults to an empty body", async () => {
  const calls = [];
  const client = createClient(env, recordingFetch(calls, '{"state":"closed"}'));

  await registry.findTool("close_task").handler({ result: " Rejected " }, client);
  await registry.findTool("close_task").handler({}, client);

  assert.equal(calls[0].url, "https://superplane.example/api/v1/runner/task/close");
  assert.deepEqual(calls[0].body, { result: "rejected" });
  assert.deepEqual(calls[1].body, {});
});

test("close_task passes the task to archive from a run with no task", async () => {
  const calls = [];
  const client = createClient(env, recordingFetch(calls, '{"state":"closed"}'));

  await registry.findTool("close_task").handler({ task: " SP-7 ", result: "archived" }, client);

  assert.deepEqual(calls[0].body, { task: "SP-7", result: "archived" });
  await assert.rejects(() => registry.findTool("close_task").handler({ task: " " }, client), /task must be a task id or key/);
});

test("close_task rejects an unknown result", async () => {
  const client = createClient(env, recordingFetch([]));
  await assert.rejects(
    () => registry.findTool("close_task").handler({ result: "merged" }, client),
    /result must be completed, rejected, failed, or archived/,
  );
});

test("suggest_task_owner posts normalized paths to the task route", async () => {
  const calls = [];
  const client = createClient(ownerEnv, ownerFetch(calls));
  const many = Array.from({ length: 12 }, (_, index) => `pkg/${index}`);

  await call("suggest_task_owner", { paths: [" pkg/payments ", "", ...many] }, client);
  await call("suggest_task_owner", {}, client);

  assert.equal(calls[0].url, "https://superplane.example/api/v1/runner/task/suggest-owners");
  assert.equal(calls[0].method, "POST");
  assert.equal(calls[0].headers.Authorization, "Bearer runner-token");
  assert.equal(calls[0].body.paths.length, 10);
  assert.equal(calls[0].body.paths[0], "pkg/payments");
  assert.deepEqual(calls[1].body, { paths: [] });
});

test("assign_task_owner puts the owner on the task route", async () => {
  const calls = [];
  const client = createClient(ownerEnv, ownerFetch(calls));

  await call("assign_task_owner", { user: "@mijat", reason: " You changed pkg/payments. " }, client);

  assert.equal(calls[0].url, "https://superplane.example/api/v1/runner/task/owner");
  assert.equal(calls[0].method, "PUT");
  assert.deepEqual(calls[0].body, { user: "@mijat", reason: "You changed pkg/payments." });
});

test("assign_task_owner can keep an existing owner", async () => {
  const calls = [];
  const client = createClient(ownerEnv, ownerFetch(calls));

  await call("assign_task_owner", { user: "mijat", only_if_unassigned: true }, client);

  assert.deepEqual(calls[0].body, { user: "mijat", only_if_unassigned: true });
});

test("assign_task_owner sends a call with no reason", async () => {
  const calls = [];
  const client = createClient(ownerEnv, ownerFetch(calls));

  await call("assign_task_owner", { user: "mijat" }, client);

  assert.deepEqual(calls[0].body, { user: "mijat" });
  assert.equal(Object.hasOwn(calls[0].body, "reason"), false);
});

test("assign_task_owner requires a user", async () => {
  const client = createClient(ownerEnv, ownerFetch([]));

  await assert.rejects(() => call("assign_task_owner", { reason: "Owns pkg." }, client), /user is required/);
});

test("the client requires the runner token", async () => {
  const client = createClient({ SUPERPLANE_BASE_URL: "https://superplane.example" }, ownerFetch([]));
  await assert.rejects(
    () => call("suggest_task_owner", {}, client),
    /runner credentials/,
  );
});

test("the client returns the backend message on an HTTP error", async () => {
  const client = createClient(env, async () => ({
    ok: false,
    status: 403,
    text: async () => "This run cannot use this tool\n",
  }));
  await assert.rejects(
    () => call("suggest_task_owner", {}, client),
    (error) => error.status === 403 && error.message === "This run cannot use this tool",
  );
});

test("the client stops a request that SuperPlane does not answer in time", async () => {
  const neverAnswers = (_url, init) =>
    new Promise((_resolve, reject) => {
      init.signal.addEventListener("abort", () => reject(init.signal.reason));
    });
  const client = createClient(env, neverAnswers, { request: 20, upload: 20 });

  await assert.rejects(
    () => call("suggest_task_owner", {}, client),
    /SuperPlane did not answer POST \/api\/v1\/runner\/task\/suggest-owners in 0.02s/,
  );
});

test("list_members reads the organization members", async () => {
  const calls = [];
  const client = createClient(env, recordingFetch(calls, '{"members":[]}'));

  await call("list_members", {}, client);

  assert.equal(calls[0].method, "GET");
  assert.equal(calls[0].url, "https://superplane.example/api/v1/runner/members");
});

test("get_task sends exactly one selector", async () => {
  const calls = [];
  const client = createClient(env, recordingFetch(calls, '{"key":"SP-42"}'));
  await call("get_task", { number: 42, repository: " acme/app " }, client);
  assert.equal(calls[0].method, "GET");
  assert.equal(calls[0].url, "https://superplane.example/api/v1/runner/task/get?number=42&repository=acme%2Fapp");
  for (const input of [{}, { task: "SP-1", commit: "abc1234" }, { repository: "acme/app" }, { number: 0 }]) {
    await assert.rejects(() => call("get_task", input, client), /Pass exactly one|positive integer/);
  }
  assert.equal(calls.length, 1);
});

test("move_task passes the task of a run with no task", async () => {
  const calls = [];
  const client = createClient(env, recordingFetch(calls, '{"stage":"done"}'));
  await call("move_task", { task: " SP-42 ", next: true }, client);
  assert.deepEqual(calls[0].body, { next: true, task: "SP-42" });
  await call("move_task", { stage: " Done " }, client);
  assert.deepEqual(calls[1].body, { stage: "Done" });
  await call("move_task", { previous: true }, client);
  assert.deepEqual(calls[2].body, { previous: true });
  await assert.rejects(() => call("move_task", { stage: "Done", previous: true }, client), /exactly one/);
  await assert.rejects(() => call("move_task", { task: " ", next: true }, client), /task must be/);
});

test("attach_task requires a task", async () => {
  const calls = [];
  const client = createClient(env, recordingFetch(calls, '{"stage":{"key":"custom-wait"}}'));
  await call("attach_task", { task: " SP-42 " }, client);
  assert.equal(calls[0].url, "https://superplane.example/api/v1/runner/task/attach");
  assert.deepEqual(calls[0].body, { task: "SP-42" });
  await assert.rejects(() => call("attach_task", {}, client), /task must be/);
  assert.equal(calls.length, 1);
});
