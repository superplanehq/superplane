"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const { execFile, spawnSync } = require("node:child_process");
const fs = require("node:fs");
const http = require("node:http");
const os = require("node:os");
const path = require("node:path");
const { promisify } = require("node:util");
const {
  FOLLOW_UP_CMD_INDEX_BASE,
  IDLE_TIMEOUT_MS,
  MAX_ATTACHMENT_BYTES,
  interpretWaitResponse,
  isAllowedSignedDownloadURL,
  materializeFollowUpAttachments,
  nextAction,
  prepareIncomingAttachments,
  persistAnalysisContinuation,
  runLoop,
  runPromptFile,
  writePrompt,
  safeWaitRequest,
  signedFileURLs,
} = require("./follow_up_loop.js");

const CLOUDFLARE_502 = {
  error: "An error occurred with your request. Please try again.",
  retryable: true,
  retry_after: 60,
};

test("the follow-up loop retries a wait rejected after token rotation", async (t) => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-credentials-"));
  t.after(() => fs.rmSync(taskDir, { recursive: true, force: true }));
  const tokenFile = path.join(taskDir, "token");
  fs.writeFileSync(tokenFile, "initial");
  const tokens = [];
  const server = http.createServer((req, res) => {
    tokens.push(req.headers.authorization);
    if (tokens.length === 1) {
      fs.writeFileSync(tokenFile, "rotated");
      res.writeHead(401).end("Unauthorized");
      return;
    }
    res.writeHead(200).end(JSON.stringify({ status: "ended" }));
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  t.after(() => server.close());
  await promisify(execFile)(process.execPath, [require.resolve("./follow_up_loop.js")], {
    timeout: 5000,
    env: {
      ...process.env,
      SUPERPLANE_TASK_DIR: taskDir,
      SUPERPLANE_RUNNER_TOKEN_FILE: tokenFile,
      SUPERPLANE_BASE_URL: `http://127.0.0.1:${server.address().port}`,
    },
  });
  assert.deepEqual(tokens, ["Bearer initial", "Bearer rotated"]);
});

test("waits while SuperPlane has no event", () => {
  assert.deepEqual(nextAction({ status: "pending" }), { type: "wait" });
  assert.deepEqual(nextAction({}), { type: "wait" });
});

test("exits when the session ends", () => {
  assert.deepEqual(nextAction({ status: "ended" }), { type: "exit", code: 0 });
});

test("turns a user message with files into the next prompt", () => {
  assert.deepEqual(
    nextAction({
      status: "message",
      text: "See this clip",
      files: [{ id: "file-1", filename: "clip.mp4", content_type: "video/mp4", url: "https://files.example/clip.mp4" }],
    }),
    {
      type: "prompt",
      text: "See this clip",
      files: [{ id: "file-1", filename: "clip.mp4", content_type: "video/mp4", url: "https://files.example/clip.mp4" }],
    },
  );
});

test("prepareIncomingAttachments downloads unseen files and processes videos", () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-files-"));
  const ran = path.join(taskDir, "ran.txt");
  fs.writeFileSync(
    path.join(taskDir, "fetch_task_attachments.sh"),
    `#!/bin/bash\nprintf 'fetch\\n' >> ${JSON.stringify(ran)}\n`,
  );
  fs.writeFileSync(
    path.join(taskDir, "process_video_attachments.sh"),
    `#!/bin/bash\nprintf 'process\\n' >> ${JSON.stringify(ran)}\n`,
  );
  prepareIncomingAttachments(taskDir, [
    {
      id: "file-1",
      filename: "clip.mp4",
      content_type: "video/mp4",
      size_bytes: 12,
      checksum: "abc",
      url: "https://files.example/clip.mp4",
    },
  ]);
  const manifest = JSON.parse(fs.readFileSync(path.join(taskDir, "attachments", "manifest.json"), "utf8"));
  assert.equal(manifest.files[0].dest, "01-clip.mp4");
  assert.equal(manifest.files[0].kind, "video");
  assert.equal(fs.readFileSync(ran, "utf8"), "fetch\nprocess\n");
});

test("prepareIncomingAttachments skips files already in the manifest", () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-skip-"));
  const ran = path.join(taskDir, "ran.txt");
  fs.writeFileSync(
    path.join(taskDir, "fetch_task_attachments.sh"),
    `#!/bin/bash\nprintf 'fetch\\n' >> ${JSON.stringify(ran)}\n`,
  );
  fs.writeFileSync(
    path.join(taskDir, "process_video_attachments.sh"),
    `#!/bin/bash\nprintf 'process\\n' >> ${JSON.stringify(ran)}\n`,
  );
  const incoming = [
    {
      id: "file-1",
      filename: "clip.mp4",
      content_type: "video/mp4",
      url: "https://files.example/clip.mp4",
    },
  ];
  prepareIncomingAttachments(taskDir, incoming);
  const manifestPath = path.join(taskDir, "attachments", "manifest.json");
  const manifest = JSON.parse(fs.readFileSync(manifestPath, "utf8"));
  manifest.files[0].status = "ready";
  fs.writeFileSync(manifestPath, `${JSON.stringify(manifest)}\n`);
  prepareIncomingAttachments(taskDir, incoming);
  assert.equal(fs.readFileSync(ran, "utf8"), "fetch\nprocess\n");
});

