#!/usr/bin/env node
"use strict";

/**
 * Run OpenCode against OpenRouter and format JSONL into live logs.
 *
 *   node run.js <prompt-file> [model] [thinking]
 */

const fs = require("fs");
const path = require("path");
const readline = require("readline");
const { execFile, spawn, spawnSync } = require("child_process");
const { isDeepStrictEqual, promisify } = require("node:util");

// Match the runner's default result file limit.
const MAX_REPLY_BYTES = 512 * 1024;
const MAX_RESULT_BYTES = Number(process.env.SUPERPLANE_RESULT_SIZE_LIMIT || MAX_REPLY_BYTES - 1024);
const TOOL_RESULT_MAX_CHARS = 800;
const TOOL_RESULT_MAX_LINES = 24;
const DEFAULT_WAIT_CAP_MS = 3_600_000;
const MODEL_CATALOG_REFRESH_TIMEOUT_MS = 30_000;
const MODEL_CATALOG_REFRESH_MAX_BUFFER = 32 * 1024 * 1024;
const MODEL_ENDPOINT_LOOKUP_TIMEOUT_MS = 5_000;
const DEFAULT_OPENROUTER_API_BASE = "https://openrouter.ai/api/v1";
const AVAILABLE_ENDPOINT_STATUS = 0;
const SESSION_FILE = "opencode_session";

function loadActivityStreamModule() {
  const taskDir = process.env.SUPERPLANE_TASK_DIR || "";
  const candidates = [
    path.join(taskDir, "activity_stream.js"),
    path.join(__dirname, "..", "activity_stream.js"),
  ];
  for (const file of candidates) {
    if (file && fs.existsSync(file)) {
      return require(file);
    }
  }
  return { createActivityStream: () => createDisabledActivityStream() };
}

function createDisabledActivityStream() {
  const noop = () => undefined;
  return {
    enabled: false,
    activityId: "",
    start: noop,
    startContent: noop,
    appendContent: noop,
    endContent: noop,
    startTool: (input) => String((input && input.id) || ""),
    appendToolOutput: noop,
    endTool: noop,
    notice: noop,
    end: noop,
    flush: () => Promise.resolve(),
  };
}
const MAX_ATTEMPTS = 4;
const RETRY_WAIT_MS = [30_000, 45_000, 60_000];
const SUCCESSFUL_ROUNDTRIPS_TO_RESET = 2;

function loadAnalysisProtocolModule() {
  const candidates = [
    path.join(__dirname, "analysis_protocol.js"),
    path.join(__dirname, "..", "analysis_protocol.js"),
  ];
  for (const file of candidates) {
    try {
      return require(file);
    } catch (_err) {
      // try the next path
    }
  }
  return {};
}

function loadAnalysisProtocol() {
  const mod = loadAnalysisProtocolModule();
  return typeof mod.analysisProtocol === "function"
    ? mod.analysisProtocol(`${GLOBAL_MCP_SERVER}_`)
    : "";
}

function withoutEmbeddedAnalysisProtocol(prompt) {
  const mod = loadAnalysisProtocolModule();
  if (typeof mod.withoutEmbeddedAnalysisProtocol === "function") {
    return mod.withoutEmbeddedAnalysisProtocol(prompt);
  }
  return prompt;
}

function applyAnalysisContinuation(
  taskDir,
  promptCount,
  prompt,
  env = process.env,
) {
  if (!planningAnalysisEnabled(env)) {
    return prompt;
  }
  const mod = loadAnalysisProtocolModule();
  if (typeof mod.withAnalysisContinuation !== "function") {
    return prompt;
  }
  return mod.withAnalysisContinuation(taskDir, promptCount, prompt);
}

function envFlag(env, name) {
  return Boolean(String((env && env[name]) || "").trim());
}

function planningEnabled(env = process.env) {
  return (
    planningAnalysisEnabled(env) &&
    envFlag(env, "SUPERPLANE_PLANNING_SESSION_ID")
  );
}

// The global runner MCP server lists only the tools that the run token
// allows, and the backend checks the scope on every call.
const GLOBAL_MCP_SERVER = "superplane_global";

function workspaceMCPConfigPath(env = process.env) {
  const taskDir = String((env && env.SUPERPLANE_TASK_DIR) || "").trim();
  const configured = String((env && env.SUPERPLANE_WORKSPACE_MCP_CONFIG) || "").trim();
  const expanded = taskDir
    ? configured
        .replace(/\$\{SUPERPLANE_TASK_DIR\}/g, taskDir)
        .replace(/\$SUPERPLANE_TASK_DIR/g, taskDir)
    : configured;
  const candidates = [expanded, configured];
  if (taskDir) {
    candidates.push(path.join(taskDir, "workspace_mcp.json"));
  }
  for (const candidate of candidates) {
    if (candidate && fs.existsSync(candidate)) {
      return candidate;
    }
  }
  return "";
}

function workspaceMCPServers(env = process.env) {
  const configPath = workspaceMCPConfigPath(env);
  if (!configPath) {
    return {};
  }
  try {
    const parsed = JSON.parse(fs.readFileSync(configPath, "utf8"));
    const servers = Array.isArray(parsed.servers) ? parsed.servers : [];
    const out = {};
    for (const server of servers) {
      const name = String((server && server.name) || "").trim();
      const url = String((server && server.url) || "").trim();
      if (!name || name === "superplane" || name === GLOBAL_MCP_SERVER || !url) {
        continue;
      }
      const headers = server.headers && typeof server.headers === "object" ? server.headers : {};
      const disabledTools = Array.isArray(server.disabledTools)
        ? server.disabledTools.map((tool) => String(tool || "").trim()).filter(Boolean)
        : [];
      out[name] = {
        type: "remote",
        url,
        enabled: true,
        headers,
        disabledTools,
      };
    }
    return out;
  } catch (_err) {
    return {};
  }
}

function applyWorkspaceMCPDenylist(config, servers) {
  const permission = { ...(config.permission || {}) };
  const mcp = { ...(config.mcp || {}) };
  let changed = Object.keys(servers).length > 0;
  for (const [name, server] of Object.entries(servers)) {
    const disabledTools = Array.isArray(server.disabledTools) ? server.disabledTools : [];
    mcp[name] = {
      type: server.type,
      url: server.url,
      enabled: server.enabled,
      headers: server.headers,
    };
    for (const tool of disabledTools) {
      permission[`${name}_${tool}`] = "deny";
      changed = true;
    }
  }
  if (!changed) {
    return config;
  }
  config.mcp = mcp;
  config.permission = permission;
  return config;
}

function planningAnalysisEnabled(env = process.env) {
  return env.SUPERPLANE_PLANNING_SESSION_KIND === "work_order_analysis";
}

function artifactEnabled(env = process.env) {
  return (envFlag(env, "SUPERPLANE_ARTIFACT_TOKEN") || envFlag(env, "SUPERPLANE_VISUAL_EVIDENCE"));
}

function visualEvidenceEnabled(env = process.env) {
  if (envFlag(env, "SUPERPLANE_VISUAL_EVIDENCE")) return true;
  return artifactEnabled(env) && !envFlag(env, "SUPERPLANE_PUBLISH_LINKS");
}

function planningSystemPrompt(env = process.env) {
  return planningAnalysisEnabled(env) ? loadAnalysisProtocol() : "";
}

