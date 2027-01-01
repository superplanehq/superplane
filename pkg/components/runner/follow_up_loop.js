#!/usr/bin/env node
"use strict";
const { readRunnerToken } = require("./runner_credentials");

/**
 * Planning-session only. After the hello prompt, wait on SuperPlane and
 * run each user message as the next Claude Code prompt (--continue).
 * After IDLE_TIMEOUT_MS with no user message, exit so the runner task
 * finishes and SuperPlane closes the session. A later message starts a
 * new runner task with the analysis rewind.
 * Line automations never ship this script.
 */

const fs = require("fs");
const path = require("path");
const { spawn, spawnSync } = require("child_process");
const { MAX_ATTACHMENT_BYTES } = require("./attachment_limit");

const HOLD_SECONDS = 45;
const IDLE_TIMEOUT_MS = 5 * 60 * 1000;
const WAIT_RETRY_SECONDS = 1;
const FOLLOW_UP_CMD_INDEX_BASE = 1000;
const MAX_UNREACHABLE_WAITS = 8;
const MAX_ATTACHMENT_PREPARE_ATTEMPTS = 3;
const WAIT_FETCH_TIMEOUT_MS = (HOLD_SECONDS + 15) * 1000;
const NIL_UUID = "00000000-0000-0000-0000-000000000000";
const UUID_PATTERN =
  /^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/;
const IMAGE_CONTENT_TYPES = {
  "image/png": ".png",
  "image/jpeg": ".jpg",
  "image/jpg": ".jpg",
  "image/gif": ".gif",
  "image/webp": ".webp",
};
const ATTACHMENT_DOWNLOAD_TIMEOUT_MS = 15_000;
const MAX_ATTACHMENT_REDIRECTS = 3;

function nextAction(result) {
  const status = result && result.status ? String(result.status) : "";
  if (status === "ended") {
    return { type: "exit", code: 0 };
  }
  if (status === "message") {
    const text = String((result && result.text) || "").trim();
    const continuation = String((result && result.continuation) || "").trim();
    if (text || continuation) {
      const action = {
        type: "prompt",
        text,
        files: Array.isArray(result.files) ? result.files : [],
      };
      if (continuation) {
        action.continuation = continuation;
      }
      return action;
    }
    return { type: "wait" };
  }
  return { type: "wait" };
}

function readEnv(name) {
  const value = String(process.env[name] || "").trim();
  if (!value) {
    throw new Error(`${name} is required`);
  }
  return value;
}

async function safeWaitRequest(doFetch) {
  let response;
  let text;
  try {
    response = await doFetch();
    text = await response.text();
  } catch {
    return { status: "pending", unreachable: true };
  }
  let parsed = {};
  if (text) {
    try {
      parsed = JSON.parse(text);
    } catch {
      parsed = { message: text };
    }
  }
  return interpretWaitResponse(response.status, parsed, text);
}

function conversationToken() {
  const dedicated = String(process.env.SUPERPLANE_CONVERSATION_TOKEN || "").trim();
  if (dedicated) {
    return dedicated;
  }
  return readRunnerToken(process.env, "SUPERPLANE_RUN_TOKEN");
}

async function requestJSON(method, urlPath) {
  const baseURL = readEnv("SUPERPLANE_BASE_URL").replace(/\/$/, "");
  const token = conversationToken();
  const send = (token) =>
    fetch(`${baseURL}${urlPath}`, {
      method,
      headers: {
        Authorization: `Bearer ${token}`,
        Accept: "application/json",
        "ngrok-skip-browser-warning": "1",
      },
      signal: AbortSignal.timeout(WAIT_FETCH_TIMEOUT_MS),
    });
  return safeWaitRequest(async () => {
    const response = await send(token);
    if (response.status === 401 && process.env.SUPERPLANE_RUNNER_TOKEN_FILE) {
      const currentToken = conversationToken();
      if (currentToken !== token) {
        await response.body?.cancel();
        return send(currentToken);
      }
    }
    return response;
  });
}

function waitResponseMessage(parsed, text) {
  return String((parsed && (parsed.message || parsed.error)) || text || "");
}

