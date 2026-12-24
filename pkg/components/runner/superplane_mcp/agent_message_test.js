"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");

const { recordAgentMessage } = require("../agent_message");

test("recordAgentMessage ignores Claude compact status", async () => {
  const previousFetch = global.fetch;
  const calls = [];
  global.fetch = async (url, options) => {
    calls.push({ url, options });
    return { ok: true, text: async () => '{"status":"shown"}' };
  };
  try {
    const result = await recordAgentMessage("Compactions remaining: 0");
    assert.deepEqual(result, { status: "ignored" });
    assert.equal(calls.length, 0);
  } finally {
    global.fetch = previousFetch;
  }
});

test("recordAgentMessage publishes final replies within the request limit", async () => {
  const previousBaseURL = process.env.SUPERPLANE_BASE_URL;
  const previousToken = process.env.SUPERPLANE_RUN_TOKEN;
  const previousTokenFile = process.env.SUPERPLANE_RUNNER_TOKEN_FILE;
  const previousActivityID = process.env.SUPERPLANE_ACTIVITY_ID;
  const previousFetch = global.fetch;
  const calls = [];
  process.env.SUPERPLANE_BASE_URL = "https://superplane.example";
  process.env.SUPERPLANE_RUN_TOKEN = "planning-token";
  delete process.env.SUPERPLANE_RUNNER_TOKEN_FILE;
  const activityID = "f5bd6dec-ffaa-433e-a423-ab8062354df8";
  process.env.SUPERPLANE_ACTIVITY_ID = activityID;
  const maxBytes = 256 * 1024;
  global.fetch = async (url, options) => {
    calls.push({ url, options });
    if (Buffer.byteLength(options.body) > maxBytes) {
      return { ok: false, status: 413, text: async () => "Request body is too large" };
    }
    return { ok: true, text: async () => '{"status":"shown"}' };
  };
  try {
    const result = await recordAgentMessage("  I found the retry seam.  ");
    assert.deepEqual(result, { status: "shown" });
    assert.equal(calls.length, 1);
    assert.equal(calls[0].url, "https://superplane.example/api/v1/runner/planning-sessions/agent-messages");
    assert.equal(calls[0].options.headers.Authorization, "Bearer planning-token");
    assert.deepEqual(JSON.parse(calls[0].options.body), {
      text: "I found the retry seam.",
      activity_id: activityID,
    });

    const text = '"\n\\🙂'.repeat(30_000);
    assert.deepEqual(await recordAgentMessage(text), { status: "shown" });
    assert.equal(calls.length, 2);
    const uploaded = JSON.parse(calls[1].options.body);
    assert.equal(uploaded.activity_id, activityID);
    assert.ok(uploaded.text.startsWith(text.slice(0, 100_000)));
    assert.ok(uploaded.text.endsWith("[Message truncated]"));
    assert.doesNotMatch(uploaded.text, /[\uD800-\uDFFF]/u);
  } finally {
    global.fetch = previousFetch;
    if (previousBaseURL === undefined) delete process.env.SUPERPLANE_BASE_URL;
    else process.env.SUPERPLANE_BASE_URL = previousBaseURL;
    if (previousToken === undefined) delete process.env.SUPERPLANE_RUN_TOKEN;
    else process.env.SUPERPLANE_RUN_TOKEN = previousToken;
    if (previousTokenFile !== undefined) process.env.SUPERPLANE_RUNNER_TOKEN_FILE = previousTokenFile;
    if (previousActivityID === undefined) delete process.env.SUPERPLANE_ACTIVITY_ID;
    else process.env.SUPERPLANE_ACTIVITY_ID = previousActivityID;
  }
});