function catalogModelId(model) {
  return String(model || "")
    .trim()
    .replace(/^(?:openrouter|custom)\//, "");
}

const CUSTOM_API_PACKAGES = {
  anthropic: "@ai-sdk/anthropic",
  openai: "@ai-sdk/openai",
  "openai-compatible": "@ai-sdk/openai-compatible",
};

function customLLMFromEnv(env) {
  if (!env) {
    return null;
  }
  const baseURL = String(env.CUSTOM_LLM_BASE_URL || "").trim();
  const apiKey = String(env.CUSTOM_LLM_API_KEY || "").trim();
  const apiType = String(env.CUSTOM_LLM_API_TYPE || "").trim();
  const npm = CUSTOM_API_PACKAGES[apiType];
  if (!baseURL || !apiKey || !npm) {
    return null;
  }
  return { baseURL, apiKey, apiType, npm };
}

function openRouterModelId(model) {
  const trimmed = String(model || "").trim();
  if (!trimmed) {
    return "";
  }
  if (trimmed.startsWith("openrouter/") || trimmed.startsWith("custom/")) {
    return trimmed;
  }
  return `openrouter/${trimmed}`;
}

function agentModelId(model, env) {
  const custom = customLLMFromEnv(env);
  if (!custom) {
    return openRouterModelId(model);
  }
  const id = catalogModelId(model);
  return id ? `custom/${id}` : "";
}

function classifyOpenRouterError(text) {
  const raw = String(text || "");
  const lower = raw.toLowerCase();
  if (
    /ignored invalid opencode configuration|configinvaliderror|configjsonerror|configuration is invalid|config file at .* is not valid json|v2 permissions are not supported/.test(
      lower,
    )
  ) {
    return "configuration";
  }
  if (
    /invalid api key|incorrect api key|unauthorized|authentication|insufficient credit|insufficient credits|unknown model|model not found|context (length|window|overflow)|maximum context|prompt is too long/.test(
      lower,
    )
  ) {
    return "hard";
  }
  if (
    /new-account-rpm|rate limit exceeded|rate limit reached|please retry shortly|\b429\b/.test(
      lower,
    ) ||
    /too many requests/.test(lower)
  ) {
    return "rate_limit";
  }
  if (
    /\b(502|503|504|529)\b/.test(lower) ||
    /overloaded|unavailable|no endpoints|no available provider|temporarily|capacity|timeout|econnreset|fetch failed|provider returned error|server error|bad gateway|service unavailable/.test(
      lower,
    )
  ) {
    return "retryable";
  }
  return "other";
}

function parseRetryAfterMs(text) {
  const match = String(text || "").match(/retry-after:\s*(\d+)/i);
  if (!match) {
    return null;
  }
  const seconds = Number(match[1]);
  if (!Number.isFinite(seconds) || seconds < 0) {
    return null;
  }
  return seconds * 1000;
}

function retryWaitMs(errorText, failedAttempt) {
  const fromHeader = parseRetryAfterMs(errorText);
  if (fromHeader != null) {
    return fromHeader;
  }
  const index = Math.max(0, Number(failedAttempt) - 1);
  if (index >= RETRY_WAIT_MS.length) {
    return RETRY_WAIT_MS[RETRY_WAIT_MS.length - 1];
  }
  return RETRY_WAIT_MS[index];
}

function isRetryableKind(kind) {
  return kind === "rate_limit" || kind === "retryable";
}

function attemptOutcome(attempt) {
  const n = Math.min(MAX_ATTEMPTS, Math.max(1, Math.floor(Number(attempt) || 1)));
  return `attempt_${n}`;
}

function occurredAtStamp(value) {
  if (typeof value === "string" && value.trim()) {
    return value.trim();
  }
  const n = Number(value);
  if (Number.isFinite(n) && n > 0) {
    const date = n < 1e12 ? new Date(n * 1000) : new Date(n);
    if (!Number.isNaN(date.getTime())) {
      return date.toISOString();
    }
  }
  return new Date().toISOString();
}

function appendModelCallOutcomes(outcomes, model, outcome, count, occurredAt) {
  const id = catalogModelId(model);
  const n = Math.max(0, Number(count) || 0);
  if (!id || !outcome || n < 1) {
    return;
  }
  const stamp = occurredAtStamp(occurredAt);
  for (let i = 0; i < n; i += 1) {
    outcomes.push({ model: id, outcome, occurredAt: stamp });
  }
}

function appendSpawnRoundtripOutcomes(outcomes, model, attempt, count, times) {
  const id = catalogModelId(model);
  const n = Math.max(0, Number(count) || 0);
  if (!id || n < 1) {
    return;
  }
  const stamps = Array.isArray(times) ? times : [];
  for (let i = 0; i < n; i += 1) {
    const callAttempt = Number(attempt) > 1 && i === 0 ? attempt : 1;
    outcomes.push({
      model: id,
      outcome: attemptOutcome(callAttempt),
      occurredAt: occurredAtStamp(stamps[i]),
    });
  }
}

function uniqueCatalogModels(ids) {
  const seen = new Set();
  const out = [];
  const list = Array.isArray(ids) ? ids : [];
  for (const raw of list) {
    const id = catalogModelId(raw);
    if (!id || seen.has(id)) {
      continue;
    }
    seen.add(id);
    out.push(id);
  }
  return out;
}

function uniqueNonEmptyStrings(values) {
  const seen = new Set();
  const out = [];
  const list = Array.isArray(values) ? values : [];
  for (const raw of list) {
    const value = String(raw || "").trim();
    if (!value || seen.has(value)) {
      continue;
    }
    seen.add(value);
    out.push(value);
  }
  return out;
}

function openRouterAPIBaseURL(env) {
  const configured = String((env && env.OPENROUTER_BASE_URL) || "").trim();
  if (configured) {
    return configured.replace(/\/+$/, "");
  }
  return DEFAULT_OPENROUTER_API_BASE;
}

function modelEndpointsPath(model) {
  const id = catalogModelId(model);
  if (!id) {
    return "";
  }
  return id
    .split("/")
    .map((part) => encodeURIComponent(part))
    .join("/");
}

function numericPrice(value) {
  const amount = Number(value);
  return Number.isFinite(amount) ? amount : null;
}

function recentUptime(endpoint) {
  for (const key of ["uptime_last_5m", "uptime_last_30m", "uptime_last_1d"]) {
    const value = Number(endpoint && endpoint[key]);
    if (Number.isFinite(value)) {
      return value;
    }
  }
  return 0;
}

function recentThroughput(endpoint) {
  const stats = endpoint && endpoint.throughput_last_30m;
  const value = Number(stats && stats.p50);
  return Number.isFinite(value) ? value : 0;
}

function isAvailableEndpoint(endpoint) {
  if (!endpoint || endpoint.status == null || endpoint.status === "") {
    return true;
  }
  return Number(endpoint.status) === AVAILABLE_ENDPOINT_STATUS;
}

function hasServiceTier(endpoint) {
  const tier = endpoint && endpoint.service_tier;
  if (tier == null) {
    return false;
  }
  return String(tier).trim() !== "";
}

function shuffleTagList(tags) {
  const out = [...tags];
  for (let i = out.length - 1; i > 0; i -= 1) {
    const j = Math.floor(Math.random() * (i + 1));
    [out[i], out[j]] = [out[j], out[i]];
  }
  return out;
}

function isSurchargeEndpoint(item, minPrompt, minCompletion) {
  if (item.promptPrice == null) {
    return false;
  }
  if (item.promptPrice > minPrompt) {
    return true;
  }
  if (item.promptPrice < minPrompt) {
    return false;
  }
  if (item.completionPrice == null || minCompletion == null) {
    return false;
  }
  return item.completionPrice > minCompletion;
}

function splitSurchargeEndpoints(members) {
  const priced = members.filter((item) => item.promptPrice != null);
  if (!priced.length) {
    return { surcharge: [], standard: members };
  }
  const minPrompt = Math.min(...priced.map((item) => item.promptPrice));
  const cheapestPrompt = priced.filter((item) => item.promptPrice === minPrompt);
  const completions = cheapestPrompt
    .map((item) => item.completionPrice)
    .filter((price) => price != null);
  const minCompletion = completions.length ? Math.min(...completions) : null;
  const surcharge = [];
  const standard = [];
  for (const item of members) {
    if (isSurchargeEndpoint(item, minPrompt, minCompletion)) {
      surcharge.push(item);
    } else {
      standard.push(item);
    }
  }
  return { surcharge, standard };
}

function orderProviderTags(endpoints, shuffleTags = shuffleTagList) {
  const usable = [];
  const seen = new Set();
  const list = Array.isArray(endpoints) ? endpoints : [];
  for (const endpoint of list) {
    const tag = String((endpoint && endpoint.tag) || "").trim();
    if (!tag || seen.has(tag) || !isAvailableEndpoint(endpoint) || hasServiceTier(endpoint)) {
      continue;
    }
    seen.add(tag);
    usable.push({
      tag,
      provider: tag.split("/")[0],
      promptPrice: numericPrice(endpoint.pricing && endpoint.pricing.prompt),
      completionPrice: numericPrice(endpoint.pricing && endpoint.pricing.completion),
      uptime: recentUptime(endpoint),
      throughput: recentThroughput(endpoint),
    });
  }
  if (!usable.length) {
    return [];
  }

  const groups = new Map();
  for (const endpoint of usable) {
    const members = groups.get(endpoint.provider) || [];
    members.push(endpoint);
    groups.set(endpoint.provider, members);
  }

  const rankedGroups = [...groups.entries()].sort((left, right) => {
    const leftBest = Math.max(...left[1].map((item) => item.uptime));
    const rightBest = Math.max(...right[1].map((item) => item.uptime));
    if (rightBest !== leftBest) {
      return rightBest - leftBest;
    }
    return left[0].localeCompare(right[0]);
  });

  const shuffle = typeof shuffleTags === "function" ? shuffleTags : shuffleTagList;
  const order = [];
  for (const [, members] of rankedGroups) {
    const { surcharge, standard } = splitSurchargeEndpoints(members);
    order.push(...shuffle(surcharge.map((item) => item.tag)));
    const standardTags = [...standard]
      .sort((left, right) => {
        if (right.uptime !== left.uptime) {
          return right.uptime - left.uptime;
        }
        return right.throughput - left.throughput;
      })
      .map((item) => item.tag);
    order.push(...standardTags);
  }
  return order;
}

function openRouterProviderRouting(providerOrder) {
  const routing = { allow_fallbacks: true };
  const order = uniqueNonEmptyStrings(providerOrder);
  if (order.length) {
    routing.order = order;
    return routing;
  }
  routing.sort = "throughput";
  return routing;
}

function providerOrderLogLine(order) {
  const tags = uniqueNonEmptyStrings(order);
  if (!tags.length) {
    return "";
  }
  return `OpenRouter provider order: ${tags.join(", ")}`;
}

async function listModelEndpoints(model, env, fetchImpl) {
  const apiKey = String((env && env.OPENROUTER_API_KEY) || "").trim();
  const encodedModel = modelEndpointsPath(model);
  const request = fetchImpl || globalThis.fetch;
  if (!apiKey || !encodedModel || typeof request !== "function") {
    return [];
  }
  const url = `${openRouterAPIBaseURL(env)}/models/${encodedModel}/endpoints`;
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), MODEL_ENDPOINT_LOOKUP_TIMEOUT_MS);
  try {
    const response = await request(url, {
      headers: { Authorization: `Bearer ${apiKey}` },
      signal: controller.signal,
    });
    if (!response || !response.ok) {
      return [];
    }
    const body = await response.json();
    return body && body.data && Array.isArray(body.data.endpoints)
      ? body.data.endpoints
      : [];
  } catch (_err) {
    return [];
  } finally {
    clearTimeout(timer);
  }
}

function clearSession(taskDir) {
  const file = path.join(taskDir, SESSION_FILE);
  if (fs.existsSync(file)) {
    fs.unlinkSync(file);
  }
}

function restoreSession(taskDir, sessionID) {
  if (sessionID) {
    writeSessionID(taskDir, sessionID);
    return;
  }
  clearSession(taskDir);
}

function waitSecondsLabel(ms) {
  const seconds = Math.max(1, Math.round(Number(ms) / 1000));
  return `${seconds} seconds`;
}

function errorKindLabel(kind) {
  if (kind === "rate_limit") {
    return "Rate limit";
  }
  if (kind === "retryable") {
    return "Temporary error";
  }
  return "Error";
}

function retryWaitLine(kind, model, waitMs, nextAttempt) {
  return `${errorKindLabel(kind)} on ${catalogModelId(model)}. Waiting ${waitSecondsLabel(waitMs)}, then retrying (attempt ${nextAttempt} of ${MAX_ATTEMPTS}).`;
}

function callingOpenCodeLine(model, attempt, env) {
  const labeled = agentModelId(model, env) || String(model || "").trim();
  if (labeled) {
    return `Calling OpenCode · ${labeled} (attempt ${attempt} of ${MAX_ATTEMPTS})`;
  }
  return `Calling OpenCode (attempt ${attempt} of ${MAX_ATTEMPTS})`;
}

function stoppedAfterAttemptsLine(kind, model) {
  return `${errorKindLabel(kind)} on ${catalogModelId(model)}. Stopped after ${MAX_ATTEMPTS} attempts.`;
}

function retryResetLine() {
  return "Successful model calls reset the retry count to 1.";
}

function isSuccessfulRoundtrip(part) {
  const reason = String((part && part.reason) || "")
    .trim()
    .toLowerCase();
  return reason !== "error";
}

function waitExceededTimeoutLine(kind) {
  return `${errorKindLabel(kind)} wait exceeded the execution timeout`;
}

function readSessionID(taskDir) {
  const file = path.join(taskDir, SESSION_FILE);
  if (!fs.existsSync(file)) {
    return "";
  }
  return fs.readFileSync(file, "utf8").trim();
}

function writeSessionID(taskDir, sessionID) {
  const id = String(sessionID || "").trim();
  if (!id) {
    return;
  }
  fs.writeFileSync(path.join(taskDir, SESSION_FILE), `${id}\n`);
}

function thinkingArgs(thinking) {
  const level = String(thinking || "")
    .trim()
    .toLowerCase();
  if (level === "low" || level === "medium" || level === "high") {
    return ["--variant", level];
  }
  return [];
}

function opencodeRunArgs({
  model,
  sessionID,
  prompt,
  cwd,
  thinking,
  env,
  version = 1,
}) {
  if (version === 2) {
    const args = [
      "run",
      "--standalone",
      "--format",
      "json",
      "--thinking",
      "--auto",
      "--archived",
      "--title",
      "SuperPlane task",
    ];
    const modelID = agentModelId(model, env);
    const variant = thinkingArgs(thinking)[1];
    if (modelID) args.push("-m", variant ? modelID + "#" + variant : modelID);
    if (sessionID) args.push("--session", sessionID);
    if (prompt !== undefined) args.push("--", prompt);
    return args;
  }
  const args = ["--pure", "run", "--format", "json", "--thinking", "--auto"];
  const prefixed = agentModelId(model, env);
  if (prefixed) {
    args.push("-m", prefixed);
  }
  args.push(...thinkingArgs(thinking));
  if (cwd) {
    args.push("--dir", cwd);
  }
  if (sessionID) {
    args.push("--session", sessionID);
  }
  args.push(prompt);
  return args;
}

// Match V1 instruction selection: AGENTS.md wins over CONTEXT.md, and all
// ancestors of that name are included up to the repository boundary. Claude
// compatibility stays disabled. OpenCode still loads nested instructions on read.
function repositoryInstructions(cwd) {
  if (!cwd) return [];
  const directories = [];
  let current = path.resolve(cwd);
  while (true) {
    directories.push(current);
    if (fs.existsSync(path.join(current, ".git"))) break;
    const parent = path.dirname(current);
    if (parent === current) break;
    current = parent;
  }
  for (const name of ["AGENTS.md", "CONTEXT.md"]) {
    const matches = directories
      .map((dir) => path.join(dir, name))
      .filter((file) => fs.existsSync(file));
    if (matches.length) return matches;
  }
  return [];
}

function repositoryNameFromURL(rawURL) {
  const match = String(rawURL || "")
    .trim()
    .replace(/\.git$/, "")
    .match(/[/:]([^/:]+\/[^/:]+)$/);
  return match ? match[1] : "";
}

function workspaceReferenceAlias(repository, references) {
  const base =
    String(repository || "")
      .trim()
      .toLowerCase()
      .replace(/[^a-z0-9._-]+/g, "-")
      .replace(/^[-.]+|[-.]+$/g, "") || "repository";
  let alias = base;
  for (let suffix = 2; Object.hasOwn(references, alias); suffix += 1) {
    alias = `${base}-${suffix}`;
  }
  return alias;
}

function pathIsInside(parent, child) {
  const relative = path.relative(parent, child);
  return (
    relative !== "" &&
    relative !== ".." &&
    !relative.startsWith(`..${path.sep}`) &&
    !path.isAbsolute(relative)
  );
}

