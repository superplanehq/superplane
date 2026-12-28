"use strict";

const assert = require("node:assert/strict");
const { spawnSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const test = require("node:test");

const { createClient } = require("./superplane_mcp/client");
const registry = require("./superplane_mcp/registry");
const { main, parseCommand } = require("./task_cli");

async function recordScreenshot(file, taskEnv) {
  await registry.findTool("get_artifact").handler(
    { path: file },
    createClient(taskEnv, async () => {
      throw new Error("fetch must not run");
    }),
  );
}

async function readUpload(options) {
  const chunks = [];
  for await (const chunk of options.body) chunks.push(chunk);
  return Buffer.concat(chunks);
}

const env = {
  SUPERPLANE_BASE_URL: "https://app.example",
  SUPERPLANE_RUNNER_TOKEN: "token",
};

test("integration commands discover permissions and preserve JSON inputs and results", async (t) => {
  const file = path.join(fs.mkdtempSync(path.join(os.tmpdir(), "sp-actions-")), "input.json");
  t.after(() => fs.rmSync(path.dirname(file), { recursive: true, force: true }));
  const input = { project: "ENG", issueKey: "ENG-1", labels: [], notifyUsers: false };
  fs.writeFileSync(file, JSON.stringify(input));
  const calls = [];
  const fetchImpl = async (url, options) => {
    if (url.endsWith("/tools")) return new Response(JSON.stringify({ tools: ["jira_update_issue"] }));
    calls.push({ url, body: JSON.parse(options.body) });
    return new Response(JSON.stringify({ key: "ENG-1" }));
  };
  let output = "";
  let errors = "";
  const out = { write: (value) => { output += value; } };
  const err = { write: (value) => { errors += value; } };
  assert.equal(await main(["integrations", "list"], env, fetchImpl, out, err), 0);
  assert.deepEqual(JSON.parse(output).map((action) => action.name), ["jira.updateIssue"]);
  output = "";
  assert.equal(await main(["integrations", "describe", "jira.updateIssue"], env, fetchImpl, out, err), 0);
  assert.equal(JSON.parse(output).inputSchema.properties.notifyUsers.type, "boolean");
  for (const flags of [["--file", file], ["--json", JSON.stringify(input)]]) {
    output = "";
    assert.equal(await main(["integrations", "call", "jira.updateIssue", ...flags], env, fetchImpl, out, err), 0);
    assert.deepEqual(JSON.parse(output), { key: "ENG-1" });
    assert.deepEqual(calls.at(-1), { url: "https://app.example/api/v1/runner/integrations/jira/actions/updateIssue", body: input });
  }
  for (const args of [
    ["call", "github.createIssue", "--json", "{}"],
    ["call", "jira.updateIssue", "--json", "null"],
    ["call", "jira.updateIssue", "--json", "{}", "--file", file],
  ]) assert.equal(await main(["integrations", ...args], env, fetchImpl, out, err), 1);
  assert.equal(calls.length, 2);
  assert.ok(errors);
});

async function assertIntegrationDispatch(provider, cases) {
  const toolNames = cases.map(([, name]) => name);
  const calls = [];
  const resultForMethod = new Map(cases.map(([method, , , result]) => [method, result]));
  const fetchImpl = async (url, options) => {
    assert.equal(options.headers.Authorization, "Bearer token");
    if (url.endsWith("/tools")) return new Response(JSON.stringify({ tools: toolNames }));
    calls.push({ url, body: JSON.parse(options.body) });
    return new Response(JSON.stringify(resultForMethod.get(url.split("/").at(-1))));
  };
  const { sdk } = require("./superplane_mcp/modules/integrations");
  const { createHandler } = require("./superplane_mcp/server");
  const client = createClient(env, fetchImpl);
  const superplane = sdk(() => client);
  const mcp = createHandler({ client });
  const replies = [];
  const transport = {
    sendResult: (_id, result) => replies.push(result),
    sendError: (_id, _code, message) => assert.fail(message),
  };
  await mcp({ id: 1, method: "tools/list" }, transport);
  assert.deepEqual(replies.pop().tools.map(({ name }) => name).sort(), [...toolNames].sort());
  let output = "";
  const stdout = { write: (value) => { output += value; } };
  const stderr = { write: (value) => assert.fail(value) };
  assert.equal(await main(["integrations", "list"], env, fetchImpl, stdout, stderr), 0);
  assert.deepEqual(JSON.parse(output).map(({ name }) => name).sort(), cases.map(([method]) => `${provider}.${method}`).sort());
  for (const [method, name, input, expected] of cases) {
    const action = `${provider}.${method}`;
    output = "";
    assert.equal(await main(["integrations", "describe", action], env, fetchImpl, stdout, stderr), 0);
    assert.equal(JSON.parse(output).toolName, name);
    output = "";
    const sdkResult = await superplane[provider][method](input);
    assert.equal(await main(["integrations", "call", action, "--json", JSON.stringify(input)], env, fetchImpl, stdout, stderr), 0);
    await mcp({ id: 2, method: "tools/call", params: { name, arguments: input } }, transport);
    assert.deepEqual(sdkResult, expected);
    assert.deepEqual(JSON.parse(output), sdkResult);
    assert.deepEqual(replies.pop().structuredContent, { result: sdkResult });
    assert.deepEqual(calls.splice(0), Array(3).fill({ url: `https://app.example/api/v1/runner/integrations/${provider}/actions/${method}`, body: input }));
  }
}

test("Slack SDK, CLI, and MCP use the same action inputs and results", async () => {
  await assertIntegrationDispatch("slack", [
    ["sendTextMessage", "slack_send_text_message", { channel: "C42", text: "Ready" }, { channel: "C42", ts: "1700.000001", message: { text: "Ready" } }],
    ["waitForButtonClick", "slack_wait_for_button_click", { channel: "C42", message: "Approve?", buttons: [{ name: "Yes", value: "yes" }] }, { operationId: "handoff", state: "pending", channel: "C42", ts: "1700.000002" }],
    ["getInteraction", "slack_get_interaction", { operationId: "handoff" }, { operationId: "handoff", state: "completed", value: "yes" }],
  ]);
});

test("GitLab SDK, CLI, and MCP use the same action inputs and results", async () => {
  await assertIntegrationDispatch("gitlab", [
    ["updateIssue", "gitlab_update_issue", { project: "42", issueIid: "7", body: "", assignees: [] }, { iid: 7, description: "", assignees: [] }],
    ["deleteRelease", "gitlab_delete_release", { project: "42", tagName: "v1", deleteTag: false }, { tag_name: "v1", tag_deleted: false }],
    ["runPipeline", "gitlab_run_pipeline", { project: "42", ref: "main" }, { project: "42", pipeline: "8", web_url: "https://gitlab.example/p/-/pipelines/8", status: "pending" }],
    ["getPipeline", "gitlab_get_pipeline", { project: "42", pipeline: "8" }, { id: 8, status: "failed" }],
    ["cancelJob", "gitlab_cancel_job", { project: "42", jobId: "8" }, { id: 8, status: "canceling" }],
  ]);
});

test("task PR commands use guarded endpoints and keep reviewer identities", async (t) => {
  const file = path.join(fs.mkdtempSync(path.join(os.tmpdir(), "sp-pr-")), "reviewers.json");
  t.after(() => fs.rmSync(path.dirname(file), { recursive: true, force: true }));
  fs.writeFileSync(file, JSON.stringify([{ id: 7, login: "reviewer" }]));
  const cases = [
    { args: ["review-candidates"], route: "review-candidates", input: {} },
    { args: ["ensure-reviewers", "--reviewers-file", file, "--expected-head-sha", "head"], route: "reviewers", input: { reviewers: [{ id: 7, login: "reviewer" }], expected_head_sha: "head" } },
    { args: ["close", "--pull-request-id", "pr-1"], route: "close", input: { pull_request_id: "pr-1" } },
    { args: ["merge", "--method", "squash", "--expected-head-sha", "head"], route: "merge", input: { method: "squash", expected_head_sha: "head" } },
  ];
  for (const { args, route, input } of cases) {
    let calls = 0;
    const code = await main(["task", "pr", ...args], env, async (url, options) => {
      calls++;
      assert.equal(url, `https://app.example/api/v1/runner/task/pull-requests/${route}`);
      assert.deepEqual(JSON.parse(options.body), input);
      return new Response(JSON.stringify({ status: "ok" }));
    }, { write() {} }, { write(message) { assert.fail(message); } });
    assert.equal(code, 0);
    assert.equal(calls, 1);
  }
});


test("superplane task artifact add-link attaches the url and label", async () => {
  const requests = [];
  const fetchImpl = async (_url, options) => {
    const body = JSON.parse(options.body);
    requests.push(body);
    return {
      ok: true,
      status: 201,
      text: async () => JSON.stringify({ url: body.url }),
    };
  };
  let stdout = "";
  const out = { write: (chunk) => { stdout += chunk; } };
  const err = { write() {} };

  let code = await main(
    ["task", "artifact", "add-link", "--url", "https://staging.example.com", "--name", "Staging", "--key", "staging"],
    env,
    fetchImpl,
    out,
    err,
  );
  assert.equal(code, 0);
  assert.equal(stdout, "https://staging.example.com\n");

  code = await main(
    ["task", "artifact", "add-link", "--url", "https://preview.example.com", "--title", "Preview"],
    env,
    fetchImpl,
    out,
    err,
  );
  assert.equal(code, 0);
  assert.deepEqual(requests, [
    { url: "https://staging.example.com", title: "Staging", key: "staging" },
    { url: "https://preview.example.com", title: "Preview", key: "" },
  ]);
});

test("superplane task artifact add-markdown attaches a markdown file", async () => {
  const file = path.join(os.tmpdir(), `preview-login-${process.pid}.md`);
  fs.writeFileSync(file, "Email: demo@operately.dev\n\nPassword: preview-demo-1\n");
  const requests = [];
  let stdout = "";
  const code = await main(
    ["task", "artifact", "add-markdown", "--file", file, "--name", "Preview login", "--key", "preview-login"],
    env,
    async (url, options) => {
      requests.push({ url, body: JSON.parse(options.body) });
      return {
        ok: true,
        status: 201,
        text: async () => JSON.stringify({ title: "Preview login" }),
      };
    },
    { write: (chunk) => { stdout += chunk; } },
    { write() {} },
  );
  fs.unlinkSync(file);
  assert.equal(code, 0);
  assert.equal(stdout, "Preview login\n");
  assert.equal(requests[0].url, "https://app.example/api/v1/runner/task/markdown");
  assert.deepEqual(requests[0].body, {
    body: "Email: demo@operately.dev\n\nPassword: preview-demo-1",
    title: "Preview login",
    key: "preview-login",
  });
});

test("superplane task artifact add-markdown reports a missing file", async () => {
  let stderr = "";
  const code = await main(
    ["task", "artifact", "add-markdown", "--file", "missing-preview-login.md"],
    env,
    async () => {
      throw new Error("fetch must not run");
    },
    { write() {} },
    { write: (chunk) => { stderr += chunk; } },
  );
  assert.equal(code, 1);
  assert.match(stderr, /cannot read missing-preview-login.md/);
});

test("superplane task artifact add-file uploads an image from the evidence directory", async () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "task-artifact-"));
  const evidence = path.join(taskDir, "evidence");
  fs.mkdirSync(evidence);
  const file = path.join(evidence, "login.png");
  fs.writeFileSync(file, "png-bytes");
  const taskEnv = { ...env, SUPERPLANE_TASK_DIR: taskDir };
  let blocked = "";
  const blockedCode = await main(
    ["task", "artifact", "add-file", "--file", file, "--name", "Login"],
    taskEnv,
    async () => {
      throw new Error("fetch must not run");
    },
    { write() {} },
    { write: (chunk) => { blocked += chunk; } },
  );
  assert.equal(blockedCode, 1);
  assert.match(blocked, /call get_artifact before add_artifact/);

  let inspected = "";
  const inspectCode = await main(
    ["task", "artifact", "get", "--path", file],
    taskEnv,
    async () => {
      throw new Error("fetch must not run");
    },
    { write: (chunk) => { inspected += chunk; } },
    { write() {} },
  );
  assert.equal(inspectCode, 0);
  assert.equal(JSON.parse(inspected).filename, "login.png");
  assert.equal(fs.existsSync(path.join(taskDir, "visual-evidence-inspections.json")), false);

  const stillBlocked = await main(
    ["task", "artifact", "add-file", "--file", file, "--name", "Login"],
    taskEnv,
    async () => {
      throw new Error("fetch must not run");
    },
    { write() {} },
    { write() {} },
  );
  assert.equal(stillBlocked, 1);
  await recordScreenshot(file, taskEnv);

  const requests = [];
  let stdout = "";
  const code = await main(
    ["task", "artifact", "add-file", "--file", file, "--name", "Login"],
    taskEnv,
    async (url, options) => {
      await readUpload(options);
      requests.push({ url, headers: options.headers });
      return {
        ok: true,
        status: 201,
        text: async () => JSON.stringify({ title: "Login", file_id: "file-1" }),
      };
    },
    { write: (chunk) => { stdout += chunk; } },
    { write() {} },
  );
  fs.rmSync(taskDir, { recursive: true, force: true });
  assert.equal(code, 0);
  assert.equal(stdout, "Login\n");
  assert.equal(requests[0].url, "https://app.example/api/v1/runner/task/artifacts");
  assert.equal(requests[0].headers["Content-Type"], "image/png");
  assert.equal(requests[0].headers["X-SuperPlane-Artifact-Title"], "Login");
  assert.equal(requests[0].headers.Authorization, "Bearer token");
  assert.equal(requests[0].headers["X-SuperPlane-Artifact-Key"], undefined);
});