function isPlanningSessionGone(status, parsed, text) {
  if (status !== 404) {
    return false;
  }
  const message = waitResponseMessage(parsed, text);
  return /planning session not found/i.test(message) || /task chat not found/i.test(message);
}

function isTransientWaitFailure(status, parsed) {
  if (status === 401 || status === 400) {
    return false;
  }
  if (status >= 400) {
    return true;
  }
  return Boolean(parsed && (parsed.retryable === true || parsed.cloudflare_error === true));
}

function interpretWaitResponse(status, parsed, text) {
  if (status === 403 || status === 409 || isPlanningSessionGone(status, parsed, text)) {
    return { status: "ended" };
  }
  if (status >= 200 && status < 300) {
    return parsed && typeof parsed === "object" ? parsed : {};
  }
  if (isTransientWaitFailure(status, parsed)) {
    return { status: "pending" };
  }
  throw new Error(waitResponseMessage(parsed, text) || `HTTP ${status}`);
}

async function waitOnce() {
  const waitPath = String(process.env.SUPERPLANE_CONVERSATION_WAIT_PATH || "").trim() || "/api/v1/runner/task-chats/wait";
  return requestJSON("GET", `${waitPath}?hold_seconds=${HOLD_SECONDS}`);
}

function parseUUID(value) {
  const id = String(value || "").trim();
  if (!UUID_PATTERN.test(id) || id.toLowerCase() === NIL_UUID) {
    return "";
  }
  return id;
}

function fileIDFromHMACSignedURL(parsed) {
  const trimmed = parsed.pathname.replace(/^\/+|\/+$/g, "");
  const prefix = "api/v1/public/files/";
  if (!trimmed.startsWith(prefix)) {
    return "";
  }
  return parseUUID(trimmed.slice(prefix.length));
}

function isObjectStorageHost(host) {
  const value = String(host || "").toLowerCase();
  if (value === "storage.googleapis.com" || value.endsWith(".storage.googleapis.com")) {
    return true;
  }
  if (value.endsWith(".blob.core.windows.net")) {
    return true;
  }
  if (value === "s3.amazonaws.com" || value.endsWith(".s3.amazonaws.com")) {
    return true;
  }
  if (!value.endsWith(".amazonaws.com")) {
    return false;
  }
  return value.startsWith("s3.") || value.includes(".s3.") || value.includes(".s3-");
}

function fileIDFromObjectSignedURL(parsed) {
  if (!isObjectStorageHost(parsed.hostname)) {
    return "";
  }
  return parseUUID(path.posix.basename(parsed.pathname.replace(/\/+$/g, "")));
}

function fileIDFromSignedURL(raw) {
  let parsed;
  try {
    parsed = new URL(String(raw || "").trim());
  } catch {
    return "";
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    return "";
  }
  if (parsed.searchParams.get("sp_file") !== "1") {
    return "";
  }
  return fileIDFromHMACSignedURL(parsed) || fileIDFromObjectSignedURL(parsed);
}

function allowedAppHosts(env = process.env) {
  const hosts = new Set();
  for (const name of ["SUPERPLANE_BASE_URL", "BASE_URL"]) {
    const raw = String((env && env[name]) || "").trim();
    if (!raw) {
      continue;
    }
    try {
      const parsed = new URL(raw);
      if (parsed.hostname) {
        hosts.add(parsed.hostname.toLowerCase());
      }
    } catch {
      // Ignore invalid base URLs.
    }
  }
  return hosts;
}

function isAllowedSignedDownloadURL(raw, env = process.env) {
  if (!fileIDFromSignedURL(raw)) {
    return false;
  }
  let parsed;
  try {
    parsed = new URL(String(raw || "").trim());
  } catch {
    return false;
  }
  if (isObjectStorageHost(parsed.hostname)) {
    return true;
  }
  return allowedAppHosts(env).has(String(parsed.hostname || "").toLowerCase());
}

function signedFileURLs(text) {
  const seen = new Set();
  const urls = [];
  const matches = String(text || "").match(/https?:\/\/[^\s)\]>"']+/g) || [];
  for (const match of matches) {
    if (!fileIDFromSignedURL(match) || seen.has(match)) {
      continue;
    }
    seen.add(match);
    urls.push(match);
  }
  return urls;
}

