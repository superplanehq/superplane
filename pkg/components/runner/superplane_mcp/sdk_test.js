"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const { superplane, SuperPlaneError } = require("./sdk");
const { createClient } = require("./client");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

test("a long-lived client reads rotated credentials and never falls back from a missing file", async (t) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "sp-credentials-"));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const file = path.join(root, "token");
  const env = {
    SUPERPLANE_BASE_URL: "https://superplane.test",
    SUPERPLANE_RUNNER_TOKEN_FILE: file,
    SUPERPLANE_RUNNER_TOKEN: "stale-token",
  };
  const tokens = [];
  const client = createClient(env, async (_url, init) => {
    tokens.push(init.headers.Authorization);
    return new Response("{}");
  });
  fs.writeFileSync(file, "first-token");
  await client.request("GET", "/api/v1/runner/tools");
  fs.writeFileSync(file, "second-token");
  await client.request("GET", "/api/v1/runner/tools");
  assert.deepEqual(tokens, ["Bearer first-token", "Bearer second-token"]);
  fs.unlinkSync(file);
  await assert.rejects(client.request("GET", "/api/v1/runner/tools"), /credential/i);
  assert.equal(tokens.length, 2);
});

function runEnvironment(t) {
  const previous = { ...process.env };
  process.env.SUPERPLANE_BASE_URL = "https://superplane.test";
  process.env.SUPERPLANE_RUNNER_TOKEN = "run-token";
  t.after(() => {
    process.env = previous;
  });
}

test("the SDK uses the run identity and returns the task API response", async (t) => {
  runEnvironment(t);
  t.mock.method(globalThis, "fetch", async (url, init) => {
    assert.equal(url, "https://superplane.test/api/v1/runner/tasks");
    assert.equal(init.headers.Authorization, "Bearer run-token");
    assert.deepEqual(JSON.parse(init.body), {
      title: "Review #42",
      description: "",
      origin: "https://example.com/42",
    });
    return new Response(JSON.stringify({ key: "SP-42", created: false }));
  });
  assert.deepEqual(
    await superplane.tasks.create({
      title: "Review #42",
      origin: "https://example.com/42",
    }),
    { key: "SP-42", created: false },
  );
  await assert.rejects(
    superplane.tasks.create({}),
    (error) =>
      error instanceof SuperPlaneError &&
      error.code === "invalid_input" &&
      !error.retryable,
  );
});

test("disabling task labels rejects labeled operations without retrying an unfiltered request", async (t) => {
  runEnvironment(t);
  const requests = t.mock.method(globalThis, "fetch", async (url, init) => {
    if (url.endsWith("/tasks") && !JSON.parse(init.body || "{}").labels) {
      return new Response("{}");
    }
    return new Response("Not found", { status: 404 });
  });
  const labels = ["security"];
  for (const request of [
    () => superplane.tasks.listLabels(),
    () => superplane.tasks.updateLabels({ add: labels }),
    () => superplane.tasks.list({ labels }),
    () => superplane.tasks.create({ title: "Triage", labels }),
  ]) {
    await assert.rejects(request, { code: "not_found", retryable: false });
  }
  assert.equal(requests.mock.callCount(), 4);
});

test("all linked PR methods preserve selectors and concurrency inputs", async (t) => {
  runEnvironment(t);
  const requests = [];
  t.mock.method(globalThis, "fetch", async (url, init) => {
    requests.push({
      url,
      method: init.method,
      body: init.body && JSON.parse(init.body),
    });
    return new Response('{"status":"ok"}');
  });
  const selected = { pull_request_id: "linked-pr" };
  const cases = [
    ["listReviewCandidates", "review-candidates", selected],
    [
      "ensureReviewers",
      "reviewers",
      {
        ...selected,
        reviewers: [{ id: 42, login: "reviewer" }],
        expected_head_sha: "head",
      },
    ],
    ["addComment", "comments", { ...selected, body: "Ready for review." }],
    ["close", "close", selected],
    [
      "merge",
      "merge",
      { ...selected, method: "squash", expected_head_sha: "head" },
    ],
  ];
  for (const [method, route, input] of cases) {
    assert.deepEqual(await superplane.pullRequests[method](input), {
      status: "ok",
    });
    assert.deepEqual(requests.pop(), {
      url: `https://superplane.test/api/v1/runner/task/pull-requests/${route}`,
      method: "POST",
      body: input,
    });
  }
  await superplane.tasks.importPullRequest({
    pull_request_url: "https://github.com/acme/repo/pull/1",
    line_id: "line",
    owner_from_pr: true,
  });
  assert.deepEqual(requests.pop(), {
    url: "https://superplane.test/api/v1/runner/tasks/import-pull-request",
    method: "POST",
    body: {
      pull_request_url: "https://github.com/acme/repo/pull/1",
      line_id: "line",
      owner_from_pr: true,
    },
  });
});