test("superplane task artifact add-file uploads a video poster and the video", async () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "task-artifact-"));
  const evidence = path.join(taskDir, "evidence");
  fs.mkdirSync(evidence);
  const poster = path.join(evidence, "login.png");
  const video = path.join(evidence, "login.webm");
  fs.writeFileSync(poster, "png-bytes");
  fs.writeFileSync(video, "webm-bytes");
  const taskEnv = { ...env, SUPERPLANE_TASK_DIR: taskDir };
  await recordScreenshot(poster, taskEnv);

  const requests = [];
  let stdout = "";
  const code = await main(
    ["task", "artifact", "add-file", "--file", video, "--poster", poster, "--name", "Login"],
    taskEnv,
    async (_url, options) => {
      await readUpload(options);
      requests.push(options.headers);
      const title = decodeURIComponent(options.headers["X-SuperPlane-Artifact-Title"]);
      return {
        ok: true,
        status: 201,
        text: async () => JSON.stringify({ title }),
      };
    },
    { write: (chunk) => { stdout += chunk; } },
    { write() {} },
  );
  fs.rmSync(taskDir, { recursive: true, force: true });
  assert.equal(code, 0);
  assert.equal(stdout, "Login\n");
  assert.equal(requests.length, 2);
  assert.equal(requests[0]["Content-Type"], "image/png");
  assert.equal(requests[0]["X-SuperPlane-Artifact-Title"], "Login%20poster");
  assert.equal(requests[1]["Content-Type"], "video/webm");
  assert.equal(requests[1]["X-SuperPlane-Artifact-Title"], "Login");
  assert.equal(requests[1]["X-SuperPlane-Artifact-Key"], undefined);
});