function attachmentFilename(raw, index, extension) {
  let base = "file";
  try {
    const name = path.posix.basename(new URL(raw).pathname);
    if (name && name !== "." && name !== "/") {
      base = name;
    }
  } catch {
    // Keep the fallback name.
  }
  let cleaned = "";
  for (const char of path.basename(base)) {
    if (/[a-zA-Z0-9._-]/.test(char)) {
      cleaned += char;
    }
  }
  if (!cleaned || cleaned === ".") {
    cleaned = "file";
  }
  const ext = extension && !cleaned.toLowerCase().endsWith(extension) ? extension : "";
  return `${String(index).padStart(2, "0")}-${cleaned}${ext}`;
}

function nextAttachmentIndex(dir) {
  let max = 0;
  let names = [];
  try {
    names = fs.readdirSync(dir);
  } catch {
    return 1;
  }
  for (const name of names) {
    const match = String(name).match(/^(\d+)-/);
    if (match) {
      max = Math.max(max, Number(match[1]));
    }
  }
  return max + 1;
}

function sniffImageExtension(bytes) {
  if (
    bytes.length >= 8 &&
    bytes[0] === 0x89 &&
    bytes[1] === 0x50 &&
    bytes[2] === 0x4e &&
    bytes[3] === 0x47
  ) {
    return ".png";
  }
  if (bytes.length >= 3 && bytes[0] === 0xff && bytes[1] === 0xd8 && bytes[2] === 0xff) {
    return ".jpg";
  }
  if (bytes.length >= 6) {
    const header = bytes.toString("ascii", 0, 6);
    if (header === "GIF87a" || header === "GIF89a") {
      return ".gif";
    }
  }
  if (
    bytes.length >= 12 &&
    bytes.toString("ascii", 0, 4) === "RIFF" &&
    bytes.toString("ascii", 8, 12) === "WEBP"
  ) {
    return ".webp";
  }
  return "";
}

function extensionForContentType(value) {
  const type = String(value || "")
    .split(";")[0]
    .trim()
    .toLowerCase();
  return IMAGE_CONTENT_TYPES[type] || "";
}

async function responseBytesLimited(response, maxBytes) {
  const declared = Number(
    response && response.headers && typeof response.headers.get === "function"
      ? response.headers.get("content-length")
      : "",
  );
  if (Number.isFinite(declared) && declared > maxBytes) {
    throw new Error(`attachment exceeds ${maxBytes} bytes`);
  }
  if (response && response.body && typeof response.body.getReader === "function") {
    const reader = response.body.getReader();
    const chunks = [];
    let total = 0;
    while (true) {
      const { done, value } = await reader.read();
      if (done) {
        break;
      }
      const size = value && value.byteLength ? value.byteLength : 0;
      total += size;
      if (total > maxBytes) {
        try {
          await reader.cancel();
        } catch {
          // The size limit already failed the download.
        }
        throw new Error(`attachment exceeds ${maxBytes} bytes`);
      }
      chunks.push(Buffer.from(value));
    }
    return Buffer.concat(chunks, total);
  }
  if (response && typeof response.arrayBuffer === "function") {
    const bytes = Buffer.from(await response.arrayBuffer());
    if (bytes.length > maxBytes) {
      throw new Error(`attachment exceeds ${maxBytes} bytes`);
    }
    return bytes;
  }
  if (response && Buffer.isBuffer(response.body)) {
    if (response.body.length > maxBytes) {
      throw new Error(`attachment exceeds ${maxBytes} bytes`);
    }
    return response.body;
  }
  throw new Error("attachment download returned no body");
}

function redirectLocation(response, currentURL) {
  const status = Number(response && response.status);
  if (status < 300 || status >= 400) {
    return "";
  }
  const location =
    response.headers && typeof response.headers.get === "function"
      ? response.headers.get("location")
      : "";
  if (!String(location || "").trim()) {
    return "";
  }
  return new URL(location, currentURL).toString();
}

