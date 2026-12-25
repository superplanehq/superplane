"use strict";
const { readRunnerToken } = require("./runner_credentials");

const { isCompactStatusText } = require("./analysis_protocol");

// Match maxPlanningMessageBytes on the planning agent-message endpoint.
const maxAgentMessageBytes = 256 * 1024;

function readEnv(name) {
  const value = String(process.env[name] || "").trim();
  if (!value) throw new Error(`${name} is required`);
  return value;
}

async function requestJSON(method, requestPath, body) {
  const baseURL = readEnv("SUPERPLANE_BASE_URL").replace(/\/$/, "");
  const token = readRunnerToken(process.env, "SUPERPLANE_RUN_TOKEN");
  const response = await fetch(`${baseURL}${requestPath}`, {
    method,
    headers: {
      Authorization: `Bearer ${token}`,
      Accept: "application/json",
      "Content-Type": "application/json",
    },
    body,
  });
  const text = await response.text();
  let parsed = {};
  if (text) {
    try {
      parsed = JSON.parse(text);
    } catch {
      parsed = { message: text };
    }
  }
  if (!response.ok) {
    const error = new Error(parsed.message || parsed.error || text || `HTTP ${response.status}`);
    error.status = response.status;
    throw error;
  }
  return parsed;
}

function serializeAgentMessage(text, activityID) {
  const fields = activityID ? { activity_id: activityID } : {};
  const serialize = (message) => JSON.stringify({ text: message, ...fields });
  if (text.length <= maxAgentMessageBytes) {
    const full = serialize(text);
    if (Buffer.byteLength(full) <= maxAgentMessageBytes) return full;
  }

  const suffix = "\n\n[Message truncated]";
  let body = serialize(suffix);
  if (Buffer.byteLength(body) > maxAgentMessageBytes) {
    throw new Error("Activity ID exceeds the agent message request limit");
  }
  let low = 1;
  let high = Math.min(text.length, maxAgentMessageBytes);
  while (low <= high) {
    const midpoint = Math.floor((low + high) / 2);
    // Do not split a surrogate pair when taking the prefix.
    const end = text.codePointAt(midpoint - 1) > 0xffff ? midpoint - 1 : midpoint;
    const candidate = serialize(text.slice(0, end) + suffix);
    if (Buffer.byteLength(candidate) <= maxAgentMessageBytes) {
      body = candidate;
      low = midpoint + 1;
    } else {
      high = midpoint - 1;
    }
  }
  return body;
}

// The runners call this after a planning turn. It is not an MCP tool.
async function recordAgentMessage(text) {
  const message = String(text || "").trim();
  if (!message || isCompactStatusText(message)) return { status: "ignored" };
  const activityID = String(process.env.SUPERPLANE_ACTIVITY_ID || "").trim();
  const body = serializeAgentMessage(message, activityID);
  return requestJSON("POST", "/api/v1/runner/planning-sessions/agent-messages", body);
}

module.exports = { recordAgentMessage };