test("superplane task artifact add-file rejects a poster for an image", async () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "task-artifact-"));
  const evidence = path.join(taskDir, "evidence");
  fs.mkdirSync(evidence);
  const file = path.join(evidence, "login.png");
  const poster = path.join(evidence, "other.png");
  fs.writeFileSync(file, "png-bytes");
  fs.writeFileSync(poster, "png-bytes");
  let stderr = "";
  const code = await main(
    ["task", "artifact", "add-file", "--file", file, "--poster", poster],
    { ...env, SUPERPLANE_TASK_DIR: taskDir },
    async () => {
      throw new Error("fetch must not run");
    },
    { write() {} },
    { write: (chunk) => { stderr += chunk; } },
  );
  fs.rmSync(taskDir, { recursive: true, force: true });
  assert.equal(code, 1);
  assert.match(stderr, /posterPath is only supported for video artifacts/);
});

test("superplane task artifact add-file rejects a file outside the task directory", async () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "task-artifact-"));
  const outside = path.join(fs.mkdtempSync(path.join(os.tmpdir(), "outside-")), "login.png");
  fs.writeFileSync(outside, "png-bytes");
  let stderr = "";
  const code = await main(
    ["task", "artifact", "add-file", "--file", outside],
    { ...env, SUPERPLANE_TASK_DIR: taskDir },
    async () => {
      throw new Error("fetch must not run");
    },
    { write() {} },
    { write: (chunk) => { stderr += chunk; } },
  );
  fs.rmSync(taskDir, { recursive: true, force: true });
  assert.equal(code, 1);
  assert.match(stderr, /path must be inside the task directory/);
});