async function fetchAttachment(url, fetchImpl, env) {
  let current = url;
  for (let hop = 0; hop <= MAX_ATTACHMENT_REDIRECTS; hop += 1) {
    if (!isAllowedSignedDownloadURL(current, env)) {
      throw new Error("attachment URL host is not allowed");
    }
    const response = await fetchImpl(current, {
      redirect: "manual",
      signal: AbortSignal.timeout(ATTACHMENT_DOWNLOAD_TIMEOUT_MS),
    });
    const next = redirectLocation(response, current);
    if (next) {
      current = next;
      continue;
    }
    if (!response || !response.ok) {
      throw new Error("download failed for attachment");
    }
    const bytes = await responseBytesLimited(response, MAX_ATTACHMENT_BYTES);
    if (bytes.length <= 0) {
      throw new Error("attachment file is empty");
    }
    const headerType =
      response.headers && typeof response.headers.get === "function"
        ? response.headers.get("content-type")
        : "";
    return { bytes, headerType };
  }
  throw new Error("attachment download redirected too many times");
}

async function downloadAttachment(dir, url, index, fetchImpl, env) {
  const { bytes, headerType } = await fetchAttachment(url, fetchImpl, env);
  const extension = extensionForContentType(headerType) || sniffImageExtension(bytes);
  const filename = attachmentFilename(url, index, extension);
  const destination = path.join(dir, filename);
  fs.writeFileSync(destination, bytes);
  return { path: destination, filename };
}

function replaceURL(text, url, replacement) {
  return text.split(url).join(replacement);
}

function indexedAttachmentForURL(taskDir, url) {
  const id = fileIDFromSignedURL(url);
  const files = loadManifest(taskDir).files || [];
  for (const file of files) {
    const dest = file && file.dest;
    if (!dest) {
      continue;
    }
    const local = path.join(taskDir, "attachments", dest);
    if (!fs.existsSync(local)) {
      continue;
    }
    if (file.url && file.url === url) {
      return { file, local };
    }
    if (id && file.id === id) {
      return { file, local };
    }
  }
  return null;
}

function indexedAttachmentIsImage(file) {
  const type = String((file && file.content_type) || "")
    .split(";")[0]
    .trim()
    .toLowerCase();
  if (type.startsWith("image/")) {
    return true;
  }
  if (file && file.kind === "image") {
    return true;
  }
  return /\.(png|jpe?g|gif|webp)$/i.test(String((file && (file.dest || file.filename)) || ""));
}

async function materializeFollowUpAttachments(taskDir, text, fetchImpl, env = process.env) {
  const urls = signedFileURLs(text);
  if (!taskDir || urls.length === 0) {
    return text;
  }
  const attachmentsDir = path.join(taskDir, "attachments");
  fs.mkdirSync(attachmentsDir, { recursive: true });
  const doFetch = fetchImpl || fetch;
  let nextIndex = nextAttachmentIndex(attachmentsDir);
  let next = text;
  const saved = [];
  let failed = 0;
  for (const url of urls) {
    const indexed = indexedAttachmentForURL(taskDir, url);
    if (indexed) {
      next = replaceURL(next, url, indexed.local);
      if (indexedAttachmentIsImage(indexed.file)) {
        saved.push({ path: indexed.local });
      }
      continue;
    }
    if (!isAllowedSignedDownloadURL(url, env)) {
      failed += 1;
      next = replaceURL(next, url, "");
      continue;
    }
    try {
      const file = await downloadAttachment(attachmentsDir, url, nextIndex, doFetch, env);
      nextIndex += 1;
      saved.push(file);
      next = replaceURL(next, url, file.path);
    } catch {
      failed += 1;
      next = replaceURL(next, url, "");
    }
  }
  const parts = [next];
  if (failed > 0) {
    parts.push(
      failed === 1
        ? "SuperPlane could not download 1 user image."
        : `SuperPlane could not download ${failed} user images.`,
    );
  }
  if (saved.length > 0) {
    const paths = saved.map((file) => file.path).join(", ");
    parts.push(`Call get_artifact with each of these paths and review the returned images: ${paths}.`);
  }
  return parts.join("\n\n");
}

async function prepareFollowUpText(text, helpers) {
  if (!helpers.taskDir) {
    return text;
  }
  const materialize = helpers.materializeAttachments || materializeFollowUpAttachments;
  return materialize(helpers.taskDir, text, helpers.fetch, helpers.env);
}