function workspaceRepositoryReferences(taskDir, env) {
  if (!taskDir) return {};
  const contextFile = path.join(taskDir, "workspace_context.json");
  if (!fs.existsSync(contextFile)) return {};

  let manifest;
  try {
    manifest = JSON.parse(fs.readFileSync(contextFile, "utf8"));
  } catch (error) {
    throw new Error(`workspace_context.json is invalid: ${error.message}`);
  }
  if (!manifest || !Array.isArray(manifest.repositories)) {
    throw new Error("workspace_context.json must contain a repositories array");
  }

  const primaryRepository = String(
    (env && env.REPO) || repositoryNameFromURL(env && env.REPO_URL),
  )
    .trim()
    .toLowerCase();
  const repositories = manifest.repositories.filter((entry) => {
    const repository = String((entry && entry.repository) || "")
      .trim()
      .toLowerCase();
    return !primaryRepository || repository !== primaryRepository;
  });
  if (repositories.length === 0) return {};

  const taskCwdFile = path.join(taskDir, "task_cwd");
  let workspaceRoot;
  try {
    workspaceRoot = fs.readFileSync(taskCwdFile, "utf8").trim();
  } catch (error) {
    throw new Error(`workspace_context.json requires task_cwd: ${error.message}`);
  }
  if (!path.isAbsolute(workspaceRoot)) {
    throw new Error("workspace_context.json requires an absolute task_cwd");
  }

  const contextRoot = path.join(workspaceRoot, "context");
  const references = {};
  for (const entry of repositories) {
    const repository = String((entry && entry.repository) || "").trim();
    const directory = String((entry && entry.directory) || "").trim();
    if (!repository || !directory) {
      throw new Error("workspace_context.json contains a repository without a name or directory");
    }

    const checkout = path.resolve(workspaceRoot, directory);
    if (!pathIsInside(contextRoot, checkout)) {
      throw new Error(`workspace_context.json directory escapes context/: ${directory}`);
    }
    if (!fs.existsSync(checkout) || !fs.statSync(checkout).isDirectory()) {
      continue;
    }
    const realContextRoot = fs.realpathSync(contextRoot);
    const realCheckout = fs.realpathSync(checkout);
    if (!pathIsInside(realContextRoot, realCheckout)) {
      throw new Error(`workspace_context.json directory resolves outside context/: ${directory}`);
    }

    const access = entry.readOnly ? "read only" : "read and write";
    references[workspaceReferenceAlias(repository, references)] = {
      path: realCheckout,
      description:
        `Workspace repository ${repository} (${access}). ` +
        "Inspect this checkout when the task involves this repository.",
    };
  }
  return references;
}

function writeWorkspaceRepositoryInstructions(taskDir, references) {
  const instructionFile = path.join(taskDir, "workspace_repositories.md");
  const repositories = Object.entries(references).map(
    ([alias, reference]) =>
      `- @${alias}: ${reference.path}\n  ${reference.description}`,
  );
  const content = [
    "# Workspace repositories",
    "",
    "The primary repository is the current working directory. The repositories below are also part of this task workspace.",
    "Inspect the listed path before you conclude that a workspace repository is unavailable.",
    "",
    ...repositories,
    "",
  ].join("\n");
  fs.writeFileSync(instructionFile, content);
  return instructionFile;
}

function buildOpenCodeConfig({
  taskDir,
  cwd,
  env = process.env,
  planning = false,
  models = [],
  providerOrder = [],
  version = 1,
} = {}) {
  const config = {
    $schema: "https://opencode.ai/config.json",
    permission: planning
      ? { "*": "allow", edit: "deny", question: "deny" }
      : { "*": "allow" },
  };
  const custom = customLLMFromEnv(env);
  const modelIds = uniqueCatalogModels(models);
  if (custom) {
    const modelEntries = {};
    for (const id of modelIds) {
      modelEntries[id] = {
        name: id,
        attachment: true,
        modalities: {
          input: ["text", "image"],
        },
      };
    }
    config.provider = {
      custom: {
        npm: custom.npm,
        name: "Custom",
        options: {
          apiKey: custom.apiKey,
          baseURL: custom.baseURL,
        },
        models: modelEntries,
      },
    };
  } else {
    const options = {};
    const apiKey = String((env && env.OPENROUTER_API_KEY) || "").trim();
    const baseURL = String((env && env.OPENROUTER_BASE_URL) || "").trim();
    if (apiKey) {
      options.apiKey = apiKey;
    }
    if (baseURL) {
      options.baseURL = baseURL;
    }
    const modelEntries = {};
    for (const id of modelIds) {
      modelEntries[id] = {
        attachment: true,
        modalities: {
          input: ["text", "image"],
        },
        options: {
          provider: openRouterProviderRouting(providerOrder),
        },
      };
    }
    if (Object.keys(options).length > 0 || Object.keys(modelEntries).length > 0) {
      config.provider = { openrouter: {} };
      if (Object.keys(options).length > 0) {
        config.provider.openrouter.options = options;
      }
      if (Object.keys(modelEntries).length > 0) {
        config.provider.openrouter.models = modelEntries;
      }
    }
  }
  if ((envFlag(env, "SUPERPLANE_RUNNER_TOKEN") || envFlag(env, "SUPERPLANE_RUNNER_TOKEN_FILE")) && taskDir) {
    config.mcp = {
      [GLOBAL_MCP_SERVER]: {
        type: "local",
        command: ["node", path.join(taskDir, "superplane_mcp", "server.js")],
        enabled: true,
      },
    };
  }
  if (envFlag(env, "SUPERPLANE_REVIEW_PROMPT")) {
    // Only RoboRev reads the checkout. Do not load instructions from the PR.
    config.permission = { "*": "deny", [`${GLOBAL_MCP_SERVER}_*`]: "allow" };
    return version === 2 ? convertOpenCodeConfig(config) : config;
  }
  const references = workspaceRepositoryReferences(taskDir, env);
  if (Object.keys(references).length > 0) config.references = references;
  applyWorkspaceMCPDenylist(config, workspaceMCPServers(env));
  const instructions = repositoryInstructions(cwd);
  if (Object.keys(references).length > 0) {
    instructions.push(
      writeWorkspaceRepositoryInstructions(taskDir, references),
    );
  }
  const protocol = planningSystemPrompt(env);
  if (protocol && taskDir) {
    const protocolPath = path.join(taskDir, "analysis_protocol.md");
    try {
      fs.writeFileSync(protocolPath, `${protocol}\n`);
    } catch (_err) {
      // Tests pass a fake task dir. The runner writes this file when the dir exists.
    }
    instructions.push(protocolPath);
  }
  if (instructions.length) config.instructions = instructions;
  return version === 2 ? convertOpenCodeConfig(config, cwd) : config;
}

function writeOpenCodeConfig(
  taskDir,
  env,
  models,
  cwd,
  providerOrder,
  version,
) {
  const config = buildOpenCodeConfig({
    taskDir,
    cwd,
    env,
    planning: planningEnabled(env),
    models,
    providerOrder,
    version,
  });
  fs.writeFileSync(
    path.join(taskDir, "opencode.json"),
    `${JSON.stringify(config, null, 2)}\n`,
  );
}

function openCodeProcessEnv(taskDir, baseEnv = process.env, version = 1) {
  const xdg = path.join(taskDir, "xdg");
  const env = {
    ...baseEnv,
    OPENCODE_CONFIG: path.join(taskDir, "opencode.json"),
    OPENCODE_DISABLE_PROJECT_CONFIG: "1",
    OPENCODE_DISABLE_AUTOUPDATE: "1",
    OPENCODE_DISABLE_MODELS_FETCH: "1",
    OPENCODE_DISABLE_LSP_DOWNLOAD: "1",
    OPENCODE_DISABLE_CLAUDE_CODE: "1",
    OPENCODE_PURE: "1",
    XDG_DATA_HOME: path.join(xdg, "data"),
    XDG_CONFIG_HOME: path.join(xdg, "config"),
    XDG_CACHE_HOME: path.join(xdg, "cache"),
  };
  for (const key of [
    "OPENCODE_CONFIG_CONTENT",
    "OPENCODE_CONFIG_DIR",
    "OPENCODE_PERMISSION",
  ]) {
    delete env[key];
  }
  env.XDG_STATE_HOME = path.join(xdg, "state");
  if (version === 2) {
    delete env.OPENCODE_PURE;
    delete env.OPENCODE_DISABLE_LSP_DOWNLOAD;
    for (const name of Object.keys(env)) {
      if (
        name.startsWith("OPENCODE_") &&
        ![
          "OPENCODE_CONFIG",
          "OPENCODE_DISABLE_PROJECT_CONFIG",
          "OPENCODE_DISABLE_AUTOUPDATE",
          "OPENCODE_DISABLE_MODELS_FETCH",
          "OPENCODE_DISABLE_CLAUDE_CODE",
          "OPENCODE_MODELS_URL",
        ].includes(name)
      )
        delete env[name];
    }
  }
  return env;
}

function openCodeModelCatalogPath(taskDir) {
  return path.join(taskDir, "xdg", "cache", "opencode", "models.json");
}

function modelCatalogIncludes(catalogPath, model) {
  try {
    const catalog = JSON.parse(fs.readFileSync(catalogPath, "utf8"));
    return Boolean(catalog?.openrouter?.models?.[catalogModelId(model)]);
  } catch (_error) {
    return false;
  }
}

function bundledModelMetadataIncludes(stdout, model) {
  const expected = openRouterModelId(model);
  const lines = String(stdout || "").split(/\r?\n/);
  const modelLine = lines.findIndex((line) => line.trim() === expected);
  if (modelLine < 0) {
    return false;
  }

  for (let end = modelLine + 2; end <= lines.length; end += 1) {
    try {
      const metadata = JSON.parse(lines.slice(modelLine + 1, end).join("\n"));
      return Boolean(
        metadata?.id === catalogModelId(model) &&
          metadata?.capabilities &&
          typeof metadata?.capabilities === "object"
      );
    } catch (_error) {
      // Continue until the complete pretty-printed metadata object is present.
    }
  }
  return false;
}

function ensureOpenCodeModelCatalog(
  taskDir,
  model,
  childEnv,
  run = spawnSync,
  version = 1,
) {
  if (version === 2)
    return ensureOpenCodeV2Catalog(taskDir, model, childEnv, run);
  if (customLLMFromEnv(childEnv)) {
    return "config";
  }
  if (!model) {
    return "skipped";
  }
  const catalogPath = openCodeModelCatalogPath(taskDir);
  if (modelCatalogIncludes(catalogPath, model)) {
    return "cache";
  }

  const refreshEnv = { ...childEnv };
  delete refreshEnv.OPENCODE_DISABLE_MODELS_FETCH;
  delete refreshEnv.OPENCODE_CONFIG;
  // Keep the generated task config from making a custom model look bundled.
  const commandOptions = {
    cwd: path.parse(path.resolve(taskDir)).root,
    encoding: "utf8",
    timeout: MODEL_CATALOG_REFRESH_TIMEOUT_MS,
    maxBuffer: MODEL_CATALOG_REFRESH_MAX_BUFFER,
  };
  const refreshResult = run(
    "opencode",
    ["models", "openrouter", "--refresh", "--pure"],
    {
      ...commandOptions,
      env: refreshEnv,
    },
  );
  if (modelCatalogIncludes(catalogPath, model)) {
    return "refreshed";
  }

  const bundledEnv = { ...childEnv };
  delete bundledEnv.OPENCODE_CONFIG;
  // With fetching disabled and no cache, OpenCode reads its embedded Models.dev
  // snapshot. The prompt process uses the same snapshot, so require the full
  // model metadata instead of accepting a model name alone.
  const bundledResult = run(
    "opencode",
    ["models", "openrouter", "--pure", "--verbose"],
    {
      ...commandOptions,
      env: bundledEnv,
    },
  );
  if (bundledModelMetadataIncludes(bundledResult.stdout, model)) {
    return "bundled";
  }

  if (catalogRefreshFailed(refreshResult)) {
    return "unavailable";
  }

  throw new Error(
    `OpenCode could not refresh metadata for ${catalogModelId(model)}: the refreshed catalog does not list the model`,
  );
}

function catalogRefreshFailed(result) {
  if (!result) {
    return true;
  }
  if (result.error) {
    return true;
  }
  return result.status !== 0;
}

function ensureXdgDirs(taskDir) {
  for (const name of ["data", "config", "cache"]) {
    fs.mkdirSync(path.join(taskDir, "xdg", name), { recursive: true });
  }
}

async function main() {
  const args = process.argv.slice(2);
  let exitCode;
  if (args.length < 1) {
    writeStderr("usage: node run.js <prompt-file> [model] [thinking]\n");
    exitCode = 2;
  } else {
    try {
      exitCode = await runPrompt(args[0], args[1] || "", { thinking: args[2] || "" });
    } catch (err) {
      writeStderr(`${err && err.message ? err.message : err}\n`);
      exitCode = 1;
    }
  }
  // Let both streams finish queued log writes before forcing exit.
  await Promise.all([process.stdout, process.stderr].map((stream) =>
    new Promise((resolve) => stream.write("", resolve)),
  ));
  process.exit(exitCode);
}