test("superplane task artifact add is not a command", () => {
  const result = spawnSync(process.execPath, [path.join(__dirname, "task_cli.js"), "task", "artifact", "add"], {
    encoding: "utf8",
  });
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /add-link/);
  assert.match(result.stderr, /add-markdown/);
  assert.match(result.stderr, /add-file/);
  assert.doesNotMatch(result.stderr, /task artifact add --url/);
});

test("task move rejects missing and contradictory destinations before a request", async () => {
  for (const argv of [["task", "move"], ["task", "move", "--next", "--stage", "done"], ["task", "move", "--next", "--previous"], ["task", "move", "--stage"]]) {
    let stderr = "";
    const code = await main(
      argv,
      env,
      async () => {
        throw new Error("fetch must not run");
      },
      { write() {} },
      { write: (chunk) => { stderr += chunk; } },
    );
    assert.equal(code, 1, argv.join(" "));
    assert.match(stderr, /stage|next/);
  }
});

test("task move sends both modes through the runner API and prints the result", async () => {
  for (const [flags, body] of [
    [["--stage", "custom-review"], {stage: "custom-review"}],
    [["--column", "custom-review"], {stage: "custom-review"}],
    [["--previous"], {previous: true}],
    [["--next"], {next: true}],
    [["--task", "SP-42", "--next"], {next: true, task: "SP-42"}],
  ]) {
    let stdout = "";
    const result = {id: "task-1", from_stage: "implement", stage: "custom-review", state: "open"};
    const code = await main(["task", "move", ...flags], env, async (url, options) => {
      assert.equal(url, "https://app.example/api/v1/runner/task/move");
      assert.equal(options.method, "POST");
      assert.deepEqual(JSON.parse(options.body), body);
      return {ok: true, status: 200, text: async () => JSON.stringify(result)};
    }, {write: chunk => {stdout += chunk;}}, {write() {}});
    assert.equal(code, 0);
    assert.deepEqual(JSON.parse(stdout), result);
  }
});