test("prepareIncomingAttachments retries a partial transcript", () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-partial-"));
  const ran = path.join(taskDir, "ran.txt");
  fs.writeFileSync(
    path.join(taskDir, "fetch_task_attachments.sh"),
    `#!/bin/bash\nprintf 'fetch\\n' >> ${JSON.stringify(ran)}\n`,
  );
  fs.writeFileSync(
    path.join(taskDir, "process_video_attachments.sh"),
    `#!/bin/bash\nprintf 'process\\n' >> ${JSON.stringify(ran)}\n`,
  );
  const incoming = [
    {
      id: "file-1",
      filename: "clip.mp4",
      content_type: "video/mp4",
      url: "https://files.example/clip.mp4",
    },
  ];
  prepareIncomingAttachments(taskDir, incoming);
  const manifestPath = path.join(taskDir, "attachments", "manifest.json");
  const manifest = JSON.parse(fs.readFileSync(manifestPath, "utf8"));
  manifest.files[0].status = "partial";
  manifest.files[0].reason = "transcription_failed";
  fs.writeFileSync(manifestPath, `${JSON.stringify(manifest)}\n`);
  prepareIncomingAttachments(taskDir, incoming);
  assert.equal(fs.readFileSync(ran, "utf8"), "fetch\nprocess\nfetch\nprocess\n");
});

test("prepareIncomingAttachments retries a pending download", () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-retry-"));
  const attempts = path.join(taskDir, "attempts.txt");
  fs.writeFileSync(
    path.join(taskDir, "fetch_task_attachments.sh"),
    `#!/bin/bash
count=0
[ ! -f ${JSON.stringify(attempts)} ] || count=$(cat ${JSON.stringify(attempts)})
count=$((count + 1))
printf '%s' "$count" > ${JSON.stringify(attempts)}
[ "$count" -gt 1 ]
`,
  );
  fs.writeFileSync(path.join(taskDir, "process_video_attachments.sh"), "#!/bin/bash\nexit 0\n");
  const incoming = [
    {
      id: "file-1",
      filename: "clip.mp4",
      content_type: "video/mp4",
      url: "https://files.example/clip.mp4",
    },
  ];

  assert.throws(() => prepareIncomingAttachments(taskDir, incoming), /fetch_task_attachments\.sh failed/);
  prepareIncomingAttachments(taskDir, incoming);

  assert.equal(fs.readFileSync(attempts, "utf8"), "2");
});

test("prepareIncomingAttachments processes image-only follow-ups", () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-image-"));
  const ran = path.join(taskDir, "ran.txt");
  fs.writeFileSync(
    path.join(taskDir, "fetch_task_attachments.sh"),
    `#!/bin/bash\nprintf 'fetch\\n' >> ${JSON.stringify(ran)}\n`,
  );
  fs.writeFileSync(
    path.join(taskDir, "process_video_attachments.sh"),
    `#!/bin/bash\nprintf 'process\\n' >> ${JSON.stringify(ran)}\n`,
  );
  prepareIncomingAttachments(taskDir, [
    {
      id: "file-2",
      filename: "shot.png",
      content_type: "image/png",
      url: "https://files.example/shot.png",
    },
  ]);
  assert.equal(fs.readFileSync(ran, "utf8"), "fetch\nprocess\n");
});

test("prepareIncomingAttachments processes audio follow-ups", () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-audio-"));
  const ran = path.join(taskDir, "ran.txt");
  fs.writeFileSync(
    path.join(taskDir, "fetch_task_attachments.sh"),
    `#!/bin/bash\nprintf 'fetch\\n' >> ${JSON.stringify(ran)}\n`,
  );
  fs.writeFileSync(
    path.join(taskDir, "process_video_attachments.sh"),
    `#!/bin/bash\nprintf 'process\\n' >> ${JSON.stringify(ran)}\n`,
  );
  prepareIncomingAttachments(taskDir, [
    {
      id: "file-3",
      filename: "note.mp3",
      content_type: "audio/mpeg",
      url: "https://files.example/note.mp3",
    },
  ]);
  const manifest = JSON.parse(fs.readFileSync(path.join(taskDir, "attachments", "manifest.json"), "utf8"));
  assert.equal(manifest.files[0].kind, "audio");
  assert.equal(fs.readFileSync(ran, "utf8"), "fetch\nprocess\n");
});