async function runPrompt(promptFile, model, helpers = {}) {
  const thinking = helpers.thinking || "";
  const env = helpers.env || process.env;
  const sp = env.SUPERPLANE_TASK_DIR;
  if (!sp) {
    throw new Error("SUPERPLANE_TASK_DIR is required");
  }
  if (fs.existsSync(path.join(sp, "reviewer.json"))) {
    const { serve } = await import("./review/host.mjs");
    await serve(sp, { promptFile });
  }
  const resultFile = env.SUPERPLANE_RESULT_FILE;
  if (!resultFile) {
    throw new Error("SUPERPLANE_RESULT_FILE is required");
  }

  const promptCountPath = path.join(sp, "prompt_count");
  const promptCount =
    Number.parseInt(fs.readFileSync(promptCountPath, "utf8").trim(), 10) || 0;
  const rewindPlanning =
    planningAnalysisEnabled(env) && envFlag(env, "SUPERPLANE_ANALYSIS_REWIND");
  let prompt = applyAnalysisContinuation(
    sp,
    rewindPlanning ? 0 : promptCount,
    fs.readFileSync(promptFile, "utf8"),
    env,
  );
  if (planningAnalysisEnabled(env)) {
    prompt = withoutEmbeddedAnalysisProtocol(prompt);
  }
  const startedAt = Date.now();
  const now = helpers.now || Date.now;
  const sleep = helpers.sleep || defaultSleep;
  const cwd = helpers.cwd || process.cwd();
  const recordAgentMessage =
    helpers.recordAgentMessage ||
    ((text) =>
      require(path.join(sp, "agent_message.js")).recordAgentMessage(text));
  const planning = planningEnabled(env);
  if (visualEvidenceEnabled(env)) {
    const outputDir = path.join(sp, "evidence");
    fs.mkdirSync(outputDir, { recursive: true });
    env.PLAYWRIGHT_MCP_OUTPUT_DIR = outputDir;
    env.PLAYWRIGHT_MCP_BROWSER = env.PLAYWRIGHT_MCP_BROWSER || "chromium";
  }
  const activity = loadActivityStreamModule().createActivityStream({
    provider: "openrouter",
    env,
    turn: promptCount + 1,
  });
  activity.start();
  try {
    if (planning) {
      printLiveLogLine("Planning session tools enabled");
    }

    ensureXdgDirs(sp);

    const currentModel = catalogModelId(model);
    const version = helpers.openCodeVersion
      ? helpers.openCodeVersion()
      : openCodeVersion(env);
    printLiveLogLine("OpenCode runtime major " + version);
    const childEnv = openCodeProcessEnv(sp, env, version);
    const ensureModelCatalog =
      helpers.ensureOpenCodeModelCatalog || ensureOpenCodeModelCatalog;
    const catalogSource = await ensureModelCatalog(
      sp,
      currentModel,
      childEnv,
      spawnSync,
      version,
    );
    if (catalogSource === "bundled") {
      printLiveLogLine(
        `Model catalog refresh unavailable. Using bundled metadata for ${currentModel}.`,
      );
    }
    let providerOrder = [];
    if (!customLLMFromEnv(env) && currentModel) {
      const endpoints = await listModelEndpoints(
        currentModel,
        env,
        helpers.fetch,
      );
      providerOrder = orderProviderTags(endpoints);
      printLiveLogLine(providerOrderLogLine(providerOrder));
    }
    writeOpenCodeConfig(
      sp,
      env,
      currentModel ? [currentModel] : [],
      cwd,
      providerOrder,
      version,
    );
    if (version === 2) validateOpenCodeConfig(sp, childEnv);

    const deadline = waitDeadlineMs(env, now);
    let lastResult = {};
    let lastUsage = emptyUsage();
    let lastCost = 0;
    let sessionID = rewindPlanning ? "" : readSessionID(sp);
    const continuing = promptCount > 0 && Boolean(sessionID);
    if (continuing) {
      printLiveLogLine(
        `Continuing OpenCode session on ${agentModelId(currentModel, env) || currentModel}`,
      );
    } else {
      const startModel = agentModelId(currentModel, env) || model;
      if (startModel) {
        printLiveLogLine(`Starting OpenCode · ${startModel}`);
      } else {
        printLiveLogLine("Starting OpenCode");
      }
    }

    const telemetry = loadTurnTelemetry();
    const formatter = createOpenCodeFormatter(
      telemetry,
      (id) => {
        sessionID = id || sessionID;
        writeSessionID(sp, sessionID);
      },
      activity,
      version,
    );
    const loadSessionUsage = helpers.readSessionUsage || readSessionUsage;
    const sessionStepsBefore = readSessionStepUsages(sp);
    const sessionUsageBefore = helpers.readSessionUsage
      ? loadSessionUsage(sp)
      : sumStepUsages(sessionStepsBefore);
    const firstPromptTurn = telemetry.currentTurn() + 1;

    let failed = false;
    let exitCode = 0;
    let lastErrorText = "";
    let attempt = 1;
    let pendingSuccessfulRoundtrips = 0;
    const modelCallOutcomes = [];
    const reportedConfigDiagnostics = new Set();

    while (true) {
      printLiveLogLine(callingOpenCodeLine(currentModel, attempt, env));
      const sessionBeforeAttempt = sessionID;
      const args = opencodeRunArgs({
        model: currentModel,
        sessionID: sessionID || undefined,
        prompt,
        cwd,
        thinking,
        env,
        version,
      });
      const spawnResult = applyConfigDiagnostics(
        await spawnOpenCodeTurn(args, childEnv, cwd, formatter, helpers),
        sp,
        reportedConfigDiagnostics,
      );
      if (spawnResult.sessionID) {
        sessionID = spawnResult.sessionID;
        writeSessionID(sp, sessionID);
      }
      if (spawnResult.lastEvent) {
        lastResult = spawnResult.lastEvent;
      }
      if (tokenTotal(spawnResult.usage) > 0) {
        lastUsage = mergeUsage(lastUsage, spawnResult.usage);
      }
      const spawnCost = Number(spawnResult.cost);
      if (Number.isFinite(spawnCost) && spawnCost > 0) {
        lastCost += spawnCost;
      }
      lastErrorText = spawnResult.errorText || "";
      const spawnFailed = spawnTurnFailed(spawnResult, formatter, planning);
      const successfulRoundtrips = Number(spawnResult.successfulRoundtrips) || 0;
      appendSpawnRoundtripOutcomes(
        modelCallOutcomes,
        currentModel,
        attempt,
        successfulRoundtrips,
        spawnResult.successfulRoundtripTimes,
      );
      pendingSuccessfulRoundtrips += successfulRoundtrips;
      const resetHappened =
        pendingSuccessfulRoundtrips >= SUCCESSFUL_ROUNDTRIPS_TO_RESET;
      if (resetHappened) {
        attempt = 1;
        pendingSuccessfulRoundtrips %= SUCCESSFUL_ROUNDTRIPS_TO_RESET;
      }
      if (!spawnFailed) {
        failed = false;
        exitCode = 0;
        break;
      }
      const classKind = classifyOpenRouterError(lastErrorText);
      const failedExit = spawnResult.exitCode !== 0 ? spawnResult.exitCode : 1;
      if (!spawnResult.sessionID) {
        sessionID = sessionBeforeAttempt;
        restoreSession(sp, sessionID);
      }
      if (!isRetryableKind(classKind)) {
        failed = true;
        exitCode = failedExit;
        printRetryOutcome(lastErrorText);
        break;
      }
      if (attempt >= MAX_ATTEMPTS) {
        failed = true;
        exitCode = failedExit;
        appendModelCallOutcomes(modelCallOutcomes, currentModel, "error", 1);
        printRetryOutcome(
          lastErrorText,
          stoppedAfterAttemptsLine(classKind, currentModel),
        );
        break;
      }
      const waitMs = retryWaitMs(lastErrorText, attempt);
      const remaining = deadline == null ? waitMs : deadline - now();
      if (remaining < waitMs || remaining <= 0) {
        failed = true;
        exitCode = 1;
        appendModelCallOutcomes(modelCallOutcomes, currentModel, "error", 1);
        printRetryOutcome(lastErrorText, waitExceededTimeoutLine(classKind));
        break;
      }
      const nextAttempt = resetHappened ? attempt : attempt + 1;
      printRetryOutcome(lastErrorText);
      if (resetHappened) {
        printLiveLogLine(retryResetLine());
      }
      printLiveLogLine(
        retryWaitLine(classKind, currentModel, waitMs, nextAttempt),
      );
      activity.notice("retry", `OpenRouter request retry ${nextAttempt}`);
      await sleep(waitMs);
      if (!resetHappened) {
        attempt += 1;
      }
    }

    formatter.flush(failed);
    const sessionStepsAfter = readSessionStepUsages(sp);
    const sessionSteps = newSessionStepUsages(
      sessionStepsAfter,
      sessionStepsBefore,
    );
    const recorded = preferRecordedUsage(
      usageWithCost(lastUsage, lastCost),
      subtractUsage(
        helpers.readSessionUsage ? loadSessionUsage(sp) : sumStepUsages(sessionStepsAfter),
        sessionUsageBefore,
      ),
    );
    const usage = recorded;
    lastCost = Number(recorded.total_cost_usd) || lastCost;
    if (sessionSteps.length > 0) {
      applyRecordedStepsToTelemetry(telemetry, sessionSteps, firstPromptTurn);
    } else {
      applyRecordedUsageToTelemetry(telemetry, usage);
    }
    const payload = {
      type: "result",
      result: resultTextFrom(lastResult, formatter),
      model: catalogModelId(currentModel) || catalogModelId(model),
      usage,
    };
    if (modelCallOutcomes.length > 0) {
      payload.modelCallOutcomes = modelCallOutcomes;
    }
    if (lastCost) {
      payload.total_cost_usd = lastCost;
    }
    telemetry.attachToResult(payload, { name: promptSeriesName(promptFile) });
    const activityModule = loadActivityStreamModule();
    const safePayload = activityModule.sanitizeLogValue ? activityModule.sanitizeLogValue(payload) : payload;
    const planningReply = safePayload.result;
    // Match Go's HTML escaping in the finished event.
    const oversizedResult = () => Buffer.byteLength(
      JSON.stringify(safePayload).replace(/[<>&\u2028\u2029]/g, "\\u0000") + "\n",
    ) > MAX_RESULT_BYTES;
    if (oversizedResult()) {
      // Detailed history is optional. Preserve replies and aggregate usage.
      delete safePayload.telemetry;
    }
    if (oversizedResult()) delete safePayload.modelCallOutcomes;
    if (oversizedResult()) {
      safePayload.result = "";
      if (!planning) {
        failed = true;
        exitCode = 1;
        printLiveLogLine("OpenCode result payload exceeds the runner limit");
      }
    }
    fs.writeFileSync(resultFile, `${JSON.stringify(safePayload)}\n`);
    accumulateLLMUsage({ ...safePayload, modelCallOutcomes: payload.modelCallOutcomes });
    fs.writeFileSync(promptCountPath, `${promptCount + 1}\n`);
    if (planning) {
      await recordAgentMessage(planningReply);
    }
    activity.end(failed ? "failed" : "passed");
    await activity.flush();
    formatTurnResult({
      is_error: failed,
      num_turns:
        safePayload.telemetry && safePayload.telemetry.num_turns
          ? safePayload.telemetry.num_turns
          : 1,
      duration_ms: Date.now() - startedAt,
      total_cost_usd: safePayload.total_cost_usd,
    });
    return failed ? exitCode || 1 : 0;
  } catch (error) {
    activity.end("failed");
    await activity.flush();
    throw error;
  }
}

function waitDeadlineMs(env, now) {
  const seconds = Number(
    (env && env.SUPERPLANE_EXECUTION_TIMEOUT_SECONDS) || 0,
  );
  if (!Number.isFinite(seconds) || seconds <= 0) {
    return now() + DEFAULT_WAIT_CAP_MS;
  }
  return now() + seconds * 1000;
}

function defaultSleep(ms) {
  return new Promise((resolve) => {
    setTimeout(resolve, ms);
  });
}

function commandExists(name) {
  const result = spawnSync("sh", ["-c", `command -v ${name}`], {
    encoding: "utf8",
  });
  return result.status === 0;
}

function defaultSpawnOpenCode(args, options) {
  let command = "opencode";
  let spawnArgs = args;
  if (commandExists("stdbuf")) {
    command = "stdbuf";
    spawnArgs = ["-oL", "-eL", "opencode", ...args];
  }
  return spawn(command, spawnArgs, {
    stdio: ["pipe", "pipe", "pipe"],
    env: options.env,
    cwd: options.cwd,
  });
}

function spawnHasCompleteAssistantTurn(spawnResult, formatter) {
  const text =
    formatter && typeof formatter.lastText === "function"
      ? formatter.lastText()
      : "";
  if (!String(text || "").trim()) {
    return false;
  }
  if (spawnResult && spawnResult.roundOpen) {
    return false;
  }
  return tokenTotal(spawnResult && spawnResult.usage) > 0;
}