function persistAnalysisContinuation(taskDir, result) {
  if (!taskDir) {
    return;
  }
  const file = path.join(taskDir, "analysis_continuation.md");
  const text = String((result && result.continuation) || "").trim();
  if (!text) {
    try {
      fs.unlinkSync(file);
    } catch (_err) {
      // No previous rewind file.
    }
    return;
  }
  fs.writeFileSync(file, `${text}\n`);
}

function writePrompt(taskDir, text) {
  const dir = path.join(taskDir, "prompts");
  fs.mkdirSync(dir, { recursive: true });
  const file = path.join(dir, `follow-up-${Date.now()}.txt`);
  let instructions = "";
  try {
    instructions = fs.readFileSync(path.join(taskDir, "planning_additional_instructions.md"), "utf8");
  } catch (err) {
    if (err.code !== "ENOENT") {
      throw err;
    }
  }
  const prompt = instructions.trim() ? `${text}\n\n${instructions}` : text;
  fs.writeFileSync(file, `${prompt}\n`);
  return file;
}

function runPromptFile(taskDir, promptFile, model, extraArgs = []) {
  return new Promise((resolve, reject) => {
    const child = spawn(
      process.execPath,
      [path.join(taskDir, "run.js"), promptFile, model || "", ...extraArgs],
      {
        stdio: "inherit",
        env: { ...process.env, SUPERPLANE_ANALYSIS_REWIND: "yes" },
      },
    );
    child.on("error", reject);
    child.on("close", (code) => resolve(code == null ? 1 : code));
  });
}

function defaultSleep(ms) {
  return new Promise((resolve) => {
    setTimeout(resolve, ms);
  });
}

function writeLiveLogRecord(rec) {
  process.stdout.write(`${JSON.stringify(rec)}\n`);
}

function emitFollowUpCommandStart(text, index, startedAt, writeRecord) {
  writeRecord({
    type: "cmd_start",
    index,
    text,
    kind: "prompt",
    preview: text,
    started_at: startedAt,
  });
}

function emitFollowUpCommandEnd(index, code, startedAt, now, writeRecord) {
  writeRecord({
    type: "cmd_end",
    index,
    status: code === 0 ? "passed" : "failed",
    duration_ms: Math.max(0, now - startedAt),
  });
}

function followUpPromptText(action) {
  const text = String((action && action.text) || "").trim();
  const continuation = String((action && action.continuation) || "").trim();
  if (continuation && text) {
    return `${continuation}\n\n${text}`;
  }
  return continuation || text;
}

async function runFollowUpPrompt(action, helpers, followUpIndex) {
  const text = followUpPromptText(action);
  const writeRecord = helpers.writeLiveLogRecord || writeLiveLogRecord;
  const now = helpers.now || Date.now;
  const index = FOLLOW_UP_CMD_INDEX_BASE + followUpIndex;
  const startedAt = now();
  const attachmentError = await prepareAttachmentsWithRetry(action.files || [], helpers);
  const prompt = attachmentError
    ? `SuperPlane could not prepare the attached files after ${MAX_ATTACHMENT_PREPARE_ATTEMPTS} attempts. Tell the user to upload them again.\n\n${text}`
    : await prepareFollowUpText(text, helpers);
  emitFollowUpCommandStart(prompt, index, startedAt, writeRecord);
  const code = await helpers.runPrompt(prompt);
  emitFollowUpCommandEnd(index, code, startedAt, now(), writeRecord);
  return code;
}

async function prepareAttachmentsWithRetry(files, helpers) {
  const sleep = helpers.sleep || defaultSleep;
  const log = helpers.log || ((msg) => process.stderr.write(msg));
  for (let attempt = 1; attempt <= MAX_ATTACHMENT_PREPARE_ATTEMPTS; attempt += 1) {
    try {
      await maybePrepareAttachments(files, helpers);
      return "";
    } catch (err) {
      const message = err && err.message ? err.message : String(err);
      if (attempt === MAX_ATTACHMENT_PREPARE_ATTEMPTS) {
        log(`Attachment preparation failed after ${attempt} attempts: ${message}\n`);
        return message;
      }
      log(`Attachment preparation failed; retrying: ${message}\n`);
      await sleep(WAIT_RETRY_SECONDS * 1000);
    }
  }
  return "";
}