test("prepareIncomingAttachments merges a hosted video and does not curl it", { skip: spawnSync("python3", ["--version"]).status !== 0 }, async () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-hosted-"));
  const hits = [];
  const server = http.createServer((req, res) => {
    hits.push(req.url);
    res.end("<html>page</html>");
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const address = server.address();
  const url = `http://127.0.0.1:${address.port}/watch`;
  fs.copyFileSync(path.join(__dirname, "fetch_task_attachments.sh"), path.join(taskDir, "fetch_task_attachments.sh"));
  fs.writeFileSync(path.join(taskDir, "process_video_attachments.sh"), "#!/bin/bash\nexit 0\n");
  const previousTaskDir = process.env.SUPERPLANE_TASK_DIR;
  process.env.SUPERPLANE_TASK_DIR = taskDir;
  try {
    prepareIncomingAttachments(taskDir, [
      {
        filename: "youtube-dQw4w9WgXcQ",
        url,
        kind: "hosted_video",
      },
    ]);
  } finally {
    if (previousTaskDir == null) {
      delete process.env.SUPERPLANE_TASK_DIR;
    } else {
      process.env.SUPERPLANE_TASK_DIR = previousTaskDir;
    }
  }
  await new Promise((resolve) => server.close(resolve));
  const manifest = JSON.parse(fs.readFileSync(path.join(taskDir, "attachments", "manifest.json"), "utf8"));
  assert.equal(manifest.files[0].kind, "hosted_video");
  assert.equal(manifest.files[0].url, url);
  assert.equal(hits.length, 0);
  assert.equal(fs.existsSync(path.join(taskDir, "attachments", manifest.files[0].dest)), false);
});

test("ignores an empty user message", () => {
  assert.deepEqual(nextAction({ status: "message", text: "   " }), { type: "wait" });
});

test("runLoop runs the user prompt then exits on ended", async () => {
  const prompts = [];
  const results = [{ status: "pending" }, { status: "message", text: "Add color" }, { status: "ended" }];
  const code = await runLoop({
    waitOnce: async () => results.shift(),
    runPrompt: async (text) => {
      prompts.push(text);
      return 0;
    },
    sleep: async () => {},
    writeLiveLogRecord: () => {},
  });
  assert.equal(code, 0);
  assert.deepEqual(prompts, ["Add color"]);
});

function fakeClock(start = 0) {
  let current = start;
  return {
    now: () => current,
    advance: (ms) => {
      current += ms;
    },
  };
}

test("runLoop exits after five minutes with no user message", async () => {
  const clock = fakeClock();
  const logs = [];
  let waits = 0;
  const code = await runLoop({
    waitOnce: async () => {
      waits += 1;
      clock.advance(45_000);
      return { status: "pending" };
    },
    runPrompt: async () => {
      throw new Error("no prompt expected");
    },
    sleep: async (ms) => clock.advance(ms),
    log: (msg) => logs.push(msg),
    now: clock.now,
    writeLiveLogRecord: () => {},
  });
  assert.equal(code, 0);
  // Each wait holds 45s plus a 1s retry; the seventh hold passes 300s.
  assert.equal(waits, 7);
  assert.ok(clock.now() < IDLE_TIMEOUT_MS + 46_000);
  assert.match(logs[0], /no user message for 300 seconds/);
});

test("runLoop runs a message before the deadline on the same task and resets the clock", async () => {
  const clock = fakeClock();
  const prompts = [];
  let waits = 0;
  const code = await runLoop({
    waitOnce: async () => {
      waits += 1;
      if (waits === 1) {
        clock.advance(IDLE_TIMEOUT_MS - 1_000);
        return { status: "message", text: "Add color" };
      }
      clock.advance(60_000);
      return { status: "pending" };
    },
    runPrompt: async (text) => {
      prompts.push(text);
      // Agent work time does not count toward the idle wait.
      clock.advance(20 * 60 * 1000);
      return 0;
    },
    sleep: async () => {},
    log: () => {},
    now: clock.now,
    writeLiveLogRecord: () => {},
  });
  assert.equal(code, 0);
  assert.deepEqual(prompts, ["Add color"]);
  // After the prompt, five pending minutes pass before the loop exits.
  assert.equal(waits, 1 + 5);
});

test("runLoop retries attachment preparation before running the prompt", async () => {
  const prompts = [];
  const logs = [];
  const sleeps = [];
  const results = [{ status: "message", text: "See this clip", files: [{ id: "file-1" }] }, { status: "ended" }];
  let attempts = 0;
  const code = await runLoop({
    waitOnce: async () => results.shift(),
    prepareAttachments: async () => {
      attempts += 1;
      if (attempts === 1) {
        throw new Error("temporary download failure");
      }
    },
    runPrompt: async (text) => {
      prompts.push(text);
      return 0;
    },
    sleep: async (ms) => sleeps.push(ms),
    log: (message) => logs.push(message),
    writeLiveLogRecord: () => {},
  });

  assert.equal(code, 0);
  assert.equal(attempts, 2);
  assert.deepEqual(prompts, ["See this clip"]);
  assert.deepEqual(sleeps, [1000]);
  assert.match(logs[0], /attachment preparation failed; retrying/i);
});

test("runLoop continues after permanent attachment preparation failure", async () => {
  const prompts = [];
  const sleeps = [];
  const results = [{ status: "message", text: "See this clip", files: [{ id: "file-1" }] }, { status: "ended" }];
  let attempts = 0;
  const code = await runLoop({
    waitOnce: async () => results.shift(),
    prepareAttachments: async () => {
      attempts += 1;
      throw new Error("download denied");
    },
    runPrompt: async (text) => {
      prompts.push(text);
      return 0;
    },
    sleep: async (ms) => sleeps.push(ms),
    log: () => {},
    writeLiveLogRecord: () => {},
  });

  assert.equal(code, 0);
  assert.equal(attempts, 3);
  assert.deepEqual(sleeps, [1000, 1000]);
  assert.match(prompts[0], /could not prepare the attached files/i);
  assert.match(prompts[0], /See this clip/);
});

test("persistAnalysisContinuation writes a wait continuation for the next rewind", () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-continuation-"));
  persistAnalysisContinuation(dir, {
    continuation: "Continue this SuperPlane analysis session.",
  });
  assert.equal(
    fs.readFileSync(path.join(dir, "analysis_continuation.md"), "utf8"),
    "Continue this SuperPlane analysis session.\n",
  );
  persistAnalysisContinuation(dir, { status: "message", text: "ok" });
  assert.equal(fs.existsSync(path.join(dir, "analysis_continuation.md")), false);
});