function spawnTurnFailed(spawnResult, formatter, allowSoftExitWithReply) {
  if (spawnResult.resultFailed) {
    return true;
  }
  if (spawnResult.exitCode === 0) {
    return false;
  }
  const kind = classifyOpenRouterError(spawnResult.errorText || "");
  if (
    kind === "configuration" ||
    kind === "rate_limit" ||
    kind === "hard" ||
    kind === "retryable"
  ) {
    return true;
  }
  if (!allowSoftExitWithReply) {
    return true;
  }
  return !spawnHasCompleteAssistantTurn(spawnResult, formatter);
}

async function spawnOpenCodeTurn(args, env, cwd, formatter, helpers) {
  if (formatter && typeof formatter.beginSpawn === "function") {
    formatter.beginSpawn();
  }
  const spawnOpenCode = helpers.spawnOpenCode || defaultSpawnOpenCode;
  const child = spawnOpenCode(args, { env, cwd });
  if (child.stdin && typeof child.stdin.end === "function") {
    child.stdin.end();
  }
  let stderrText = "";
  const stderrDone = new Promise((resolve) => {
    if (!child.stderr) {
      resolve();
      return;
    }
    let pending = "";
    let discarding = false;
    let finished = false;
    const flush = () => {
      if (pending && !discarding) {
        const module = loadActivityStreamModule();
        const safe = module.sanitizeLogText ? module.sanitizeLogText(pending) : pending;
        stderrText = (stderrText + safe).slice(-512 * 1024);
        writeStderr(safe);
      }
      pending = "";
    };
    const finish = () => {
      if (finished) return;
      finished = true;
      flush();
      resolve();
    };
    child.stderr.setEncoding("utf8");
    child.stderr.on("data", (chunk) => {
      const lines = String(chunk).split("\n");
      for (let index = 0; index < lines.length; index++) {
        if (!discarding) {
          pending += lines[index];
          if (pending.length > 64 * 1024) {
            pending = "";
            discarding = true;
          }
        }
        if (index < lines.length - 1) {
          if (!discarding) {
            pending += "\n";
            flush();
          }
          discarding = false;
        }
      }
    });
    child.stderr.on("end", finish);
    child.stderr.on("error", finish);
  });

  const stdout = child.stdout;
  const rl = stdout
    ? readline.createInterface({ input: stdout, crlfDelay: Infinity })
    : null;
  let lastEventAt = Date.now();
  if (rl) {
    rl.on("line", (raw) => {
      lastEventAt = Date.now();
      formatter.handleLine(raw);
    });
  }
  const heartbeat = setInterval(() => {
    const event = formatter.snapshot().lastEvent || {};
    printLiveLogLine(
      "OpenCode progress " +
        JSON.stringify({
          last_event: event.type || "waiting",
          idle_ms: Date.now() - lastEventAt,
          tool: event.part?.tool || null,
        }),
    );
  }, 60000);
  heartbeat.unref();
  const stdoutDone = rl
    ? new Promise((resolve) => {
        rl.on("close", resolve);
      })
    : Promise.resolve();

  let exitCode;
  try {
    exitCode = await new Promise((resolve, reject) => {
      child.on("error", (err) => {
        if (stdout && typeof stdout.destroy === "function") {
          stdout.destroy();
        }
        reject(err);
      });
      child.on("close", (code) => resolve(code == null ? 1 : code));
    });
  } catch (err) {
    clearInterval(heartbeat);
    await Promise.all([stdoutDone, stderrDone]);
    throw err;
  }
  clearInterval(heartbeat);
  await Promise.all([stdoutDone, stderrDone]);

  formatter.flushContent();
  const snapshot = formatter.snapshot();
  return {
    exitCode,
    errorText: combineErrorText(snapshot.errorText, stderrText),
    resultFailed: snapshot.resultFailed,
    sessionID: snapshot.sessionID,
    usage: snapshot.usage,
    cost: snapshot.cost,
    lastEvent: snapshot.lastEvent,
    roundOpen: Boolean(snapshot.roundOpen),
    successfulRoundtrips: Number(snapshot.successfulRoundtrips) || 0,
    successfulRoundtripTimes: Array.isArray(snapshot.successfulRoundtripTimes)
      ? snapshot.successfulRoundtripTimes
      : [],
  };
}

function combineErrorText(fromEvent, fromStderr) {
  const eventText = String(fromEvent || "").trim();
  const stderr = String(fromStderr || "").trim();
  if (!eventText) {
    return stderr;
  }
  if (!stderr || eventText.includes(stderr)) {
    return eventText;
  }
  if (stderr.includes(eventText)) {
    return stderr;
  }
  return `${eventText}\n${stderr}`;
}

function emptyUsage() {
  return {
    input_tokens: 0,
    output_tokens: 0,
    cache_read_input_tokens: 0,
    cache_creation_input_tokens: 0,
    reasoning_tokens: 0,
  };
}

function tokenTotal(usage) {
  if (!usage || typeof usage !== "object") {
    return 0;
  }
  return (
    Number(usage.input_tokens || 0) +
    Number(usage.output_tokens || 0) +
    Number(usage.cache_read_input_tokens || 0) +
    Number(usage.cache_creation_input_tokens || 0) +
    Number(usage.reasoning_tokens || 0)
  );
}

function mergeUsage(left, right) {
  const merged = {
    input_tokens:
      Number((left && left.input_tokens) || 0) +
      Number((right && right.input_tokens) || 0),
    output_tokens:
      Number((left && left.output_tokens) || 0) +
      Number((right && right.output_tokens) || 0),
    cache_read_input_tokens:
      Number((left && left.cache_read_input_tokens) || 0) +
      Number((right && right.cache_read_input_tokens) || 0),
    cache_creation_input_tokens:
      Number((left && left.cache_creation_input_tokens) || 0) +
      Number((right && right.cache_creation_input_tokens) || 0),
    reasoning_tokens:
      Number((left && left.reasoning_tokens) || 0) +
      Number((right && right.reasoning_tokens) || 0),
  };
  const cost =
    Number((left && left.total_cost_usd) || 0) +
    Number((right && right.total_cost_usd) || 0);
  if (cost) {
    merged.total_cost_usd = cost;
  }
  return merged;
}

function usageWithCost(usage, cost) {
  const next = mergeUsage(emptyUsage(), usage);
  const usd = Number(cost);
  if (Number.isFinite(usd) && usd > 0) {
    next.total_cost_usd = usd;
  }
  return next;
}

function subtractUsage(after, before) {
  const delta = {
    input_tokens: Math.max(
      0,
      Number((after && after.input_tokens) || 0) -
        Number((before && before.input_tokens) || 0),
    ),
    output_tokens: Math.max(
      0,
      Number((after && after.output_tokens) || 0) -
        Number((before && before.output_tokens) || 0),
    ),
    cache_read_input_tokens: Math.max(
      0,
      Number((after && after.cache_read_input_tokens) || 0) -
        Number((before && before.cache_read_input_tokens) || 0),
    ),
    cache_creation_input_tokens: Math.max(
      0,
      Number((after && after.cache_creation_input_tokens) || 0) -
        Number((before && before.cache_creation_input_tokens) || 0),
    ),
    reasoning_tokens: Math.max(
      0,
      Number((after && after.reasoning_tokens) || 0) -
        Number((before && before.reasoning_tokens) || 0),
    ),
  };
  const cost = Math.max(
    0,
    Number((after && after.total_cost_usd) || 0) -
      Number((before && before.total_cost_usd) || 0),
  );
  if (cost) {
    delta.total_cost_usd = cost;
  }
  return delta;
}

function preferRecordedUsage(left, right) {
  const usage = {
    input_tokens: Math.max(
      Number((left && left.input_tokens) || 0),
      Number((right && right.input_tokens) || 0),
    ),
    output_tokens: Math.max(
      Number((left && left.output_tokens) || 0),
      Number((right && right.output_tokens) || 0),
    ),
    cache_read_input_tokens: Math.max(
      Number((left && left.cache_read_input_tokens) || 0),
      Number((right && right.cache_read_input_tokens) || 0),
    ),
    cache_creation_input_tokens: Math.max(
      Number((left && left.cache_creation_input_tokens) || 0),
      Number((right && right.cache_creation_input_tokens) || 0),
    ),
    reasoning_tokens: Math.max(
      Number((left && left.reasoning_tokens) || 0),
      Number((right && right.reasoning_tokens) || 0),
    ),
  };
  const cost = Math.max(
    Number((left && left.total_cost_usd) || 0),
    Number((right && right.total_cost_usd) || 0),
  );
  if (cost) {
    usage.total_cost_usd = cost;
  }
  return usage;
}

function telemetryUsageTotal(telemetry) {
  const snapshot =
    telemetry && typeof telemetry.snapshot === "function"
      ? telemetry.snapshot()
      : null;
  const turns = snapshot && Array.isArray(snapshot.turns) ? snapshot.turns : [];
  let total = emptyUsage();
  for (const turn of turns) {
    total = mergeUsage(total, turn && turn.usage);
  }
  return total;
}

function applyRecordedUsageToTelemetry(telemetry, recorded) {
  if (!telemetry || tokenTotal(recorded) <= 0) {
    return;
  }
  const live = telemetryUsageTotal(telemetry);
  const gap = subtractUsage(recorded, live);
  if (tokenTotal(gap) <= 0 && !(Number(gap.total_cost_usd) > 0)) {
    return;
  }
  const snapshot =
    typeof telemetry.snapshot === "function" ? telemetry.snapshot() : null;
  const turns = snapshot && Array.isArray(snapshot.turns) ? snapshot.turns : [];
  const current = turns.length ? turns[turns.length - 1].usage : emptyUsage();
  telemetry.mergeCurrentUsage(turns.length ? mergeUsage(current, gap) : gap);
}

function newSessionStepUsages(after, before) {
  const priorKeys = new Set((before || []).map((step) => step.key));
  return (after || []).filter((step) => !priorKeys.has(step.key));
}

function promptTurnNumbers(telemetry, firstTurn) {
  const snapshot =
    typeof telemetry.snapshot === "function" ? telemetry.snapshot() : null;
  const turns = snapshot && Array.isArray(snapshot.turns) ? snapshot.turns : [];
  return turns
    .map((item) => Number(item && item.turn))
    .filter((turn) => Number.isFinite(turn) && turn >= firstTurn);
}

function applyRecordedStepsToTelemetry(telemetry, steps, firstTurn) {
  if (!telemetry || !Array.isArray(steps)) {
    return;
  }
  const billed = steps.filter((step) => step && tokenTotal(step.usage) > 0);
  if (!billed.length) {
    return;
  }
  const liveTurns = promptTurnNumbers(telemetry, firstTurn);
  const offset = Math.max(0, liveTurns.length - billed.length);
  for (const [index, step] of billed.entries()) {
    const turn = liveTurns[offset + index];
    if (turn && telemetry.replaceTurnUsage(turn, step.usage)) {
      continue;
    }
    telemetry.beginTurn(step.usage, { forceNew: true });
  }
}

function openCodeDataHome(taskDir) {
  return path.join(taskDir, "xdg", "data", "opencode");
}

function parseStoredPart(raw) {
  let value = raw;
  if (typeof raw === "string") {
    try {
      value = JSON.parse(raw);
    } catch {
      return null;
    }
  }
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    return null;
  }
  if (value.part && typeof value.part === "object") {
    return value.part;
  }
  return value;
}

function usageFromStoredPart(part) {
  if (!part || typeof part !== "object") {
    return emptyUsage();
  }
  const type = String(part.type || "");
  if (type !== "step-finish" && type !== "step_finish") {
    return emptyUsage();
  }
  return usageFromStepFinish(part);
}

function collectJsonFiles(dir, files = []) {
  if (!dir || !fs.existsSync(dir)) {
    return files;
  }
  let entries;
  try {
    entries = fs.readdirSync(dir, { withFileTypes: true });
  } catch {
    return files;
  }
  for (const entry of entries) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      collectJsonFiles(full, files);
      continue;
    }
    if (entry.isFile() && entry.name.endsWith(".json")) {
      files.push(full);
    }
  }
  return files;
}

function sessionStepUsage(key, raw) {
  const part = parseStoredPart(raw);
  const usage =
    part && !part.type && part.tokens
      ? usageFromStepFinish(part)
      : part && (part.role === "assistant" || part.type === "assistant")
        ? usageFromStepFinish(part)
        : usageFromStoredPart(part);
  if (tokenTotal(usage) <= 0 && !(Number(usage.total_cost_usd) > 0)) {
    return null;
  }
  return { key, usage };
}

function readSessionStepUsagesFromJsonParts(openCodeHome) {
  const roots = [
    path.join(openCodeHome, "storage", "part"),
    path.join(openCodeHome, "storage", "session", "part"),
  ];
  const steps = [];
  for (const root of roots) {
    for (const file of collectJsonFiles(root).sort()) {
      let parsed;
      try {
        parsed = JSON.parse(fs.readFileSync(file, "utf8"));
      } catch {
        continue;
      }
      const step = sessionStepUsage(file, parsed);
      if (step) {
        steps.push(step);
      }
    }
  }
  return steps;
}

