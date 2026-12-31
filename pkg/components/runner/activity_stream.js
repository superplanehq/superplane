#!/usr/bin/env node
"use strict";
const { readRunnerToken, hasRunnerCredentials } = require("./runner_credentials");

const crypto = require("crypto");
const fs = require("fs");
const path = require("path");

const ACTIVITY_SCHEMA_VERSION = 2;
const DEFAULT_LIMITS = Object.freeze({
  commandBytes: 16 * 1024,
  contentBytes: 64 * 1024,
  toolOutputBytes: 32 * 1024,
  toolOutputHeadBytes: 8 * 1024,
  snapshotBytes: 256 * 1024,
});
const SECRET_NAME_PATTERN = /(api[_-]?key|token|secret|password|credential)/i;
const ANSI_PATTERN = /[\u001B\u009B][[\]()#;?]*(?:(?:(?:[a-zA-Z\d]*(?:;[-a-zA-Z\d\/#&.:=?%@~_]+)*)?\u0007)|(?:(?:\d{1,4}(?:[;:]\d{0,4})*)?[\dA-PR-TZcf-nq-uy=><~]))/g;
const UNSAFE_CONTROL_PATTERN = /[\u0000-\u0008\u000B\u000C\u000E-\u001A\u001C-\u001F\u007F]/g;

function analysisActivityEnabled(env) {
  return (
    String((env && env.SUPERPLANE_PLANNING_SESSION_KIND) || "") === "work_order_analysis" &&
    Boolean(String((env && env.SUPERPLANE_PLANNING_SESSION_ID) || "").trim())
  );
}

function normalizeTerminalText(value) {
  const withoutAnsi = String(value || "").replace(ANSI_PATTERN, "").replace(UNSAFE_CONTROL_PATTERN, "");
  const lines = withoutAnsi.split("\n").map((line) => line.split("\r").filter(Boolean).at(-1) || "");
  return lines.join("\n");
}

function secretValues(env) {
  let selectedNames = [];
  try {
    selectedNames = JSON.parse(env?.SUPERPLANE_SECRET_ENV_NAMES || "[]");
  } catch (_error) {
    // Keep credential-pattern masking when registration metadata is malformed.
  }
  const selected = new Set(Array.isArray(selectedNames) ? selectedNames : []);
  const secrets = Object.entries(env || {})
    .filter(([name, value]) =>
      String(value || "").length > 0 &&
      (selected.has(name) || name === "SUPERPLANE_CURSOR_PROXY_TOKEN" || (SECRET_NAME_PATTERN.test(name) && String(value).length >= 8)))
    .map(([, value]) => String(value));
  if (env?.SUPERPLANE_RUNNER_TOKEN_FILE) {
    try { secrets.push(readRunnerToken(env)); } catch { /* The token is unavailable. */ }
  }
  return secrets.sort((left, right) => right.length - left.length);
}

function escapeRegExp(value) {
  return value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

function redactSensitiveText(value, env = process.env) {
  return createTextRedactor(env)(value);
}

function createTextRedactor(env) {
  const secrets = secretValues(env);
  const subscription = subscriptionRedactor(env);
  const redactSubscription = subscription?.createSecretRedactor
    ? subscription.createSecretRedactor(env)
    : (text) => subscription ? subscription.redactSecrets(text, env) : text;
  return (value) => redactText(value, secrets, redactSubscription);
}

function redactText(value, secrets, redactSubscription) {
  let text = normalizeTerminalText(value);
  if (secrets.length > 0) {
    text = text.replace(new RegExp(secrets.map(escapeRegExp).join("|"), "g"), "[REDACTED]");
  }
  text = redactSubscription(text);
  text = text
    .replace(/\bBearer\s+[A-Za-z0-9._~+/=-]+/gi, "Bearer [REDACTED]")
    .replace(/\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b/g, "[REDACTED]")
    .replace(/\b(?:sk|rk|gh[pousr]|github_pat|xox[baprs]|glpat|npm_)-?[A-Za-z0-9_-]{8,}\b/g, "[REDACTED]")
    .replace(/\b(?:AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{35})\b/g, "[REDACTED]")
    .replace(
      /([?&](?:access[_-]?token|api[_-]?key|token|key|secret|password|signature|sig|credential)=)[^&#\s]*/gi,
      "$1[REDACTED]",
    )
    .replace(/(https?:\/\/)[^/@\s]+:[^/@\s]+@/gi, "$1[REDACTED]@");
  return text;
}

function subscriptionRedactor(env) {
  const taskDir = env.SUPERPLANE_TASK_DIR;
  if (!taskDir) return null;
  const candidates = [
    path.join(taskDir, "codex_subscription.js"),
    path.join(__dirname, "codex", "codex_subscription.js"),
  ];
  const file = candidates.find((candidate) => fs.existsSync(candidate));
  if (!file) return null;
  const subscription = require(file);
  return typeof subscription.redactSecrets === "function" ? subscription : null;
}

function sanitizeLogValue(value, env = process.env) {
  return sanitizeValue(value, createTextRedactor(env));
}

function sanitizeDiagnostic(value, env) {
  const redact = createTextRedactor(env);
  const omitField = /authorization|headers?|cookies?|stack|^image$|image[_-]?data|base64|binary|private[_-]?key/i;
  function clean(item) {
    if (typeof item === "string") {
      try {
        if (/^\s*[\[{]/.test(item)) return JSON.stringify(clean(JSON.parse(item)));
      } catch { /* The diagnostic contains plain text. */ }
      return redact(item)
        .replace(/^\s*at\s+.*$/gm, "")
        .replace(/\b(?:[\w-]*headers?|[\w-]*authorization|[\w-]*cookie|[\w-]*(?:api[_-]?key|token|secret|password|credential))["']?\s*[:=][^\r\n]*/gi, "[REDACTED]")
        .replace(/data:[^\s,]+;base64,[A-Za-z0-9+/=]+/gi, "[binary content omitted]");
    }
    if (Buffer.isBuffer(item) || ArrayBuffer.isView(item) || item instanceof ArrayBuffer ||
        ["image", "audio", "resource", "Buffer"].includes(item?.type)) return "[binary content omitted]";
    if (Array.isArray(item)) return item.map(clean);
    if (!item || typeof item !== "object") return item;
    return Object.fromEntries(Object.entries(item)
      .filter(([key]) => !SECRET_NAME_PATTERN.test(key) && !omitField.test(key))
      .map(([key, field]) => [redact(key), clean(field)]));
  }
  const safe = clean(value);
  return typeof safe === "string" ? safe : JSON.stringify(safe);
}

function sanitizeValue(value, redact) {
  if (typeof value === "string") return sanitizeText(value, redact);
  if (Array.isArray(value)) return value.map((item) => sanitizeValue(item, redact));
  if (!value || typeof value !== "object") return value;
  if (value.type === "image") {
    return {
      type: "image",
      ...(value.mimeType ? { mimeType: redact(value.mimeType) } : {}),
      summary: "[image content omitted from logs]",
    };
  }
  return Object.fromEntries(Object.entries(value).map(([key, item]) => [redact(key), sanitizeValue(item, redact)]));
}

function sanitizeLogText(value, env = process.env, options = {}) {
  const text = sanitizeText(value, createTextRedactor(env));
  if (!options.incomplete) return text;
  // A later output batch may complete a registered credential.
  for (const secret of secretValues(env)) {
    for (let length = Math.min(text.length, secret.length - 1); length > 0; length--) {
      if (text.endsWith(secret.slice(0, length))) {
        return text.slice(0, -length) + "[REDACTED]";
      }
    }
  }
  return text;
}

function sanitizeText(value, redact) {
  const text = String(value || "");
  const trimmed = text.trim();
  if ((trimmed.startsWith("{") && trimmed.endsWith("}")) || (trimmed.startsWith("[") && trimmed.endsWith("]"))) {
    try {
      const start = text.indexOf(trimmed);
      return `${text.slice(0, start)}${JSON.stringify(sanitizeValue(JSON.parse(trimmed), redact))}${text.slice(start + trimmed.length)}`;
    } catch (_error) {
      // The value is normal text that happens to look like JSON.
    }
  }
  return redact(text);
}

function byteLength(value) {
  return Buffer.byteLength(String(value || ""), "utf8");
}

function sliceBytes(value, maxBytes, fromEnd = false) {
  const text = String(value || "");
  if (byteLength(text) <= maxBytes) {
    return text;
  }
  const buffer = Buffer.from(text, "utf8");
  if (fromEnd) {
    let start = buffer.length - maxBytes;
    while ((buffer[start] & 0xc0) === 0x80) start++;
    return buffer.subarray(start).toString("utf8");
  }
  let end = maxBytes;
  while ((buffer[end] & 0xc0) === 0x80) end--;
  return buffer.subarray(0, end).toString("utf8");
}

function boundedText(value, maxBytes) {
  const text = String(value || "");
  return byteLength(text) <= maxBytes ? { text, truncated: false } : { text: sliceBytes(text, maxBytes), truncated: true };
}

function boundedOutput(value, maxBytes, headBytes) {
  const text = String(value || "");
  if (byteLength(text) <= maxBytes) {
    return { text, truncated: false };
  }
  const safeHeadBytes = Math.min(headBytes, maxBytes);
  const tailBytes = Math.max(0, maxBytes - safeHeadBytes);
  return {
    text: `${sliceBytes(text, safeHeadBytes)}${sliceBytes(text, tailBytes, true)}`,
    truncated: true,
  };
}

function boundedOutputStreams(streams, maxBytes, headBytes) {
  if (streams.reduce((total, output) => total + byteLength(output.text), 0) <= maxBytes) {
    return streams;
  }
  return [
    ...takeOutputStreams(streams, headBytes, false),
    ...takeOutputStreams(streams, maxBytes - headBytes, true),
  ];
}

function takeOutputStreams(streams, maxBytes, fromEnd) {
  const selected = [];
  let remaining = maxBytes;
  const values = fromEnd ? [...streams].reverse() : streams;
  for (const output of values) {
    if (remaining <= 0) break;
    const text = sliceBytes(output.text, remaining, fromEnd);
    const entry = { stream: output.stream, text };
    if (fromEnd) selected.unshift(entry);
    else selected.push(entry);
    remaining -= byteLength(text);
  }
  return selected;
}

function terminalStatus(status) {
  const value = String(status || "");
  return ["passed", "failed", "cancelled", "timed_out", "interrupted"].includes(value) ? value : "failed";
}

function createActivityStream(options = {}) {
  const env = options.env || process.env;
  const enabled = analysisActivityEnabled(env);
  const provider = String(options.provider || "agent");
  const turn = Number.isFinite(Number(options.turn)) ? Number(options.turn) : 1;
  const activityId = String(options.activityId || crypto.randomUUID());
  const now = options.now || Date.now;
  const writeRecord = options.writeRecord || ((record) => process.stdout.write(`${JSON.stringify(record)}\n`));
  const limits = { ...DEFAULT_LIMITS, ...(options.limits || {}) };
  const items = [];
  const contents = new Map();
  const tools = new Map();
  const seenToolIds = new Set();
  let sequence = 0;
  let startedAt = null;
  let completedAt = null;
  let status = "running";
  let persistence;
  const pendingLines = new Map();
  let lineTimer;

  if (enabled) {
    env.SUPERPLANE_ACTIVITY_ID = activityId;
    persistence = createSnapshotPersistence({ env, activityId, getSnapshot: snapshot, fetchImpl: options.fetch });
  }

  function emit(record, persistImmediately = false) {
    if (!enabled) {
      return;
    }
    sequence += 1;
    writeRecord(sanitizeLogValue({
      ...record,
      schema_version: ACTIVITY_SCHEMA_VERSION,
      event_id: `${activityId}:${sequence}`,
      activity_id: activityId,
      sequence,
      timestamp: new Date(now()).toISOString(),
      provider,
      turn,
    }, env));
    persistence.schedule(persistImmediately);
  }

  function queueLine(key, record) {
    const existing = pendingLines.get(key);
    const text = `${existing ? existing.text : ""}${record.text || ""}`;
    pendingLines.set(key, { ...record, text });
    if (text.includes("\n") || byteLength(text) >= 1024) {
      flushLine(key);
      return;
    }
    if (!lineTimer) {
      lineTimer = setTimeout(flushLines, 50);
      lineTimer.unref?.();
    }
  }

  function flushLine(key) {
    const record = pendingLines.get(key);
    if (!record) {
      return;
    }
    pendingLines.delete(key);
    // Leave room for Go JSON escaping and log metadata.
    const chunks = String(record.text || "").match(/[\s\S]{1,8192}/gu) || [""];
    for (const text of chunks) emit({ ...record, text });
  }

  function flushLines() {
    if (lineTimer) {
      clearTimeout(lineTimer);
      lineTimer = undefined;
    }
    for (const key of [...pendingLines.keys()]) {
      flushLine(key);
    }
  }

  function start() {
    if (startedAt !== null || !enabled) {
      return;
    }
    startedAt = now();
    emit({ type: "activity_start", started_at: startedAt }, true);
  }

  function ensureStarted() {
    if (startedAt === null) {
      start();
    }
  }

  function startContent(kind, id, options = {}) {
    if (!enabled || contents.has(id)) {
      return;
    }
    ensureStarted();
    const providerStartedAt = Number(options.startedAt);
    const startedAt = Number.isFinite(providerStartedAt) ? providerStartedAt : now();
    const item = { type: "content", id, kind, text: "", status: "running", started_at: startedAt, truncated: false };
    contents.set(id, item);
    items.push(item);
    emit({ type: "content_start", id, channel: kind, started_at: item.started_at }, true);
  }

  function appendContent(kind, id, rawText) {
    if (!enabled || !rawText) {
      return;
    }
    if (!contents.has(id)) {
      startContent(kind, id);
    }
    const item = contents.get(id);
    const text = redactSensitiveText(rawText, env);
    const previousText = item.text;
    const bounded = boundedText(item.text + text, limits.contentBytes);
    const becameTruncated = bounded.truncated && !item.truncated;
    item.text = bounded.text;
    item.truncated ||= bounded.truncated;
    const acceptedText = bounded.text.startsWith(previousText) ? bounded.text.slice(previousText.length) : "";
    if (acceptedText || becameTruncated) {
      queueLine(`content:${id}`, {
        type: "line",
        text: acceptedText,
        channel: kind,
        content_id: id,
        truncated: item.truncated,
      });
    }
  }

  function endContent(id, options = {}) {
    const item = contents.get(id);
    if (!item || item.status !== "running") {
      return;
    }
    flushLine(`content:${id}`);
    item.status = "passed";
    const providerEndedAt = Number(options.endedAt);
    const endedAt = Number.isFinite(providerEndedAt) ? providerEndedAt : now();
    item.duration_ms = Math.max(0, endedAt - item.started_at);
    emit({ type: "content_end", id, channel: item.kind, duration_ms: item.duration_ms, truncated: item.truncated }, true);
  }

  function startTool(input) {
    if (!enabled) {
      return String((input && input.id) || "");
    }
    ensureStarted();
    const id = String((input && input.id) || `tool-${sequence + 1}`);
    if (seenToolIds.has(id)) {
      return id;
    }
    seenToolIds.add(id);
    const command = boundedText(redactSensitiveText((input && input.input) || "", env), limits.commandBytes);
    const item = {
      type: "tool",
      id,
      kind: String((input && input.kind) || "tool"),
      name: String((input && input.name) || (input && input.kind) || "tool"),
      input: command.text,
      output: "",
      output_streams: [],
      status: "running",
      started_at: now(),
      truncated: command.truncated,
    };
    tools.set(id, item);
    items.push(item);
    emit(
      {
        type: "activity_tool_start",
        id,
        kind: item.kind,
        name: item.name,
        text: item.input || item.name,
        input: item.input,
        started_at: item.started_at,
        truncated: item.truncated,
      },
      true,
    );
    return id;
  }

  function updateToolInput(id, rawInput, complete = false, details = {}) {
    const item = tools.get(id);
    if (!item || item.status !== "running") {
      return;
    }
    if (rawInput !== undefined) {
      const input = boundedText(redactSensitiveText(rawInput, env), limits.commandBytes);
      item.input = input.text;
      item.truncated ||= input.truncated;
    }
    if (details.providerStatus) {
      item.provider_status = boundedText(redactSensitiveText(details.providerStatus, env), 256).text;
    }
    item.truncated ||= details.truncated === true;
    emit({ type: "tool_input_delta", id, input: item.input, complete, truncated: item.truncated, provider_status: item.provider_status });
  }

  function appendToolOutput(id, rawText, outputStream = "stdout") {
    const item = tools.get(id);
    if (!item || item.status !== "running" || !rawText) {
      return;
    }
    const text = sanitizeLogText(rawText, env);
    const output = boundedOutput(item.output + text, limits.toolOutputBytes, limits.toolOutputHeadBytes);
    item.output = output.text;
    item.truncated ||= output.truncated;
    item.output_streams = boundedOutputStreams(
      [...item.output_streams, { stream: outputStream, text }],
      limits.toolOutputBytes,
      limits.toolOutputHeadBytes,
    );
    queueLine(`tool:${id}:${outputStream}`, {
      type: "line",
      text: boundedOutput(text, limits.toolOutputBytes, limits.toolOutputHeadBytes).text,
      channel: "tool_output",
      tool_id: id,
      output_stream: outputStream,
      truncated: item.truncated,
    });
  }

  function endTool(id, result = {}) {
    const item = tools.get(id);
    if (!item || item.status !== "running") {
      return;
    }
    flushLine(`tool:${id}:stdout`);
    flushLine(`tool:${id}:stderr`);
    item.status = terminalStatus(result.status);
    item.duration_ms = Math.max(0, now() - item.started_at);
    if (result.exitCode !== undefined) {
      item.exit_code = Number(result.exitCode);
    }
    if (result.signal) {
      item.signal = String(result.signal);
    }
    emit(
      {
        type: "activity_tool_end",
        id,
        kind: item.kind,
        status: item.status,
        duration_ms: item.duration_ms,
        exit_code: item.exit_code,
        signal: item.signal,
        provider_status: item.provider_status,
        truncated: item.truncated,
      },
      true,
    );
  }

  function notice(code, message) {
    if (!enabled) {
      return;
    }
    ensureStarted();
    const text = redactSensitiveText(message, env);
    items.push({ type: "notice", id: `notice-${sequence + 1}`, code, text, created_at: now() });
    emit({ type: "activity_notice", code, message: text }, true);
  }

  function end(nextStatus, details = {}) {
    if (!enabled || completedAt !== null) {
      return;
    }
    ensureStarted();
    for (const item of contents.values()) {
      if (item.status === "running") {
        endContent(item.id);
      }
    }
    for (const item of tools.values()) {
      if (item.status === "running") {
        endTool(item.id, { status: details.pendingToolStatus ?? nextStatus });
      }
    }
    status = terminalStatus(nextStatus);
    completedAt = now();
    emit(
      {
        type: "activity_end",
        status,
        duration_ms: Math.max(0, completedAt - startedAt),
        message: details.message ? redactSensitiveText(details.message, env) : undefined,
      },
      true,
    );
  }

  function snapshot() {
    const value = sanitizeLogValue({
      schema_version: ACTIVITY_SCHEMA_VERSION,
      activity_id: activityId,
      provider,
      turn,
      sequence,
      status,
      started_at: startedAt,
      completed_at: completedAt,
      items: items.map(snapshotItem),
    }, env);
    if (byteLength(JSON.stringify(value)) <= limits.snapshotBytes) {
      return value;
    }
    const compactItems = value.items.map((item) => {
      if (item.type !== "tool" || item.status !== "passed") {
        return item;
      }
      return { ...item, output: item.output ? "… output omitted …" : "", output_streams: [], truncated: true };
    });
    return fitSnapshotToLimit({ ...value, items: compactItems, truncated: true }, limits.snapshotBytes);
  }

  function snapshotItem(item) {
    if (item.type !== "tool") {
      return { ...item };
    }
    return {
      ...item,
      output_streams: item.output_streams,
    };
  }

  return {
    enabled,
    activityId,
    start,
    startContent,
    appendContent,
    endContent,
    startTool,
    updateToolInput,
    appendToolOutput,
    endTool,
    notice,
    end,
    snapshot,
    flush: ({ finalDeadline } = {}) => {
      flushLines();
      if (!persistence) return Promise.resolve();
      return finalDeadline === undefined ? persistence.flush() : persistence.flushFinal(finalDeadline);
    },
  };
}

function fitSnapshotToLimit(snapshot, maxBytes) {
  if (byteLength(JSON.stringify(snapshot)) <= maxBytes) {
    return snapshot;
  }
  const items = snapshot.items.map((item) => {
    if (item.type === "content") {
      return { ...item, text: boundedText(item.text, 8 * 1024).text, truncated: true };
    }
    if (item.type === "tool") {
      return {
        ...item,
        input: boundedText(item.input, 4 * 1024).text,
        output: item.status === "passed" ? "" : boundedOutput(item.output, 8 * 1024, 2 * 1024).text,
        output_streams: [],
        truncated: true,
      };
    }
    return { ...item, text: boundedText(item.text, 2 * 1024).text };
  });
  const compact = { ...snapshot, items };
  if (byteLength(JSON.stringify(compact)) <= maxBytes) {
    return compact;
  }

  let omittedItems = 0;
  while (compact.items.length > 0 && byteLength(JSON.stringify(compact)) > maxBytes) {
    const successfulTool = compact.items.findIndex((item) => item.type === "tool" && item.status === "passed");
    compact.items.splice(successfulTool >= 0 ? successfulTool : 0, 1);
    omittedItems += 1;
  }
  if (omittedItems > 0) {
    const marker = {
      type: "notice",
      id: "snapshot-truncated",
      code: "snapshot_truncated",
      text: `${omittedItems} older activity items were omitted.`,
    };
    compact.items.unshift(marker);
    while (compact.items.length > 1 && byteLength(JSON.stringify(compact)) > maxBytes) {
      compact.items.splice(1, 1);
      omittedItems += 1;
      marker.text = `${omittedItems} older activity items were omitted.`;
    }
  }
  return compact;
}

function createSnapshotPersistence({ env, activityId, getSnapshot, fetchImpl }) {
  const baseURL = String(env.SUPERPLANE_BASE_URL || "").replace(/\/$/, "");
  const request = fetchImpl || globalThis.fetch;
  const enabled = Boolean(baseURL && (hasRunnerCredentials(env) || env.SUPERPLANE_RUN_TOKEN) && typeof request === "function");
  let timer;
  let dirty = false;
  let finalizing = false;
  let pending = Promise.resolve();

  const requestTimeoutMs = 10000;

  async function persist(timeoutMs = requestTimeoutMs) {
    if (!enabled) {
      return;
    }
    const response = await request(
      `${baseURL}/api/v1/runner/planning-sessions/activities/${encodeURIComponent(activityId)}`,
      {
        method: "PUT",
        headers: {
          Authorization: `Bearer ${readRunnerToken(env, "SUPERPLANE_RUN_TOKEN")}`,
          Accept: "application/json",
          "Content-Type": "application/json",
          "ngrok-skip-browser-warning": "1",
        },
        body: JSON.stringify(getSnapshot()),
        signal: AbortSignal.timeout(timeoutMs),
      },
    );
    if (!response.ok) {
      throw Object.assign(new Error(`activity snapshot request failed (${response.status})`), { status: response.status });
    }
  }

  function queue() {
    if (!dirty) {
      return;
    }
    dirty = false;
    pending = pending.then(() => finalizing ? undefined : persist()).catch(() => {
      dirty = true;
    });
  }

  function schedule(immediate) {
    if (!enabled) {
      return;
    }
    dirty = true;
    if (immediate) {
      if (timer) {
        clearTimeout(timer);
        timer = undefined;
      }
      queue();
      return;
    }
    if (!timer) {
      timer = setTimeout(() => {
        timer = undefined;
        queue();
      }, 1000);
      timer.unref?.();
    }
  }

  function stopTimer() {
    if (timer) {
      clearTimeout(timer);
      timer = undefined;
    }
  }

  async function flush() {
    stopTimer();
    queue();
    await pending;
    if (dirty) {
      queue();
      await pending;
    }
  }

  async function flushFinal(deadline) {
    finalizing = true;
    stopTimer();
    // Reserve time for a retry even if the first request times out.
    const firstTimeout = Math.min(requestTimeoutMs, Math.floor((deadline - performance.now()) / 2));
    if (firstTimeout < 1) return;
    try {
      await persist(firstTimeout);
    } catch (error) {
      const retryTimeout = Math.min(requestTimeoutMs, Math.floor(deadline - performance.now()));
      if (retryTimeout < 1 || !isRetryableSnapshotError(error)) throw error;
      await persist(retryTimeout);
    }
  }

  return { schedule, flush, flushFinal };
}

function isRetryableSnapshotError(error) {
  // Node fetch rejects with TypeError for network failures.
  return error instanceof TypeError || error?.name === "TimeoutError" ||
    error?.status === 408 || (error?.status >= 500 && error.status < 600);
}

module.exports = {
  ACTIVITY_SCHEMA_VERSION,
  analysisActivityEnabled,
  boundedText,
  createActivityStream,
  normalizeTerminalText,
  redactSensitiveText,
  sanitizeDiagnostic,
  sanitizeLogText,
  sanitizeLogValue,
};