test("runLoop writes wait continuation before the follow-up prompt", async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-loop-continuation-"));
  const results = [
    {
      status: "message",
      text: "Narrow the spec",
      continuation: "Continue this SuperPlane analysis session.",
    },
    { status: "ended" },
  ];
  await runLoop({
    waitOnce: async () => results.shift(),
    taskDir: dir,
    runPrompt: async () => 0,
    sleep: async () => {},
    writeLiveLogRecord: () => {},
  });
  assert.equal(
    fs.readFileSync(path.join(dir, "analysis_continuation.md"), "utf8"),
    "Continue this SuperPlane analysis session.\n",
  );
});

test("runLoop puts each turn context in the follow-up prompt", async () => {
  const prompts = [];
  const results = [
    {
      status: "message",
      text: "First",
      continuation: "Use origin_message_id origin-1 for actions in this turn.",
    },
    {
      status: "message",
      text: "Start the build",
      continuation: "Use origin_message_id origin-2 for actions in this turn.",
    },
    { status: "ended" },
  ];
  await runLoop({
    waitOnce: async () => results.shift(),
    taskDir: fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-origin-")),
    runPrompt: async (text) => {
      prompts.push(text);
      return 0;
    },
    sleep: async () => {},
    writeLiveLogRecord: () => {},
  });
  assert.match(prompts[0], /origin-1/);
  assert.match(prompts[1], /origin-2/);
  assert.match(prompts[1], /Start the build/);
});

test("interpretWaitResponse treats a Cloudflare 502 as idle pending", () => {
  const got = interpretWaitResponse(502, CLOUDFLARE_502);
  assert.deepEqual(got, { status: "pending" });
});

test("interpretWaitResponse retries 503, 504, and 429 as idle pending", () => {
  assert.deepEqual(interpretWaitResponse(503, {}), { status: "pending" });
  assert.deepEqual(interpretWaitResponse(504, {}), { status: "pending" });
  assert.deepEqual(interpretWaitResponse(429, { retry_after: 12 }), { status: "pending" });
});

test("interpretWaitResponse treats a Cloudflare error body as idle pending", () => {
  const got = interpretWaitResponse(500, { cloudflare_error: true, retry_after: 30 });
  assert.deepEqual(got, { status: "pending" });
});

test("interpretWaitResponse ignores retry_after on a transient wait", () => {
  const got = interpretWaitResponse(502, { retryable: true, retry_after: 120 });
  assert.deepEqual(got, { status: "pending" });
});

test("interpretWaitResponse ends on 409", () => {
  assert.deepEqual(interpretWaitResponse(409, { message: "conflict" }), { status: "ended" });
});

test("interpretWaitResponse throws on 401", () => {
  assert.throws(() => interpretWaitResponse(401, { message: "unauthorized" }), /unauthorized/);
});

test("interpretWaitResponse ends on revocation and retries transient routing failures", () => {
  assert.deepEqual(interpretWaitResponse(404, { message: "ngrok" }), { status: "pending" });
  assert.deepEqual(interpretWaitResponse(404, {}, "ERR_NGROK_3200"), { status: "pending" });
  assert.deepEqual(interpretWaitResponse(403, { message: "forbidden" }), { status: "ended" });
});

test("interpretWaitResponse ends when the planning session is gone", () => {
  assert.deepEqual(interpretWaitResponse(404, { message: "planning session not found" }), { status: "ended" });
  assert.deepEqual(interpretWaitResponse(404, {}, "planning session not found\n"), { status: "ended" });
});

test("interpretWaitResponse ends when the task chat is gone", () => {
  assert.deepEqual(interpretWaitResponse(404, { message: "Task chat not found" }), { status: "ended" });
});

test("runLoop posts one notice when a follow-up prompt fails", async () => {
  const notices = [];
  const results = [{ status: "message", text: "Continue" }, { status: "ended" }];
  const code = await runLoop({
    waitOnce: async () => results.shift(),
    runPrompt: async () => 1,
    postNotice: async (text) => {
      notices.push(text);
    },
    sleep: async () => {},
    writeLiveLogRecord: () => {},
    log: () => {},
  });
  assert.equal(code, 0);
  assert.deepEqual(notices, ["The assistant did not finish this reply."]);
});

test("interpretWaitResponse throws on 400", () => {
  assert.throws(() => interpretWaitResponse(400, { message: "invalid" }), /invalid/);
});

test("interpretWaitResponse retries a generic 500 as idle pending", () => {
  assert.deepEqual(interpretWaitResponse(500, { message: "oops" }), { status: "pending" });
});

test("runLoop sleeps 1s with no log after a Cloudflare 502, then runs the next message", async () => {
  const sleeps = [];
  const logs = [];
  const prompts = [];
  const results = [interpretWaitResponse(502, CLOUDFLARE_502), { status: "message", text: "hello" }, { status: "ended" }];
  const code = await runLoop({
    waitOnce: async () => results.shift(),
    runPrompt: async (text) => {
      prompts.push(text);
      return 0;
    },
    sleep: async (ms) => {
      sleeps.push(ms);
    },
    log: (msg) => logs.push(msg),
    writeLiveLogRecord: () => {},
  });
  assert.equal(code, 0);
  assert.deepEqual(sleeps, [1000]);
  assert.deepEqual(logs, []);
  assert.deepEqual(prompts, ["hello"]);
});