function openCodeDatabasePaths(openCodeHome) {
  if (!openCodeHome || !fs.existsSync(openCodeHome)) {
    return [];
  }
  let entries;
  try {
    entries = fs.readdirSync(openCodeHome);
  } catch {
    return [];
  }
  return entries
    .filter((name) => /^opencode.*\.db$/.test(name))
    .map((name) => path.join(openCodeHome, name));
}

function stepUsagesFromRows(dbPath, rows) {
  const steps = [];
  for (const row of rows || []) {
    const data =
      row && Object.prototype.hasOwnProperty.call(row, "data") ? row.data : row;
    const id = row && row.id != null ? String(row.id) : String(steps.length);
    const step = sessionStepUsage(`${dbPath}:${id}`, data);
    if (step) {
      steps.push(step);
    }
  }
  return steps;
}

function sumStepUsages(steps) {
  let usage = emptyUsage();
  for (const step of steps || []) {
    usage = mergeUsage(usage, step && step.usage);
  }
  return usage;
}

function withSilencedExperimentalWarnings(fn) {
  const original = process.emitWarning;
  process.emitWarning = function (warning, type, ...rest) {
    const kind = typeof type === "string" ? type : warning && warning.name;
    if (kind === "ExperimentalWarning") {
      return;
    }
    return original.call(process, warning, type, ...rest);
  };
  try {
    return fn();
  } finally {
    process.emitWarning = original;
  }
}

function readSessionStepUsagesFromSqliteNative(dbPath) {
  return withSilencedExperimentalWarnings(() => {
    let DatabaseSync;
    try {
      ({ DatabaseSync } = require("node:sqlite"));
    } catch {
      return null;
    }
    const db = new DatabaseSync(dbPath, { readOnly: true });
    try {
      const hasV2 = db
        .prepare(
          "SELECT name FROM sqlite_master WHERE type='table' AND name='session_message'",
        )
        .get();
      const query = hasV2
        ? "SELECT id, json_object('type', 'assistant', 'tokens', json_extract(data, '$.tokens'), 'cost', json_extract(data, '$.cost')) AS data FROM session_message WHERE type='assistant' ORDER BY time_created, session_id, seq"
        : "SELECT id, data FROM part WHERE json_extract(data, '$.type') IN ('step-finish', 'step_finish') ORDER BY time_created, id";
      const rows = db.prepare(query).iterate();
      return stepUsagesFromRows(dbPath, rows);
    } finally {
      db.close();
    }
  });
}

function readSessionStepUsagesFromSqliteCli(dbPath) {
  const schema = spawnSync(
    "sqlite3",
    [
      "-readonly",
      dbPath,
      "SELECT name FROM sqlite_master WHERE name='session_message'",
    ],
    { encoding: "utf8" },
  );
  const hasV2 =
    schema.status === 0 && String(schema.stdout).trim() === "session_message";
  const result = spawnSync(
    "sqlite3",
    [
      "-readonly",
      "-json",
      dbPath,
      hasV2
        ? "SELECT id, json_object('type', 'assistant', 'tokens', json_extract(data, '$.tokens'), 'cost', json_extract(data, '$.cost')) AS data FROM session_message WHERE type='assistant' ORDER BY time_created, session_id, seq"
        : `SELECT id, data FROM part
       WHERE json_extract(data, '$.type') IN ('step-finish', 'step_finish')
       ORDER BY time_created, id`,
    ],
    { encoding: "utf8" },
  );
  if (result.status !== 0 || !String(result.stdout || "").trim()) {
    return [];
  }
  let rows;
  try {
    rows = JSON.parse(result.stdout);
  } catch {
    return [];
  }
  return stepUsagesFromRows(dbPath, rows);
}

function readSessionStepUsagesFromSqlite(dbPath) {
  if (!dbPath || !fs.existsSync(dbPath)) {
    return [];
  }
  try {
    const native = readSessionStepUsagesFromSqliteNative(dbPath);
    if (native) {
      return native;
    }
  } catch {
    // Missing tables or a locked WAL file are expected. Try the sqlite3 CLI.
  }
  try {
    return readSessionStepUsagesFromSqliteCli(dbPath);
  } catch {
    return [];
  }
}

function preferSessionSteps(left, right) {
  return tokenTotal(sumStepUsages(right)) > tokenTotal(sumStepUsages(left))
    ? right
    : left;
}

function readSessionStepUsages(taskDir) {
  if (!taskDir) {
    return [];
  }
  const openCodeHome = openCodeDataHome(taskDir);
  let steps = [];
  for (const dbPath of openCodeDatabasePaths(openCodeHome)) {
    steps = preferSessionSteps(steps, readSessionStepUsagesFromSqlite(dbPath));
  }
  return preferSessionSteps(
    steps,
    readSessionStepUsagesFromJsonParts(openCodeHome),
  );
}

function readSessionUsage(taskDir) {
  return sumStepUsages(readSessionStepUsages(taskDir));
}

function usageFromStepFinish(part) {
  const tokens = (part && part.tokens) || {};
  const cache = tokens.cache || {};
  const usage = {
    input_tokens: Number(tokens.input || 0),
    output_tokens: Number(tokens.output || 0),
    cache_read_input_tokens: Number(cache.read || 0),
    cache_creation_input_tokens: Number(cache.write || 0),
    reasoning_tokens: Number(tokens.reasoning || 0),
  };
  if (part && part.cost != null && Number.isFinite(Number(part.cost))) {
    usage.total_cost_usd = Number(part.cost);
  }
  return usage;
}

function collectErrorText(value, parts, depth) {
  if (value == null || depth > 5) {
    return;
  }
  if (
    typeof value === "string" ||
    typeof value === "number" ||
    typeof value === "boolean"
  ) {
    const text = String(value).trim();
    if (text) {
      parts.push(text);
    }
    return;
  }
  if (typeof value !== "object") {
    return;
  }
  for (const key of [
    "message",
    "name",
    "code",
    "status",
    "statusCode",
    "type",
    "responseBody",
    "body",
  ]) {
    if (value[key] != null && value[key] !== value) {
      collectErrorText(value[key], parts, depth + 1);
    }
  }
  if (value.data && value.data !== value) {
    collectErrorText(value.data, parts, depth + 1);
  }
  if (value.error && value.error !== value) {
    collectErrorText(value.error, parts, depth + 1);
  }
  if (value.response && value.response !== value)
    collectErrorText(value.response, parts, depth + 1);
  if (value.cause && value.cause !== value) {
    collectErrorText(value.cause, parts, depth + 1);
  }
}

function errorTextFromEvent(event) {
  const error = event && event.error;
  if (error && ["ConfigInvalidError", "ConfigJsonError"].includes(error.name)) {
    const details = error.data || {};
    const source = details.path ? ` at ${details.path}` : "";
    const issues = Array.isArray(details.issues) ? details.issues : [];
    const reasons = issues.map((issue) => {
      const field = Array.isArray(issue.path) ? issue.path.join(".") : "";
      return `${issue.message || "Invalid setting"}${field ? ` (${field})` : ""}`;
    });
    return [`Configuration is invalid${source}`, details.message, ...reasons]
      .filter(Boolean)
      .join("\n");
  }
  const parts = [];
  collectErrorText(event, parts, 0);
  return [...new Set(parts)].join(" ");
}

function resultTextFrom(lastEvent, formatter) {
  if (formatter && typeof formatter.lastText === "function") {
    const text = formatter.lastText();
    if (text) {
      return text;
    }
  }
  const part = lastEvent && lastEvent.part;
  if (part && typeof part.text === "string") {
    return part.text;
  }
  return "";
}

function accumulateLLMUsage(payload) {
  const taskDir = process.env.SUPERPLANE_TASK_DIR;
  if (!taskDir) {
    return;
  }
  const script = path.join(taskDir, "llm_usage.js");
  if (!fs.existsSync(script)) {
    return;
  }
  require(script).accumulate(taskDir, payload);
}

function loadTurnTelemetry() {
  const taskDir = process.env.SUPERPLANE_TASK_DIR;
  const candidates = [];
  if (taskDir) {
    candidates.push(path.join(taskDir, "turn_telemetry.js"));
  }
  candidates.push(path.join(__dirname, "..", "turn_telemetry.js"));
  for (const file of candidates) {
    if (fs.existsSync(file)) {
      return require(file).createTurnTelemetry({
        write: writeLiveLogRecord,
        sanitize: loadActivityStreamModule().sanitizeLogValue,
      });
    }
  }
  return require("../turn_telemetry").createTurnTelemetry({
    write: writeLiveLogRecord,
    sanitize: loadActivityStreamModule().sanitizeLogValue,
  });
}

function promptSeriesName(promptFile) {
  const base = path.basename(promptFile || "", path.extname(promptFile || ""));
  const words = base.replace(/^\d+-/, "").split("-").filter(Boolean);
  if (words.length === 0) {
    return "";
  }
  return words
    .map((word) => word.charAt(0).toUpperCase() + word.slice(1))
    .join(" ");
}

function writeStdout(chunk) {
  const activity = loadActivityStreamModule();
  const safe = activity.sanitizeLogText ? activity.sanitizeLogText(chunk) : String(chunk);
  process.stdout.write(safe);
}

function writeStderr(chunk) {
  const activity = loadActivityStreamModule();
  const safe = activity.sanitizeLogText ? activity.sanitizeLogText(chunk) : String(chunk);
  process.stderr.write(safe);
}

function writeLiveLogRecord(rec) {
  writeStdout(`${JSON.stringify(rec)}\n`);
}

function printLiveLogLine(text) {
  const line = String(text || "");
  if (!line) {
    return;
  }
  println(line);
}

function printRetryOutcome(errorText, extraLine) {
  if (errorText) {
    printLiveLogLine(truncateText(errorText));
  }
  if (extraLine) {
    printLiveLogLine(extraLine);
  }
}

function println(text = "") {
  writeStdout(`${text}\n`);
}