test("task help lists a command for every global tool", async () => {
  let stdout = "";
  const grants = async () => new Response(JSON.stringify({tools: ["list_task_labels", "update_task_labels"]}));
  const code = await main(["task", "--help"], env, grants, { write: (chunk) => { stdout += chunk; } }, { write() {} });
  assert.equal(code, 0);
  for (const line of [
    "superplane task members",
    "superplane task owner suggest",
    "superplane task owner assign",
    "superplane task list",
    "superplane task label list",
    "superplane task label update",
    "superplane task get",
    "superplane task create",
    "superplane task close",
    "superplane task plan",
    "superplane task evidence unavailable",
    "superplane task artifact list",
    "superplane task artifact get",
    "superplane task artifact add-link",
    "superplane task artifact add-markdown",
    "superplane task artifact add-file",
    "superplane task artifact remove",
    "superplane task check report",
    "superplane task check list",
    "superplane task check add",
    "superplane task check remove",
    "superplane task pr open",
    "superplane task pr list",
    "superplane task move",
    "superplane task attach",
  ]) {
    assert.match(stdout, new RegExp(line));
  }
});

test("task help hides labels when the server removes the grants", async () => {
  let stdout = "";
  const grants = async () => new Response(JSON.stringify({tools: ["list_tasks", "create_task"]}));
  const code = await main(["task", "--help"], env, grants, { write: (chunk) => { stdout += chunk; } }, { write() {} });
  assert.equal(code, 0);
  assert.match(stdout, /superplane task create/);
  assert.doesNotMatch(stdout, /task label |--label/);
});