test("runLoop sleeps 1s with no log when a transient wait has no retry_after", async () => {
  const sleeps = [];
  const logs = [];
  const results = [{ status: "pending", transient: true }, { status: "ended" }];
  const code = await runLoop({
    waitOnce: async () => results.shift(),
    runPrompt: async () => {
      throw new Error("prompt must not run");
    },
    sleep: async (ms) => {
      sleeps.push(ms);
    },
    log: (msg) => logs.push(msg),
    writeLiveLogRecord: () => {},
  });
  assert.equal(code, 0);
  assert.deepEqual(sleeps, [1000]);
  assert.deepEqual(logs, []);
});

test("runLoop ignores a large retry_after and stays silent", async () => {
  const sleeps = [];
  const logs = [];
  const results = [{ status: "pending", retry_after: 99999, transient: true }, { status: "ended" }];
  const code = await runLoop({
    waitOnce: async () => results.shift(),
    runPrompt: async () => {
      throw new Error("prompt must not run");
    },
    sleep: async (ms) => {
      sleeps.push(ms);
    },
    log: (msg) => logs.push(msg),
    writeLiveLogRecord: () => {},
  });
  assert.equal(code, 0);
  assert.deepEqual(sleeps, [1000]);
  assert.deepEqual(logs, []);
});

test("runLoop backs off silently on idle pending and empty-message waits", async () => {
  const sleeps = [];
  const logs = [];
  const results = [
    { status: "pending" },
    { status: "message", text: "   " },
    { status: "ended" },
  ];
  const code = await runLoop({
    waitOnce: async () => results.shift(),
    runPrompt: async () => {
      throw new Error("prompt must not run");
    },
    sleep: async (ms) => {
      sleeps.push(ms);
    },
    log: (msg) => logs.push(msg),
    writeLiveLogRecord: () => {},
  });
  assert.equal(code, 0);
  assert.deepEqual(sleeps, [1000, 1000]);
  assert.deepEqual(logs, []);
});

test("safeWaitRequest treats a fetch throw as unreachable pending", async () => {
  const got = await safeWaitRequest(async () => {
    throw new TypeError("fetch failed");
  });
  assert.deepEqual(got, { status: "pending", unreachable: true });
});

test("runLoop ends cleanly after consecutive unreachable waits", async () => {
  const logs = [];
  const sleeps = [];
  let waits = 0;
  const code = await runLoop({
    waitOnce: async () => {
      waits += 1;
      if (waits > 10) {
        throw new Error("loop did not exit after unreachable waits");
      }
      return { status: "pending", unreachable: true };
    },
    runPrompt: async () => {
      throw new Error("prompt must not run");
    },
    sleep: async (ms) => {
      sleeps.push(ms);
    },
    log: (msg) => logs.push(msg),
    writeLiveLogRecord: () => {},
    maxUnreachableWaits: 3,
  });
  assert.equal(code, 0);
  assert.equal(waits, 3);
  assert.equal(sleeps.length, 2);
  assert.equal(logs.length, 1);
  assert.match(logs[0], /stopped waiting after 3 consecutive unreachable SuperPlane contacts/);
  assert.doesNotMatch(logs[0], /fail/i);
});

test("safeWaitRequest treats an abort as unreachable pending", async () => {
  const got = await safeWaitRequest(async () => {
    const err = new Error("This operation was aborted");
    err.name = "AbortError";
    throw err;
  });
  assert.deepEqual(got, { status: "pending", unreachable: true });
});

test("safeWaitRequest keeps a delivered user message", async () => {
  const got = await safeWaitRequest(async () => ({
    status: 200,
    text: async () => JSON.stringify({ status: "message", text: "hello" }),
  }));
  assert.deepEqual(got, { status: "message", text: "hello" });
});

test("safeWaitRequest treats 404 as pending", async () => {
  const got = await safeWaitRequest(async () => ({
    status: 404,
    text: async () => "ERR_NGROK_3200",
  }));
  assert.deepEqual(got, { status: "pending" });
});

test("safeWaitRequest still throws on 401", async () => {
  await assert.rejects(
    () =>
      safeWaitRequest(async () => ({
        status: 401,
        text: async () => JSON.stringify({ message: "unauthorized" }),
      })),
    /unauthorized/,
  );
});

test("runLoop runs a user message after a dropped wait", async () => {
  const prompts = [];
  const logs = [];
  const results = [
    await safeWaitRequest(async () => {
      throw new TypeError("fetch failed");
    }),
    { status: "message", text: "hello" },
    { status: "ended" },
  ];
  const code = await runLoop({
    waitOnce: async () => results.shift(),
    runPrompt: async (text) => {
      prompts.push(text);
      return 0;
    },
    sleep: async () => {},
    log: (msg) => logs.push(msg),
    writeLiveLogRecord: () => {},
  });
  assert.equal(code, 0);
  assert.deepEqual(prompts, ["hello"]);
  assert.deepEqual(logs, []);
});