function createOpenCodeFormatter(telemetry, onSession, activityOverride, version = 1) {
  const tracker = telemetry || loadTurnTelemetry();
  const activity =
    activityOverride ||
    loadActivityStreamModule().createActivityStream({ provider: "openrouter" });
  const tools = createToolTracker(tracker);
  const snapshots = version === 1 && activity.enabled ? new Map() : null;
  let contentSequence = 0;
  let lastTextID = "";
  let replyBytes = 0;
  let pendingContent = null;

  function flushContent() {
    if (!pendingContent) return;
    const { kind, part, text, oversized } = pendingContent;
    pendingContent = null;
    const module = loadActivityStreamModule();
    const safeText = oversized
      ? "[OpenCode content exceeds the log limit]"
      : module.sanitizeLogText ? module.sanitizeLogText(text, process.env, { incomplete: true }) : text;
    emitContent(kind, part, safeText);
    if (!activity.enabled) {
      for (const chunk of safeText.trimEnd().match(/[\s\S]{1,8192}/gu) || []) println(chunk);
    }
  }

  function queueContent(kind, part, text) {
    const id = part.id || part.partID;
    if (pendingContent && (pendingContent.kind !== kind)) flushContent();
    if (!pendingContent) pendingContent = { kind, id, part, text: "", bytes: 0, oversized: false };
    pendingContent.bytes += Buffer.byteLength(text);
    if (pendingContent.bytes > MAX_REPLY_BYTES) {
      pendingContent.text = "";
      pendingContent.oversized = true;
      return;
    }
    pendingContent.text += text;
  }
  const toolOutputText = new Map();
  let sessionID = "";
  let resultFailed = false;
  let errorText = "";
  let lastText = "";
  let lastEvent = {};
  let usage = emptyUsage();
  let cost = 0;
  let roundOpen = false;
  let announcedStart = false;
  let successfulRoundtrips = 0;
  let successfulRoundtripTimes = [];

  function rememberSession(event) {
    const id = String(
      (event && event.sessionID) ||
        (event && event.part && event.part.sessionID) ||
        "",
    ).trim();
    if (!id) {
      return;
    }
    sessionID = id;
    if (onSession) {
      onSession(id);
    }
  }

  function beginRound(eventUsage, extra) {
    tracker.beginTurn(eventUsage, extra);
    roundOpen = true;
  }

  function emitContent(kind, part, text) {
    if (!activity.enabled) return;
    const id = String(part.id || part.partID || kind + "-" + ++contentSequence);
    const previous = snapshots?.get(id);
    const delta = previous && text.startsWith(previous)
      ? text.slice(previous.length)
      : text;
    snapshots?.set(id, text);
    activity.startContent(kind, id, {
      startedAt: openCodePartTime(part, "start"),
    });
    activity.appendContent(kind, id, delta);
    activity.endContent(id, { endedAt: openCodePartTime(part, "end") });
  }

  return {
    flushContent,
    beginSpawn() {
      flushContent();
      resultFailed = false;
      errorText = "";
      announcedStart = false;
      lastText = "";
      lastTextID = "";
      replyBytes = 0;
      snapshots?.clear();
      usage = emptyUsage();
      cost = 0;
      roundOpen = false;
      sessionID = "";
      successfulRoundtrips = 0;
      successfulRoundtripTimes = [];
    },
    handleLine(raw) {
      const line = String(raw || "").trim();
      if (!line) {
        return;
      }
      let event;
      try {
        event = JSON.parse(line);
      } catch {
        println(line);
        return;
      }
      if (!event || typeof event !== "object" || Array.isArray(event)) {
        return;
      }
      this.handleEvent(event);
    },
    handleEvent(event) {
      if (version === 2 && !["text", "reasoning"].includes(event.type)) flushContent();
      rememberSession(event);
      lastEvent = event;
      const type = String(event.type || "");
      const part =
        event.part && typeof event.part === "object" ? event.part : {};
      switch (type) {
        case "step_start":
          lastTextID = "";
          if (!announcedStart) {
            announcedStart = true;
            println("OpenCode started");
          }
          beginRound(undefined, {});
          break;
        case "text": {
          const text = typeof part.text === "string" ? part.text : "";
          const id = part.id || part.partID;
          const continuation = version === 2 && Boolean(lastTextID);
          if (!text || (!continuation && !text.trim())) break;

          // V1 sends snapshots. V2 sends deltas, including whitespace.
          if (!continuation) {
            lastText = "";
            replyBytes = 0;
          }
          lastTextID = id;
          if (version === 2) replyBytes += Buffer.byteLength(text);
          lastText = replyBytes > MAX_REPLY_BYTES ? "" : lastText + text;
          if (!roundOpen && !continuation) beginRound(undefined, version === 2 ? {} : { message: lastText });
          if (version === 2) {
            queueContent("assistant", part, text);
          } else {
            emitContent("assistant", part, text);
            if (!activity.enabled) println(text.trimEnd());
          }
          break;
        }
        case "reasoning": {
          const thinking = typeof part.text === "string" ? part.text : "";
          if (thinking && (version === 2 || thinking.trim())) {
            if (version === 2) {
              queueContent("reasoning", part, thinking);
              break;
            }
            emitContent("reasoning", part, thinking);
            if (!activity.enabled) {
              println("Thinking");
              println(truncateText(thinking.trim()));
              println();
            }
          }
          break;
        }
        case "tool_use":
          if (!roundOpen) {
            beginRound(undefined, { hasTools: true });
          }
          formatToolUse(part, tools, activity, toolOutputText);
          break;
        case "step_finish":
        case "step-finish": {
          const stepUsage = usageFromStepFinish(part);
          usage = mergeUsage(usage, stepUsage);
          if (part.cost != null && Number.isFinite(Number(part.cost))) {
            cost = Number(cost || 0) + Number(part.cost);
          }
          if (!roundOpen) {
            beginRound(stepUsage, version === 2 ? {} : { message: lastText });
          } else {
            tracker.mergeCurrentUsage(stepUsage);
          }
          if (isSuccessfulRoundtrip(part)) {
            successfulRoundtrips += 1;
            successfulRoundtripTimes.push(new Date().toISOString());
          }
          roundOpen = false;
          break;
        }
        case "error": {
          const text = errorTextFromEvent(event);
          errorText = text;
          if (
            ["hard", "configuration"].includes(classifyOpenRouterError(text))
          ) {
            resultFailed = true;
          }
          break;
        }
        default:
          break;
      }
    },
    flush(failed) {
      flushContent();
      tools.flush(Boolean(failed));
    },
    snapshot() {
      const oversized = replyBytes > MAX_REPLY_BYTES;
      return {
        sessionID,
        resultFailed: resultFailed || oversized,
        errorText: oversized ? "OpenCode reply exceeds 512 KiB" : errorText,
        usage,
        cost,
        lastEvent: oversized ? {} : lastEvent,
        roundOpen,
        successfulRoundtrips,
        successfulRoundtripTimes,
      };
    },
    lastText() {
      return lastText.trimEnd();
    },
    resultFailed() {
      return resultFailed;
    },
  };
}

function openCodePartTime(part, key) {
  const value = Number(part && part.time && part.time[key]);
  return Number.isFinite(value) ? value : undefined;
}

function createToolTracker(telemetry) {
  const openTools = new Map();
  const fifo = [];
  let anonSeq = 0;

  function resolveKey(id, creating) {
    const key = id != null && String(id).trim() ? String(id).trim() : "";
    if (key) {
      return key;
    }
    if (creating) {
      const generated = `anon-${anonSeq}`;
      anonSeq += 1;
      fifo.push(generated);
      return generated;
    }
    return fifo.shift() || "";
  }

  return {
    start(kind, text, id) {
      const key = resolveKey(id, true);
      if (openTools.has(key)) {
        return key;
      }
      const startedAt = Date.now();
      openTools.set(key, {
        kind,
        text: text || kind,
        startedAt,
        emitted: false,
      });
      return key;
    },
    emitStart(id) {
      let key = id != null && String(id).trim() ? String(id).trim() : "";
      if (!key || !openTools.has(key)) {
        key = fifo[0] || key;
      }
      const tool = openTools.get(key);
      if (!tool || tool.emitted) {
        return key;
      }
      tool.emitted = true;
      writeLiveLogRecord(
        telemetry.stampToolStart({
          type: "tool_start",
          id: key,
          kind: tool.kind,
          text: tool.text,
          started_at: tool.startedAt,
        }),
      );
      return key;
    },
    end(failed, id) {
      this.emitStart(id);
      let key = resolveKey(id, false);
      if (!openTools.has(key)) {
        key = fifo.shift() || key;
      }
      const tool = openTools.get(key);
      if (!tool) {
        return;
      }
      openTools.delete(key);
      const fifoIndex = fifo.indexOf(key);
      if (fifoIndex >= 0) {
        fifo.splice(fifoIndex, 1);
      }
      writeLiveLogRecord(
        telemetry.stampToolEnd({
          type: "tool_end",
          id: key,
          kind: tool.kind,
          status: failed ? "failed" : "passed",
          duration_ms: Math.max(0, Date.now() - tool.startedAt),
        }),
      );
    },
    flush(failed) {
      for (const key of [...openTools.keys()]) {
        this.end(failed, key);
      }
    },
  };
}

function formatToolUse(
  part,
  tools,
  activity = createDisabledActivityStream(),
  seenOutput = new Map(),
) {
  const name = String(part.tool || part.name || "tool");
  const kind = name.toLowerCase();
  const state = part.state && typeof part.state === "object" ? part.state : {};
  const id = part.callID || part.id || "";
  const started = tools.start(
    kind,
    toolInputDetail(name, state.input) || kind,
    id,
  );
  tools.emitStart(started);
  activity.startTool({
    id: started,
    kind: normalizeOpenCodeToolKind(kind),
    name,
    input: toolInputDetail(name, state.input),
  });
  const output = typeof state.output === "string" ? state.output : "";
  if (output.trim()) {
    const previous = seenOutput.get(started) || "";
    const outputDelta = output.startsWith(previous)
      ? output.slice(previous.length)
      : output;
    seenOutput.set(started, output);
    if (activity.enabled) {
      activity.appendToolOutput(started, outputDelta, "stdout");
    } else {
      println(truncateText(output.replace(/\s+$/, "")));
    }
  } else if (state.error) {
    const errText =
      typeof state.error === "string"
        ? state.error
        : JSON.stringify(state.error);
    if (errText.trim()) {
      const previous = seenOutput.get(started) || "";
      const outputDelta = errText.startsWith(previous)
        ? errText.slice(previous.length)
        : errText;
      seenOutput.set(started, errText);
      if (activity.enabled) {
        activity.appendToolOutput(started, outputDelta, "stderr");
      } else {
        println(truncateText(errText));
      }
    }
  }
  const stateStatus = String(state.status || "").toLowerCase();
  if (["pending", "running"].includes(stateStatus)) {
    return;
  }
  const failed = stateStatus === "error" || Boolean(state.error);
  activity.endTool(started, {
    status: openCodeToolStatus(stateStatus, failed),
  });
  tools.end(failed, started);
  seenOutput.delete(started);
}

function normalizeOpenCodeToolKind(kind) {
  const normalized = String(kind || "tool").toLowerCase();
  if (normalized.startsWith("superplane_")) return "mcp";
  if (normalized === "grep" || normalized === "glob") return "search";
  if (normalized === "notebookedit") return "edit";
  if (normalized === "websearch" || normalized === "web_search")
    return "web_search";
  if (normalized === "webfetch" || normalized === "web_fetch")
    return "web_fetch";
  return normalized;
}

function openCodeToolStatus(status, failed) {
  if (status === "cancelled" || status === "canceled") return "cancelled";
  if (status === "timed_out" || status === "timeout") return "timed_out";
  if (status === "interrupted") return "interrupted";
  return failed ? "failed" : "passed";
}

function toolInputDetail(name, rawInput) {
  if (
    rawInput == null ||
    typeof rawInput !== "object" ||
    Array.isArray(rawInput)
  ) {
    if (rawInput == null) {
      return "";
    }
    return truncateText(String(rawInput));
  }
  const lowered = name.toLowerCase();
  if (lowered === "bash") {
    const command = rawInput.command;
    if (typeof command === "string" && command.trim()) {
      return command;
    }
  }
  if (["read", "write", "edit", "notebookedit"].includes(lowered)) {
    for (const key of [
      "filePath",
      "file_path",
      "path",
      "notebookPath",
      "notebook_path",
    ]) {
      const value = rawInput[key];
      if (typeof value === "string" && value.trim()) {
        let detail = value.trim();
        if (
          (lowered === "write" || lowered === "edit") &&
          typeof rawInput.content === "string"
        ) {
          detail += ` (${rawInput.content.length} chars)`;
        }
        return detail;
      }
    }
  }
  if (lowered === "grep") {
    const parts = [];
    if (rawInput.pattern) {
      parts.push(`pattern: ${rawInput.pattern}`);
    }
    if (rawInput.path) {
      parts.push(`path: ${rawInput.path}`);
    }
    if (parts.length) {
      return parts.join(" · ");
    }
  }
  if (lowered === "glob" && rawInput.pattern) {
    return String(rawInput.pattern);
  }
  try {
    return truncateText(JSON.stringify(rawInput));
  } catch {
    return truncateText(String(rawInput));
  }
}

function truncateText(text) {
  const activity = loadActivityStreamModule();
  text = activity.sanitizeLogText ? activity.sanitizeLogText(text) : String(text || "");
  let lines = text.split(/\r?\n/);
  if (lines.length > TOOL_RESULT_MAX_LINES) {
    const kept = lines.slice(0, TOOL_RESULT_MAX_LINES);
    const omitted = lines.length - TOOL_RESULT_MAX_LINES;
    text = `${kept.join("\n")}\n… (${omitted} more lines)`;
    lines = text.split(/\r?\n/);
  }
  if (text.length > TOOL_RESULT_MAX_CHARS) {
    text = `${text.slice(0, TOOL_RESULT_MAX_CHARS - 1).replace(/\s+$/, "")}…`;
  }
  return text;
}

function formatTurnResult(event) {
  const isError = Boolean(event && event.is_error);
  const status = isError ? "failed" : "done";
  const parts = [isError ? `✗ ${status}` : `✓ ${status}`];
  if (event && event.num_turns != null) {
    parts.push(`${event.num_turns} turns`);
  }
  if (event && event.total_cost_usd != null) {
    const cost = Number(event.total_cost_usd);
    parts.push(
      Number.isFinite(cost)
        ? `$${cost.toFixed(4)}`
        : `$${event.total_cost_usd}`,
    );
  }
  if (event && event.duration_ms != null) {
    const ms = Number(event.duration_ms);
    if (Number.isFinite(ms)) {
      parts.push(`${(ms / 1000).toFixed(1)}s`);
    }
  }
  writeStdout(`${parts.join(" · ")}\n`);
}

function formatOpenCodeJsonLines(rawLines) {
  const formatter = createOpenCodeFormatter(loadTurnTelemetry());
  for (const line of rawLines) {
    formatter.handleLine(line);
  }
  const failed = formatter.resultFailed();
  formatter.flush(failed);
  return { failed };
}