test("the SDK turns API failures into stable typed errors without retrying", async (t) => {
  runEnvironment(t);
  let status = 403;
  const fetchMock = t.mock.method(
    globalThis,
    "fetch",
    async () => new Response("Request failed", { status }),
  );
  const cases = [
    [400, "invalid_input", false],
    [401, "unauthorized", false],
    [403, "forbidden", false],
    [404, "not_found", false],
    [409, "conflict", false],
    [429, "rate_limited", true],
    [502, "provider_error", false],
    [503, "unavailable", true],
    [504, "timeout", true],
  ];
  for (const [httpStatus, code, retryable] of cases) {
    status = httpStatus;
    await assert.rejects(
      superplane.pullRequests.list(),
      (error) =>
        error instanceof SuperPlaneError &&
        error.code === code &&
        error.retryable === retryable &&
        error.status === status,
    );
  }
  assert.equal(fetchMock.mock.callCount(), cases.length);
});

test("transport failures distinguish an unavailable server from a request timeout", async () => {
  const env = {
    SUPERPLANE_BASE_URL: "https://superplane.test",
    SUPERPLANE_RUNNER_TOKEN: "token",
  };
  const unreachable = createClient(env, async () => {
    throw new TypeError("Connection failed");
  });
  await assert.rejects(
    unreachable.request("GET", "/api/v1/runner/tasks"),
    (error) =>
      error instanceof SuperPlaneError &&
      error.code === "unavailable" &&
      error.retryable,
  );
  const stalled = createClient(
    env,
    (_url, { signal }) =>
      new Promise((_resolve, reject) => {
        signal.addEventListener("abort", () => reject(signal.reason), {
          once: true,
        });
      }),
    { request: 5, upload: 5 },
  );
  await assert.rejects(
    stalled.request("GET", "/api/v1/runner/tasks"),
    (error) =>
      error instanceof SuperPlaneError &&
      error.code === "timeout" &&
      error.retryable,
  );
  await assert.rejects(
    createClient({}).request("GET", "/api/v1/runner/tasks"),
    (error) =>
      error instanceof SuperPlaneError &&
      error.code === "unauthorized" &&
      !error.retryable,
  );
});

test("reading an image in a script does not satisfy the model inspection requirement", async (t) => {
  runEnvironment(t);
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "sp-sdk-"));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  process.env.SUPERPLANE_TASK_DIR = root;
  fs.writeFileSync(
    path.join(root, "image.png"),
    Buffer.from(
      "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/l9sAAAAASUVORK5CYII=",
      "base64",
    ),
  );
  const fetchMock = t.mock.method(globalThis, "fetch", async () => {
    throw new Error("Upload must not start");
  });
  const image = await superplane.artifacts.get({ path: "image.png" });
  assert.ok(image.content.some((block) => block.type === "image"));
  await assert.rejects(
    superplane.artifacts.add({ type: "file", path: "image.png" }),
    (error) =>
      error instanceof SuperPlaneError && error.code === "invalid_input",
  );
  assert.equal(fetchMock.mock.callCount(), 0);
});

for (const task of ["task-42", ""]) {
  test(`the ready-to-use client reads the current task (${task || "workspace run"})`, async (t) => {
    runEnvironment(t);
    process.env.SUPERPLANE_TASK_ID = task;
    const fetchMock = t.mock.method(globalThis, "fetch", async (url, init) => {
      assert.equal(
        url,
        "https://superplane.test/api/v1/runner/task/get?task=task-42",
      );
      assert.equal(init.headers.Authorization, "Bearer run-token");
      return new Response(JSON.stringify({ id: task, title: "Current task" }));
    });
    assert.deepEqual(
      await superplane.tasks.getCurrent(),
      task ? { id: task, title: "Current task" } : null,
    );
    assert.equal(fetchMock.mock.callCount(), task ? 1 : 0);
  });
}

test("integration methods use the run token without connection credentials", async (t) => {
  runEnvironment(t);
  const calls = [];
  t.mock.method(globalThis, "fetch", async (url, init) => {
    calls.push({
      url,
      authorization: init.headers.Authorization,
      body: JSON.parse(init.body),
    });
    return new Response(JSON.stringify({ id: "provider-result" }));
  });
  for (const [provider, method, input] of [
    ["github", "getIssue", { repository: "acme/api", issueNumber: "42" }],
    ["github", "updateRelease", { repository: "acme/api", tagName: "v1", draft: false }],
    [
      "github",
      "createIssueComment",
      { repository: "acme/api", issueNumber: "42", body: "Ready" },
    ],
    ["jira", "getIssue", { project: "ENG", issueKey: "ENG-1" }],
    ["jira", "updateIssue", { project: "ENG", issueKey: "ENG-1", labels: [], notifyUsers: false }],
    [
      "jira",
      "createIssue",
      { project: "ENG", issueType: "Task", summary: "Test" },
    ],
  ]) {
    assert.deepEqual(await superplane[provider][method](input), {
      id: "provider-result",
    });
    assert.deepEqual(calls.pop(), {
      url: `https://superplane.test/api/v1/runner/integrations/${provider}/actions/${method}`,
      authorization: "Bearer run-token",
      body: input,
    });
  }
  await assert.rejects(
    superplane.github.getIssue(null),
    (error) =>
      error instanceof SuperPlaneError && error.code === "invalid_input",
  );
});