test("runLoop stays alive when waitOnce returns pending after a fetch throw", async () => {
  const sleeps = [];
  const logs = [];
  const results = [await safeWaitRequest(async () => { throw new TypeError("fetch failed"); }), { status: "ended" }];
  const code = await runLoop({
    waitOnce: async () => results.shift(),
    runPrompt: async () => {
      throw new Error("prompt must not run");
    },
    sleep: async (ms) => {
      sleeps.push(ms);
    },
    log: (msg) => logs.push(msg),
    writeLiveLogRecord: () => {},
  });
  assert.equal(code, 0);
  assert.deepEqual(sleeps, [1000]);
  assert.deepEqual(logs, []);
});

test("runLoop emits cmd_start then cmd_end for each follow-up prompt", async () => {
  const records = [];
  // Loop start, then cmd start, cmd end, and idle clock reset per prompt.
  const nowValues = [4_000, 5_000, 5_250, 5_250, 6_000, 6_400, 6_400];
  const results = [
    { status: "message", text: "Add color" },
    { status: "message", text: "Use the existing form" },
    { status: "ended" },
  ];
  const code = await runLoop({
    waitOnce: async () => results.shift(),
    runPrompt: async () => 0,
    writeLiveLogRecord: (rec) => records.push(rec),
    now: () => nowValues.shift(),
  });
  assert.equal(code, 0);
  assert.deepEqual(records, [
    {
      type: "cmd_start",
      index: FOLLOW_UP_CMD_INDEX_BASE,
      text: "Add color",
      kind: "prompt",
      preview: "Add color",
      started_at: 5_000,
    },
    {
      type: "cmd_end",
      index: FOLLOW_UP_CMD_INDEX_BASE,
      status: "passed",
      duration_ms: 250,
    },
    {
      type: "cmd_start",
      index: FOLLOW_UP_CMD_INDEX_BASE + 1,
      text: "Use the existing form",
      kind: "prompt",
      preview: "Use the existing form",
      started_at: 6_000,
    },
    {
      type: "cmd_end",
      index: FOLLOW_UP_CMD_INDEX_BASE + 1,
      status: "passed",
      duration_ms: 400,
    },
  ]);
});

test("runLoop marks a failed follow-up cmd_end and keeps waiting", async () => {
  const records = [];
  const results = [{ status: "message", text: "hello" }, { status: "ended" }];
  const logs = [];
  const code = await runLoop({
    waitOnce: async () => results.shift(),
    runPrompt: async () => 2,
    writeLiveLogRecord: (rec) => records.push(rec),
    now: () => 1_000,
    log: (msg) => logs.push(msg),
  });
  assert.equal(code, 0);
  assert.equal(records[1].type, "cmd_end");
  assert.equal(records[1].status, "failed");
  assert.match(logs[0], /follow-up prompt failed with exit 2/);
});

test("runLoop can exit with the failed follow-up status without waiting again", async () => {
  const records = [];
  let waits = 0;
  const code = await runLoop({
    stopOnPromptFailure: true,
    waitOnce: async () => ++waits === 1 ? {status: "message", text: "Try again"} : {status: "ended"},
    runPrompt: async () => 7,
    writeLiveLogRecord: (record) => records.push(record),
  });
  assert.equal(code, 7);
  assert.equal(waits, 1);
  assert.equal(records.at(-1).status, "failed");
});

test("runPromptFile forwards extra argv to run.js", async () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-loop-"));
  const argvFile = path.join(taskDir, "argv.json");
  fs.writeFileSync(
    path.join(taskDir, "run.js"),
    `require("fs").writeFileSync(${JSON.stringify(argvFile)}, JSON.stringify({argv: process.argv.slice(2), rewind: process.env.SUPERPLANE_ANALYSIS_REWIND}));\n`,
  );
  const promptFile = path.join(taskDir, "prompt.txt");
  fs.writeFileSync(promptFile, "hello\n");

  const code = await runPromptFile(taskDir, promptFile, "openai/gpt-4.1", ["64"]);
  assert.equal(code, 0);
  const recorded = JSON.parse(fs.readFileSync(argvFile, "utf8"));
  assert.deepEqual(recorded.argv, [promptFile, "openai/gpt-4.1", "64"]);
  assert.equal(recorded.rewind, "yes");
});

test("follow-up prompt files retain project instructions on every rewind", async () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-instructions-"));
  try {
    const received = path.join(taskDir, "received.json");
    fs.writeFileSync(path.join(taskDir, "run.js"), `
      const fs = require("node:fs");
      fs.writeFileSync(${JSON.stringify(received)}, JSON.stringify({
        prompt: fs.readFileSync(process.argv[2], "utf8"),
        rewind: process.env.SUPERPLANE_ANALYSIS_REWIND,
      }));
    `);
    const instructions = "Additional instructions for this automation:\nSupport legacy annual plans. Keep {{ example }} literal.";
    fs.writeFileSync(path.join(taskDir, "planning_additional_instructions.md"), instructions);
    for (const text of ["Narrow the plan", "Now update the scores"]) {
      const file = writePrompt(taskDir, text);
      assert.equal(await runPromptFile(taskDir, file, ""), 0);
      const actual = JSON.parse(fs.readFileSync(received, "utf8"));
      assert.equal(actual.rewind, "yes");
      assert.equal(actual.prompt, `${text}\n\n${instructions}\n`);
    }
    fs.unlinkSync(path.join(taskDir, "planning_additional_instructions.md"));
    const file = writePrompt(taskDir, "No additional requirements");
    assert.equal(fs.readFileSync(file, "utf8"), "No additional requirements\n");
  } finally {
    fs.rmSync(taskDir, { recursive: true, force: true });
  }
});