test("task attach sends the task through the runner API", async () => {
  let stdout = "";
  const code = await main(["task", "attach", "--task", "SP-42"], env, async (url, options) => {
    assert.equal(url, "https://app.example/api/v1/runner/task/attach");
    assert.deepEqual(JSON.parse(options.body), {task: "SP-42"});
    return {ok: true, status: 200, text: async () => '{"stage":{"key":"custom-wait"}}'};
  }, {write: chunk => {stdout += chunk;}}, {write() {}});
  assert.equal(code, 0);
  assert.deepEqual(JSON.parse(stdout), {stage: {key: "custom-wait"}});
});

test("each global tool command calls that tool", async () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "task-cli-"));
  const specFile = path.join(taskDir, "spec.md");
  const scoresFile = path.join(taskDir, "scores.json");
  const attemptsFile = path.join(taskDir, "attempts.json");
  const attachment = path.join(taskDir, "attachments", "shot.png");
  fs.writeFileSync(specFile, "# Spec\n");
  fs.writeFileSync(
    scoresFile,
    JSON.stringify({
      clarity: { score: 2, summary: "Clear enough." },
      complexity: { score: 2, summary: "Small change." },
      verifiability: { score: 2, summary: "A test covers it." },
    }),
  );
  fs.writeFileSync(
    attemptsFile,
    JSON.stringify([
      { type: "preview", command: "open preview", outcome: "no preview" },
      { type: "playwright", command: "npx playwright", outcome: "no browser" },
    ]),
  );
  fs.mkdirSync(path.dirname(attachment), { recursive: true });
  fs.writeFileSync(
    attachment,
    Buffer.from(
      "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==",
      "base64",
    ),
  );
  const taskEnv = {
    ...env,
    SUPERPLANE_TASK_DIR: taskDir,
  };
  const calls = [];
  const fetchImpl = async (url, options) => {
    calls.push({
      url,
      method: options.method,
      authorization: options.headers.Authorization,
      body: options.body ? JSON.parse(options.body) : undefined,
    });
    return { ok: true, status: 200, text: async () => "{}" };
  };
  const cases = [
    {
      argv: ["task", "members"],
      method: "GET",
      url: "https://app.example/api/v1/runner/members",
    },
    {
      argv: ["task", "owner", "suggest", "--path", "pkg/a", "--path", "pkg/b"],
      method: "POST",
      url: "https://app.example/api/v1/runner/task/suggest-owners",
      body: { paths: ["pkg/a", "pkg/b"] },
    },
    {
      argv: ["task", "owner", "assign", "--user", "ada", "--reason", "Owns payments.", "--only-if-unassigned"],
      method: "PUT",
      url: "https://app.example/api/v1/runner/task/owner",
      body: { user: "ada", reason: "Owns payments.", only_if_unassigned: true },
    },
    {
      argv: ["task", "list", "--state", "open", "--state", "draft", "--label", "fix", "--label", "docs", "--limit", "5"],
      method: "GET",
      url: "https://app.example/api/v1/runner/tasks?state=open&state=draft&label=fix&label=docs&limit=5",
    },
    {
      argv: ["task", "create", "--title", "Slow query", "--description", "The daily report query.", "--label", "slow query"],
      method: "POST",
      url: "https://app.example/api/v1/runner/tasks",
      body: { title: "Slow query", description: "The daily report query.", labels: ["slow query"] },
    },
    {
      argv: ["task", "label", "list", "--search", "slow query", "--limit", "2", "--offset", "1"],
      method: "GET",
      url: "https://app.example/api/v1/runner/task/labels?search=slow+query&limit=2&offset=1",
    },
    {
      argv: ["task", "label", "update", "--task", "SP-7", "--add", "db", "--add", "query", "--remove", "slow query"],
      method: "PATCH",
      url: "https://app.example/api/v1/runner/task/labels",
      body: { task: "SP-7", add: ["db", "query"], remove: ["slow query"] },
    },
    {
      argv: ["task", "import-pull-request", "--pull-request", "https://github.com/acme/app/pull/42", "--line", "line-1"],
      method: "POST",
      url: "https://app.example/api/v1/runner/tasks/import-pull-request",
      body: { pull_request_url: "https://github.com/acme/app/pull/42", line_id: "line-1" },
    },
    {
      argv: ["task", "import-pull-request", "--pull-request", "https://github.com/acme/app/pull/42", "--line", "line-1", "--owner-from-pr"],
      method: "POST",
      url: "https://app.example/api/v1/runner/tasks/import-pull-request",
      body: { pull_request_url: "https://github.com/acme/app/pull/42", line_id: "line-1", owner_from_pr: true },
    },
    {
      argv: ["task", "close", "--result", "rejected"],
      method: "POST",
      url: "https://app.example/api/v1/runner/task/close",
      body: { result: "rejected" },
    },
    {
      argv: ["task", "close", "--task", "SP-7", "--result", "archived"],
      method: "POST",
      url: "https://app.example/api/v1/runner/task/close",
      body: { task: "SP-7", result: "archived" },
    },
    {
      argv: ["task", "plan", "--file", specFile, "--scores", scoresFile],
      method: "PUT",
      url: "https://app.example/api/v1/runner/task/plan",
      body: {
        spec: "# Spec",
        scores: {
          clarity: { score: 2, summary: "Clear enough." },
          complexity: { score: 2, summary: "Small change." },
          verifiability: { score: 2, summary: "A test covers it." },
        },
      },
    },
    {
      argv: ["task", "artifact", "remove", "--name", "Staging"],
      method: "DELETE",
      url: "https://app.example/api/v1/runner/task/artifacts",
      body: { title: "Staging" },
    },
    {
      argv: ["task", "artifact", "list", "--type", "link"],
      method: "GET",
      url: "https://app.example/api/v1/runner/task/artifacts?type=link",
    },
    {
      argv: ["task", "artifact", "get", "--key", "staging"],
      method: "GET",
      url: "https://app.example/api/v1/runner/task/artifact?key=staging",
    },
    {
      argv: ["task", "check", "report", "--check", "Risk", "--score", "4", "--summary", "The change is small."],
      method: "POST",
      url: "https://app.example/api/v1/runner/task/merge-checks",
      body: { check: "risk", score: 4, summary: "The change is small." },
    },
    {
      argv: ["task", "check", "list", "--task", "SP-1"],
      method: "GET",
      url: "https://app.example/api/v1/runner/checks?task=SP-1",
    },
    {
      argv: [
        "task", "check", "add", "--key", "coverage", "--name", "Coverage", "--score", "4",
        "--max-score", "5", "--level", "positive", "--reason", "Tests cover the change.",
      ],
      method: "POST",
      url: "https://app.example/api/v1/runner/task/checks",
      body: {
        checks: [{ key: "coverage", name: "Coverage", score: 4, max_score: 5, level: "positive", reason: "Tests cover the change." }],
      },
    },
    {
      argv: ["task", "check", "remove", "--key", "coverage", "--key", "latency"],
      method: "DELETE",
      url: "https://app.example/api/v1/runner/task/checks",
      body: { keys: ["coverage", "latency"] },
    },
    {
      argv: ["task", "pr", "list"],
      method: "GET",
      url: "https://app.example/api/v1/runner/task/pull-requests",
    },
  ];

  for (const item of cases) {
    calls.length = 0;
    let stderr = "";
    const code = await main(item.argv, taskEnv, fetchImpl, { write() {} }, { write: (chunk) => { stderr += chunk; } });
    assert.equal(code, 0, `${item.argv.join(" ")}\n${stderr}`);
    assert.equal(calls.length, 1, item.argv.join(" "));
    assert.equal(calls[0].method, item.method);
    assert.equal(calls[0].url, item.url);
    assert.equal(calls[0].authorization, "Bearer token");
    assert.deepEqual(calls[0].body, item.body);
  }

  calls.length = 0;
  let local = "";
  const unavailable = await main(
    ["task", "evidence", "unavailable", "--reason", "No browser.", "--attempts", attemptsFile],
    taskEnv,
    fetchImpl,
    { write: (chunk) => { local += chunk; } },
    { write() {} },
  );
  assert.equal(unavailable, 0);
  assert.equal(calls.length, 0);
  assert.equal(JSON.parse(local).status, "unavailable");

  local = "";
  const attachmentCode = await main(
    ["task", "artifact", "get", "--path", attachment],
    taskEnv,
    fetchImpl,
    { write: (chunk) => { local += chunk; } },
    { write() {} },
  );
  fs.rmSync(taskDir, { recursive: true, force: true });
  assert.equal(attachmentCode, 0);
  assert.equal(calls.length, 0);
  assert.equal(JSON.parse(local).mimeType, "image/png");
});