function maybePrepareAttachments(files, helpers) {
  if (typeof helpers.prepareAttachments === "function") {
    return helpers.prepareAttachments(files);
  }
  if (!files || files.length === 0) {
    return undefined;
  }
  prepareIncomingAttachments(readEnv("SUPERPLANE_TASK_DIR"), files);
  return undefined;
}

function attachmentKind(file) {
  if (file && file.kind === "hosted_video") {
    return "hosted_video";
  }
  const type = String((file && file.content_type) || "").split(";")[0].trim().toLowerCase();
  if (type.startsWith("audio/")) {
    return "audio";
  }
  if (type.startsWith("video/")) {
    return "video";
  }
  const name = String((file && (file.filename || file.dest)) || "").toLowerCase();
  if (/\.(mp3|m4a|wav|oga|ogg)$/.test(name)) {
    return "audio";
  }
  return /\.(mp4|webm|mov|ogv|m4v|mkv)$/.test(name) ? "video" : "file";
}

function sanitizeDestName(name, index) {
  const cleaned = String(name || "file")
    .split(/[/\\]/)
    .pop()
    .replace(/[^a-zA-Z0-9._-]/g, "");
  const base = cleaned && cleaned !== "." ? cleaned : "file";
  return `${String(index).padStart(2, "0")}-${base}`;
}

function loadManifest(taskDir) {
  const manifestPath = path.join(taskDir, "attachments", "manifest.json");
  if (!fs.existsSync(manifestPath)) {
    return {
      version: 1,
      policy: {},
      files: [],
    };
  }
  return JSON.parse(fs.readFileSync(manifestPath, "utf8"));
}

function saveManifest(taskDir, manifest) {
  const dir = path.join(taskDir, "attachments");
  fs.mkdirSync(dir, { recursive: true });
  fs.writeFileSync(path.join(dir, "manifest.json"), `${JSON.stringify(manifest, null, 2)}\n`);
}

function mergeManifestFiles(taskDir, incoming) {
  const manifest = loadManifest(taskDir);
  const files = Array.isArray(manifest.files) ? manifest.files : [];
  const seen = new Set(files.map((file) => file.id || file.url).filter(Boolean));
  let added = false;
  for (const file of incoming) {
    const key = file.id || file.url;
    if (!key || seen.has(key)) {
      continue;
    }
    seen.add(key);
    files.push({
      id: file.id || "",
      filename: file.filename || "file",
      content_type: file.content_type || "",
      size_bytes: file.size_bytes || 0,
      checksum: file.checksum || "",
      url: file.url || "",
      dest: sanitizeDestName(file.filename || file.url, files.length + 1),
      kind: attachmentKind(file),
      status: "pending",
    });
    added = true;
  }
  manifest.files = files;
  saveManifest(taskDir, manifest);
  const needsPreparation =
    added ||
    files.some(
      (file) =>
        file.status === "pending" ||
        ((file.kind === "video" || file.kind === "audio" || file.kind === "hosted_video") &&
          (file.status === "downloaded" || file.status === "partial")),
    );
  return { manifest, needsPreparation };
}

function runTaskScript(taskDir, name) {
  const script = path.join(taskDir, name);
  if (!fs.existsSync(script)) {
    throw new Error(
      `${name} is missing. Rebuild the runner image with ffmpeg, ffprobe, whisper-cli, and the Whisper model.`,
    );
  }
  const result = spawnSync("bash", [script], { stdio: "inherit", env: process.env });
  if (result.status !== 0) {
    throw new Error(`${name} failed with exit ${result.status == null ? 1 : result.status}`);
  }
}

function prepareIncomingAttachments(taskDir, incoming) {
  if (!incoming || incoming.length === 0) {
    return;
  }
  const { manifest, needsPreparation } = mergeManifestFiles(taskDir, incoming);
  if (!needsPreparation) {
    return;
  }
  runTaskScript(taskDir, "fetch_task_attachments.sh");
  runTaskScript(taskDir, "process_video_attachments.sh");
}

function isUnreachableWait(result) {
  return Boolean(result && result.unreachable);
}