function parseLogfmtLine(line) {
  const fields = {};
  const pattern = /([A-Za-z0-9_.]+)=("(?:[^"\\]|\\.)*"|\S*)/g;
  let match;
  while ((match = pattern.exec(line))) {
    let value = match[2];
    if (value.startsWith('"')) {
      try {
        value = JSON.parse(value);
      } catch {
        value = value.slice(1, -1);
      }
    }
    fields[match[1]] = value;
  }
  return fields;
}

// OpenCode 2 drops an invalid setting with only a log warning, then runs
// with its default for that setting. A dropped permissions list falls back
// to allowing every tool, so the runner reports these instead of trusting
// the config it wrote.
function readOpenCodeConfigDiagnostics(taskDir) {
  const logPath = path.join(openCodeDataHome(taskDir), "log", "opencode.log");
  const configPath = path.join(taskDir, "opencode.json");
  let text = "";
  try {
    const file = fs.openSync(logPath, "r");
    try {
      const size = fs.fstatSync(file).size;
      const buffer = Buffer.alloc(Math.min(size, 512 * 1024));
      const length = fs.readSync(
        file,
        buffer,
        0,
        buffer.length,
        size - buffer.length,
      );
      text = buffer.subarray(0, length).toString("utf8");
    } finally {
      fs.closeSync(file);
    }
  } catch {
    return [];
  }
  const seen = new Set();
  const diagnostics = [];
  for (const line of text.split(/\r?\n/)) {
    if (!line.includes("configuration normalization diagnostic")) {
      continue;
    }
    const fields = parseLogfmtLine(line);
    if (
      fields.source !== configPath ||
      !["invalid", "removed"].includes(fields.kind)
    ) {
      continue;
    }
    const diagnostic = {
      path: fields.path || "$",
      kind: fields.kind || "",
      action: fields.action || "",
    };
    const key = `${diagnostic.path}\0${diagnostic.kind}\0${diagnostic.action}`;
    if (seen.has(key)) {
      continue;
    }
    seen.add(key);
    diagnostics.push(diagnostic);
  }
  return diagnostics;
}

function configDiagnosticLine(diagnostic) {
  const label =
    diagnostic.kind === "removed"
      ? "Ignored removed OpenCode setting"
      : "Ignored invalid OpenCode configuration";
  return `${label} at ${diagnostic.path}: ${diagnostic.action || diagnostic.kind}`;
}

function applyConfigDiagnostics(spawnResult, taskDir, reported) {
  const invalid = [];
  for (const diagnostic of readOpenCodeConfigDiagnostics(taskDir)) {
    const line = configDiagnosticLine(diagnostic);
    if (diagnostic.kind === "invalid") {
      // The failed turn prints these as its error.
      invalid.push(line);
    } else if (!reported.has(line)) {
      reported.add(line);
      printLiveLogLine(line);
    }
  }
  if (invalid.length === 0) {
    return spawnResult;
  }
  return {
    ...spawnResult,
    resultFailed: true,
    errorText: combineErrorText(
      invalid.join("\n"),
      spawnResult.errorText || "",
    ),
  };
}

function validateOpenCodeConfig(taskDir, env) {
  const result = spawnSync("opencode", ["debug", "config", "--standalone"], {
    env,
    cwd: taskDir,
    encoding: "utf8",
    timeout: 15000,
    maxBuffer: 1024 * 1024,
  });
  if (result.error || result.status !== 0)
    throw new Error("OpenCode configuration validation failed");
  const invalid = readOpenCodeConfigDiagnostics(taskDir).filter(
    (item) => item.kind === "invalid",
  );
  if (invalid.length)
    throw new Error(invalid.map(configDiagnosticLine).join("\n"));

  // OpenCode can exit successfully after dropping rules. Its diagnostics
  // log may be absent, so check the parsed document before running tools.
  let expected, loaded;
  try {
    expected = JSON.parse(fs.readFileSync(env.OPENCODE_CONFIG, "utf8")).permissions;
    loaded = JSON.parse(result.stdout).find(
      (item) => item.type === "document" && item.path === env.OPENCODE_CONFIG,
    )?.info?.permissions;
  } catch {
    // Parse errors can include credentials from the configuration.
    throw new Error("OpenCode configuration could not be verified");
  }
  if (!Array.isArray(expected) || !expected.length || !isDeepStrictEqual(loaded, expected)) {
    throw new Error("OpenCode configuration did not load the required permissions");
  }
}

function openCodeVersion(env = process.env) {
  const result = spawnSync("opencode", ["--version"], {
    env,
    encoding: "utf8",
    timeout: 15000,
    maxBuffer: 65536,
  });
  const text = String(result.stdout || "").trim();
  const match = text.match(/^(?:opencode v?)?(\d+)\.(\d+)\.(\d+)(?:[-+].*)?$/);
  if (
    result.error ||
    result.status !== 0 ||
    !match ||
    ![1, 2].includes(Number(match[1])) ||
    (Number(match[1]) === 2 && Number(match[2]) < 7)
  ) {
    throw new Error(
      "Unsupported OpenCode runtime. Install OpenCode 1.18.31 or @opencode/cli 2.7.0 on the runner.",
    );
  }
  writeStderr("OpenCode version " + text + "\n");
  return Number(match[1]);
}

function reviewOpenCodeArgs(args, version) {
  if (args[0] !== "run") return args;
  const result = [...args];
  if (version === 1)
    return [...result, "--variant", "high", "--title", "RoboRev review"];
  const modelIndex = result.findIndex(
    (arg) => arg === "--model" || arg === "-m",
  );
  if (modelIndex >= 0)
    result[modelIndex + 1] =
      result[modelIndex + 1].replace(/#.*$/, "") + "#high";
  return [
    ...result,
    "--standalone",
    "--auto",
    "--archived",
    "--title",
    "RoboRev review",
  ];
}

function convertOpenCodeConfig(config, cwd) {
  const permissions = [];
  for (const [name, effect] of Object.entries(config.permission || {})) {
    const action =
      { bash: "shell", task: "subagent", write: "edit", patch: "edit" }[name] ||
      name;
    permissions.push({ action, resource: "*", effect });
  }
  config.permissions = permissions;
  delete config.permission;
  config.providers = {};
  for (const [name, provider] of Object.entries(config.provider || {})) {
    const converted = { settings: { ...provider.options }, models: {} };
    if (provider.npm) converted.package = "aisdk:" + provider.npm;
    if (provider.name) converted.name = provider.name;
    for (const [id, model] of Object.entries(provider.models || {})) {
      const { attachment, modalities, options, ...rest } = model;
      converted.models[id] = {
        ...rest,
        capabilities: { ...modalities },
        settings: options || {},
      };
    }
    config.providers[name] = converted;
  }
  delete config.provider;
  const servers = {};
  for (const [name, server] of Object.entries(config.mcp || {})) {
    const { type, enabled, ...rest } = server;
    servers[name] = {
      type,
      ...rest,
      disabled: enabled === false,
      codemode: false,
    };
  }
  if (Object.keys(servers).length) config.mcp = { servers };
  const skills = [];
  for (const directory of repositoryDirectories(cwd)) {
    const skillDir = path.join(directory, ".agents", "skills");
    if (fs.existsSync(skillDir)) skills.push(skillDir);
  }
  if (skills.length) config.skills = skills;
  return config;
}

function repositoryDirectories(cwd) {
  if (!cwd) return [];
  const dirs = [];
  let dir = path.resolve(cwd);
  for (;;) {
    dirs.push(dir);
    if (fs.existsSync(path.join(dir, ".git")) || path.dirname(dir) === dir)
      return dirs;
    dir = path.dirname(dir);
  }
}

async function downloadModelCatalog(url, env) {
  // Node fetch reads proxy settings at process startup. A task can supply
  // its own proxy after that point, including on hosts outside EC2.
  const proxy = env.HTTPS_PROXY || env.https_proxy || env.HTTP_PROXY || env.http_proxy;
  if (proxy) {
    let caDirectory;
    let caBundle;
    if (env.NODE_EXTRA_CA_CERTS && !env.CURL_CA_BUNDLE) {
      caDirectory = fs.mkdtempSync(path.join(require("node:os").tmpdir(), "opencode-ca-"));
      caBundle = path.join(caDirectory, "bundle.pem");
      const roots = env.SSL_CERT_FILE
        ? fs.readFileSync(env.SSL_CERT_FILE, "utf8")
        : require("node:tls").rootCertificates.join("\n");
      fs.writeFileSync(caBundle, roots + "\n" + fs.readFileSync(env.NODE_EXTRA_CA_CERTS, "utf8"), { mode: 0o600 });
    }
    try {
      const { stdout } = await promisify(execFile)(
        "curl",
        [
          "-q", "--fail", "--silent", "--location", "--globoff",
          "--proto", "=http,https", "--proto-redir", "=https", "--url", url,
        ],
        {
          env: {
            ...env,
            ...(caBundle ? { CURL_CA_BUNDLE: caBundle } : {}),
            http_proxy: env.http_proxy || env.HTTP_PROXY,
            https_proxy: env.https_proxy || env.HTTPS_PROXY || env.http_proxy || env.HTTP_PROXY,
          },
          timeout: MODEL_CATALOG_REFRESH_TIMEOUT_MS,
          maxBuffer: MODEL_CATALOG_REFRESH_MAX_BUFFER,
        },
      );
      return stdout;
    } finally {
      if (caDirectory) fs.rmSync(caDirectory, { recursive: true, force: true });
    }
  }
  const response = await fetch(url, { signal: AbortSignal.timeout(MODEL_CATALOG_REFRESH_TIMEOUT_MS) });
  if (!response.ok) {
    await response.body?.cancel();
    throw new Error("Model catalog unavailable");
  }
  const chunks = [];
  let size = 0;
  for await (const chunk of response.body) {
    size += chunk.byteLength;
    if (size > MODEL_CATALOG_REFRESH_MAX_BUFFER)
      throw new Error("Model catalog exceeds its size limit");
    chunks.push(chunk);
  }
  return Buffer.concat(chunks).toString("utf8");
}

async function ensureOpenCodeV2Catalog(taskDir, model, env, run = spawnSync) {
  if (customLLMFromEnv(env) || !model) return "config";
  const catalogPath = openCodeModelCatalogPath(taskDir);
  if (!modelCatalogIncludes(catalogPath, model)) {
    const base = String(
      env.OPENCODE_MODELS_URL || "https://models.opencode.ai",
    ).replace(/\/$/, "");
    try {
      const body = await downloadModelCatalog(base + "/experimental/v2.0/api.json?type=chat", env);
      const parsed = JSON.parse(body);
      if (!parsed?.openrouter?.models) throw new Error("Invalid model catalog");
      fs.mkdirSync(path.dirname(catalogPath), { recursive: true });
      fs.writeFileSync(catalogPath + ".partial", body, { mode: 0o600 });
      fs.renameSync(catalogPath + ".partial", catalogPath);
    } catch {
      // Offline runners can still use the bundled catalog below.
    }
  }
  if (modelCatalogIncludes(catalogPath, model)) {
    env.OPENCODE_MODELS_PATH = catalogPath;
    return "cache";
  }
  const bundledEnv = { ...env };
  delete bundledEnv.OPENCODE_CONFIG;
  delete bundledEnv.OPENCODE_MODELS_PATH;
  const bundled = run("opencode", ["models", "--standalone"], {
    env: bundledEnv,
    encoding: "utf8",
    timeout: MODEL_CATALOG_REFRESH_TIMEOUT_MS,
    maxBuffer: MODEL_CATALOG_REFRESH_MAX_BUFFER,
    cwd: "/",
  });
  if (
    String(bundled.stdout || "")
      .split(/\r?\n/)
      .some((line) => line.trim() === openRouterModelId(model))
  )
    return "bundled";
  throw new Error(
    "OpenCode model metadata is unavailable for " + catalogModelId(model),
  );
}

if (require.main === module) {
  main();
}

module.exports = {
  openCodeVersion,
  validateOpenCodeConfig,
  reviewOpenCodeArgs,
  catalogModelId,
  openRouterAPIBaseURL,
  customLLMFromEnv,
  openRouterProviderRouting,
  runPrompt,
  formatOpenCodeJsonLines,
  formatTurnResult,
  opencodeRunArgs,
  thinkingArgs,
  planningEnabled,
  classifyOpenRouterError,
  attemptOutcome,
  appendModelCallOutcomes,
  appendSpawnRoundtripOutcomes,
  openRouterModelId,
  buildOpenCodeConfig,
  orderProviderTags,
  listModelEndpoints,
  retryWaitMs,
  waitDeadlineMs,
  openCodeProcessEnv,
  openCodeModelCatalogPath,
  ensureOpenCodeModelCatalog,
  readSessionUsage,
  workspaceMCPServers,
};