test("superplane task pr open reads the body file and resolves the directory", () => {
  const bodyFile = path.join(os.tmpdir(), `pr-body-${process.pid}.md`);
  fs.writeFileSync(bodyFile, "Why the change exists.\n");
  const { command, input } = parseCommand([
    "task", "pr", "open", "--title", "Change web", "--body-file", bodyFile, "--directory", "context/acme/web", "--draft",
  ]);
  const prepared = command.prepare(input);
  fs.rmSync(bodyFile, { force: true });

  assert.equal(command.tool, "open_pull_request");
  assert.deepEqual(prepared, {
    title: "Change web",
    body: "Why the change exists.\n",
    directory: path.resolve("context/acme/web"),
    draft: true,
  });
});

test("superplane task check list uses SUPERPLANE_TASK_ID when --task is omitted", async () => {
  const urls = [];
  const fetchImpl = async (url) => {
    urls.push(url);
    return { ok: true, status: 200, text: async () => "{}" };
  };
  const quiet = { write() {} };

  assert.equal(await main(["task", "check", "list"], { ...env, SUPERPLANE_TASK_ID: "12" }, fetchImpl, quiet, quiet), 0);
  assert.equal(
    await main(["task", "check", "list", "--task", "SP-3"], { ...env, SUPERPLANE_TASK_ID: "12" }, fetchImpl, quiet, quiet),
    0,
  );
  assert.deepEqual(urls, [
    "https://app.example/api/v1/runner/checks?task=12",
    "https://app.example/api/v1/runner/checks?task=SP-3",
  ]);

  let stderr = "";
  const code = await main(["task", "check", "list"], env, fetchImpl, quiet, { write: (chunk) => { stderr += chunk; } });
  assert.equal(code, 1);
  assert.match(stderr, /usage: superplane task check list \[--task TASK\]/);
});