function idleTimeoutReached(idleSince, now, idleTimeoutMs) {
  return now() - idleSince >= idleTimeoutMs;
}

async function postFollowUpFailureNotice(helpers, log) {
  const text = "The assistant did not finish this reply.";
  try {
    if (helpers && typeof helpers.postNotice === "function") {
      await helpers.postNotice(text);
      return;
    }
    const chatID = String(process.env.SUPERPLANE_TASK_CHAT_ID || "").trim();
    if (!chatID) {
      return;
    }
    const { createClient } = require("./superplane_mcp/client");
    await createClient(process.env).request("POST", "/api/v1/runner/task-chat/messages", { text });
  } catch (err) {
    log(`task chat notice was not saved: ${err && err.message ? err.message : err}\n`);
  }
}

async function runLoop(helpers) {
  const wait = helpers.waitOnce;
  const sleep = helpers.sleep || defaultSleep;
  const log = helpers.log || ((msg) => process.stderr.write(msg));
  const now = helpers.now || Date.now;
  const maxUnreachable = helpers.maxUnreachableWaits || MAX_UNREACHABLE_WAITS;
  const idleTimeoutMs = helpers.idleTimeoutMs || IDLE_TIMEOUT_MS;
  let followUpIndex = 0;
  let unreachableStreak = 0;
  // The idle clock counts only time spent waiting for the user. Agent work
  // on a follow-up prompt does not count.
  let idleSince = now();
  while (true) {
    const result = await wait();
    if (isUnreachableWait(result)) {
      unreachableStreak += 1;
      if (unreachableStreak >= maxUnreachable) {
        log(`stopped waiting after ${unreachableStreak} consecutive unreachable SuperPlane contacts\n`);
        return 0;
      }
    } else {
      unreachableStreak = 0;
    }
    const action = nextAction(result);
    if (action.type === "exit") {
      return action.code;
    }
    if (action.type === "wait") {
      if (idleTimeoutReached(idleSince, now, idleTimeoutMs)) {
        log(`no user message for ${Math.round(idleTimeoutMs / 1000)} seconds; ending this turn\n`);
        return 0;
      }
      await sleep(WAIT_RETRY_SECONDS * 1000);
      continue;
    }
    persistAnalysisContinuation(helpers.taskDir, result);
    const code = await runFollowUpPrompt(action, helpers, followUpIndex);
    followUpIndex += 1;
    idleSince = now();
    if (code !== 0) {
      if (helpers.stopOnPromptFailure) return code;
      await postFollowUpFailureNotice(helpers, log);
      log(`follow-up prompt failed with exit ${code}; waiting for the next message\n`);
    }
  }
}

async function main() {
  const taskDir = readEnv("SUPERPLANE_TASK_DIR");
  const model = String(process.argv[2] || "").trim();
  // Forward extra argv so follow-up prompts match the original prompt step.
  const extraArgs = process.argv.slice(3);
  const stopOnPromptFailure = process.env.SUPERPLANE_STOP_ON_FOLLOW_UP_FAILURE === "yes";
  const code = await runLoop({
    waitOnce,
    taskDir,
    stopOnPromptFailure,
    runPrompt: (text) => runPromptFile(taskDir, writePrompt(taskDir, text), model, extraArgs),
  });
  if (stopOnPromptFailure && code !== 0) {
    // Let the failed command record drain before the runner closes the log.
    process.exitCode = code;
    return;
  }
  process.exit(code);
}

module.exports = {
  FOLLOW_UP_CMD_INDEX_BASE,
  IDLE_TIMEOUT_MS,
  MAX_ATTACHMENT_BYTES,
  MAX_UNREACHABLE_WAITS,
  interpretWaitResponse,
  isAllowedSignedDownloadURL,
  materializeFollowUpAttachments,
  nextAction,
  followUpPromptText,
  prepareIncomingAttachments,
  persistAnalysisContinuation,
  runLoop,
  safeWaitRequest,
  signedFileURLs,
  writeLiveLogRecord,
  writePrompt,
  runPromptFile,
};

if (require.main === module) {
  main().catch((err) => {
    process.stderr.write(`${err && err.message ? err.message : err}\n`);
    process.exit(1);
  });
}