const PNG_BYTES = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00]);
const FILE_ID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
const APP_ENV = { SUPERPLANE_BASE_URL: "https://app.example" };

function byteBody(size) {
  const chunkSize = 1024 * 1024;
  let sent = 0;
  return {
    getReader() {
      return {
        async read() {
          if (sent >= size) {
            return { done: true };
          }
          const n = Math.min(chunkSize, size - sent);
          const value = Buffer.alloc(n);
          if (sent === 0) {
            PNG_BYTES.copy(value);
          }
          sent += n;
          return { done: false, value };
        },
        async cancel() {},
      };
    },
  };
}

function gcsSignedURL(fileID = FILE_ID) {
  return `https://storage.googleapis.com/bucket/orgs/x/workspaces/y/tasks/z/${fileID}?sp_file=1`;
}

function hmacSignedURL(fileID = FILE_ID) {
  return `https://app.example/api/v1/public/files/${fileID}?expires=1&sig=abc&sp_file=1`;
}

function pngFetch(expectedURL) {
  return async (url) => {
    assert.equal(url, expectedURL);
    return {
      ok: true,
      status: 200,
      headers: { get: (name) => (String(name).toLowerCase() === "content-type" ? "image/png" : null) },
      arrayBuffer: async () => PNG_BYTES,
    };
  };
}

test("signedFileURLs keeps HMAC and object-storage image URLs", () => {
  const gcs = gcsSignedURL();
  const hmac = hmacSignedURL();
  const text = `See ![shot.png](${gcs}) and ![other](${hmac})`;
  assert.deepEqual(signedFileURLs(text), [gcs, hmac]);
});

test("signedFileURLs keeps Azure Blob image URLs", () => {
  const azure = `https://account.blob.core.windows.net/runner/orgs/x/workspaces/y/tasks/z/${FILE_ID}?sp_file=1`;
  assert.deepEqual(signedFileURLs(`See ![shot.png](${azure})`), [azure]);
});

test("signedFileURLs ignores unsigned URLs", () => {
  assert.deepEqual(
    signedFileURLs("See https://example.test/shot.png and https://app.example/api/v1/public/files/not-a-uuid?sp_file=1"),
    [],
  );
});

test("isAllowedSignedDownloadURL rejects HMAC URLs on an unexpected host", () => {
  const forged = `https://127.0.0.1/api/v1/public/files/${FILE_ID}?sp_file=1`;
  assert.equal(isAllowedSignedDownloadURL(forged, APP_ENV), false);
  assert.equal(isAllowedSignedDownloadURL(hmacSignedURL(), APP_ENV), true);
  assert.equal(isAllowedSignedDownloadURL(gcsSignedURL(), APP_ENV), true);
});

test("materializeFollowUpAttachments downloads signed images and rewrites the prompt", async () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-attachments-"));
  const signed = gcsSignedURL();
  const rewritten = await materializeFollowUpAttachments(
    taskDir,
    `See ![shot.png](${signed})`,
    pngFetch(signed),
  );
  assert.doesNotMatch(rewritten, /sp_file=1/);
  assert.match(rewritten, /get_artifact/);
  const saved = fs.readdirSync(path.join(taskDir, "attachments"));
  assert.equal(saved.length, 1);
  assert.match(saved[0], /^01-aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa\.png$/);
  assert.match(rewritten, new RegExp(saved[0].replace(/[.*+?^${}()|[\]\\]/g, "\\$&")));
  assert.equal(
    fs.readFileSync(path.join(taskDir, "attachments", saved[0])).compare(PNG_BYTES),
    0,
  );
});

test("materializeFollowUpAttachments continues numbering after existing files", async () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-attachments-index-"));
  const attachments = path.join(taskDir, "attachments");
  fs.mkdirSync(attachments);
  fs.writeFileSync(path.join(attachments, "01-existing.png"), "old");
  const signed = hmacSignedURL();
  const rewritten = await materializeFollowUpAttachments(
    taskDir,
    `See ![shot.png](${signed})`,
    pngFetch(signed),
    APP_ENV,
  );
  const saved = fs.readdirSync(attachments).sort();
  assert.deepEqual(saved, ["01-existing.png", `02-${FILE_ID}.png`]);
  assert.match(rewritten, /02-aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa\.png/);
  assert.doesNotMatch(rewritten, /sp_file=1/);
});

test("materializeFollowUpAttachments notes failed downloads and strips signed URLs", async () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-attachments-fail-"));
  const signed = gcsSignedURL();
  const rewritten = await materializeFollowUpAttachments(
    taskDir,
    `See ![shot.png](${signed})`,
    async () => ({ ok: false, status: 500 }),
  );
  assert.doesNotMatch(rewritten, /sp_file=1/);
  assert.doesNotMatch(rewritten, /get_artifact/);
  assert.match(rewritten, /SuperPlane could not download 1 user image/);
  assert.equal(fs.existsSync(path.join(taskDir, "attachments")), true);
  assert.deepEqual(fs.readdirSync(path.join(taskDir, "attachments")), []);
});