test("task move reports an API error with a nonzero exit code", async () => {
  let stderr = "";
  const code = await main(
    ["task", "move", "--next"],
    env,
    async () => ({ok: false, status: 409, text: async () => "Calling run has no current task stage"}),
    { write() {} },
    { write: (chunk) => { stderr += chunk; } },
  );
  assert.equal(code, 1);
  assert.match(stderr, /Calling run has no current task stage/);
});

test("task get sends one selector to the runner API", async () => {
  for (const [flags, query] of [
    [["--task", "SP-42"], "task=SP-42"],
    [["--pull-request", "https://github.com/acme/app/pull/42"], "pull_request=https%3A%2F%2Fgithub.com%2Facme%2Fapp%2Fpull%2F42"],
    [["--number", "42", "--repository", "acme/app"], "number=42&repository=acme%2Fapp"],
    [["--commit", "0123abc"], "commit=0123abc"],
  ]) {
    let requested = "";
    const code = await main(["task", "get", ...flags], env, async (url) => {
      requested = url;
      return {ok: true, status: 200, text: async () => JSON.stringify({key: "SP-42"})};
    }, {write() {}}, {write() {}});
    assert.equal(code, 0, flags.join(" "));
    assert.equal(requested, `https://app.example/api/v1/runner/task/get?${query}`);
  }
  for (const flags of [[], ["--task", "SP-42", "--commit", "0123abc"], ["--repository", "acme/app"]]) {
    const code = await main(["task", "get", ...flags], env, async () => {
      throw new Error("fetch must not run");
    }, {write() {}}, {write() {}});
    assert.equal(code, 1, flags.join(" "));
  }
});