test("materializeFollowUpAttachments does not fetch HMAC URLs on an unexpected host", async () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-attachments-ssrf-"));
  const forged = `https://127.0.0.1/api/v1/public/files/${FILE_ID}?sp_file=1`;
  let calls = 0;
  const rewritten = await materializeFollowUpAttachments(
    taskDir,
    `See ![shot.png](${forged})`,
    async () => {
      calls += 1;
      throw new Error("must not fetch");
    },
    APP_ENV,
  );
  assert.equal(calls, 0);
  assert.doesNotMatch(rewritten, /127\.0\.0\.1/);
  assert.doesNotMatch(rewritten, /sp_file=1/);
  assert.match(rewritten, /SuperPlane could not download 1 user image/);
});

test("materializeFollowUpAttachments does not follow a redirect to an unexpected host", async () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-attachments-redirect-"));
  const signed = gcsSignedURL();
  const calls = [];
  const rewritten = await materializeFollowUpAttachments(
    taskDir,
    `See ![shot.png](${signed})`,
    async (url) => {
      calls.push(url);
      if (url === signed) {
        return {
          ok: false,
          status: 302,
          headers: { get: (name) => (String(name).toLowerCase() === "location" ? "http://127.0.0.1/secret" : null) },
        };
      }
      throw new Error("must not follow");
    },
  );
  assert.deepEqual(calls, [signed]);
  assert.match(rewritten, /SuperPlane could not download 1 user image/);
  assert.doesNotMatch(rewritten, /sp_file=1/);
});

test("materializeFollowUpAttachments reuses indexed files without downloading", async () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-indexed-"));
  const attachments = path.join(taskDir, "attachments");
  fs.mkdirSync(attachments);
  const dest = "01-shot.png";
  fs.writeFileSync(path.join(attachments, dest), PNG_BYTES);
  fs.writeFileSync(
    path.join(attachments, "manifest.json"),
    JSON.stringify({
      version: 1,
      files: [
        {
          id: FILE_ID,
          filename: "shot.png",
          content_type: "image/png",
          dest,
          kind: "image",
          url: gcsSignedURL(),
          status: "ready",
        },
      ],
    }),
  );
  const signed = gcsSignedURL();
  let calls = 0;
  const rewritten = await materializeFollowUpAttachments(
    taskDir,
    `See ![shot.png](${signed})`,
    async () => {
      calls += 1;
      throw new Error("must not fetch indexed attachments");
    },
  );
  assert.equal(calls, 0);
  assert.doesNotMatch(rewritten, /sp_file=1/);
  assert.match(rewritten, /get_artifact/);
  assert.match(rewritten, new RegExp(dest.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")));
  assert.deepEqual(fs.readdirSync(attachments).sort(), ["01-shot.png", "manifest.json"]);
});

test("materializeFollowUpAttachments allows an image at the size limit", async () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-attachments-limit-"));
  const signed = gcsSignedURL();
  const rewritten = await materializeFollowUpAttachments(
    taskDir,
    `See ![shot.png](${signed})`,
    async () => ({
      ok: true,
      status: 200,
      headers: {
        get: (name) => (String(name).toLowerCase() === "content-type" ? "image/png" : null),
      },
      body: byteBody(MAX_ATTACHMENT_BYTES),
    }),
  );
  assert.doesNotMatch(rewritten, /could not download/);
  assert.match(rewritten, /get_artifact/);
  const saved = fs.readdirSync(path.join(taskDir, "attachments"));
  assert.equal(saved.length, 1);
  assert.equal(fs.statSync(path.join(taskDir, "attachments", saved[0])).size, MAX_ATTACHMENT_BYTES);
});

test("materializeFollowUpAttachments rejects an oversized Content-Length", async () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-attachments-size-"));
  const signed = gcsSignedURL();
  let arrayBufferCalls = 0;
  const rewritten = await materializeFollowUpAttachments(
    taskDir,
    `See ![shot.png](${signed})`,
    async () => ({
      ok: true,
      status: 200,
      headers: {
        get: (name) => (String(name).toLowerCase() === "content-length" ? String(MAX_ATTACHMENT_BYTES + 1) : null),
      },
      arrayBuffer: async () => {
        arrayBufferCalls += 1;
        return PNG_BYTES;
      },
    }),
  );
  assert.equal(arrayBufferCalls, 0);
  assert.match(rewritten, /SuperPlane could not download 1 user image/);
});

test("runLoop downloads follow-up images before the prompt", async () => {
  const taskDir = fs.mkdtempSync(path.join(os.tmpdir(), "follow-up-loop-images-"));
  const signed = gcsSignedURL();
  const prompts = [];
  const results = [
    { status: "message", text: `Look at ![dialog](${signed})` },
    { status: "ended" },
  ];
  const code = await runLoop({
    waitOnce: async () => results.shift(),
    taskDir,
    fetch: pngFetch(signed),
    runPrompt: async (text) => {
      prompts.push(text);
      return 0;
    },
    sleep: async () => {},
    writeLiveLogRecord: () => {},
  });
  assert.equal(code, 0);
  assert.equal(prompts.length, 1);
  assert.doesNotMatch(prompts[0], /sp_file=1/);
  assert.match(prompts[0], /get_artifact/);
  const saved = fs.readdirSync(path.join(taskDir, "attachments"));
  assert.equal(saved.length, 1);
  assert.match(prompts[0], new RegExp(saved[0].replace(/[.*+?^${}()|[\]\\]/g, "\\$&")));
});
