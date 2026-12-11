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
const { spawn, spawnSync } = require("child_process");

const TOOL_RESULT_MAX_CHARS = 800;
const TOOL_RESULT_MAX_LINES = 24;
const DEFAULT_WAIT_CAP_MS = 3_600_000;
const MODEL_CATALOG_REFRESH_TIMEOUT_MS = 30_000;
const MODEL_CATALOG_REFRESH_MAX_BUFFER = 32 * 1024 * 1024;
const MODEL_ENDPOINT_LOOKUP_TIMEOUT_MS = 5_000;
const DEFAULT_OPENCODE_MODELS_URL = "https://models.opencode.ai";
const OPENCODE_MODELS_CATALOG_PATH = "/experimental/v2.0/api.json?type=chat";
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

function loadAnalysisProtocol(env = process.env) {
  const mod = loadAnalysisProtocolModule();
  return typeof mod.analysisProtocol === "function"
    ? mod.analysisProtocol(env)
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

// OpenCode 2 names MCP tool actions <server>_<tool> and replaces every
// character other than letters, digits, "_", and "-" with "_".
function mcpToolAction(server, tool) {
  const clean = (value) => String(value || "").replace(/[^A-Za-z0-9_-]/g, "_");
  return `${clean(server)}_${clean(tool)}`;
}

function applyWorkspaceMCPDenylist(config, servers) {
  if (Object.keys(servers).length === 0) {
    return config;
  }
  const mcpServers = { ...((config.mcp && config.mcp.servers) || {}) };
  const permissions = [...(config.permissions || [])];
  for (const [name, server] of Object.entries(servers)) {
    const disabledTools = Array.isArray(server.disabledTools) ? server.disabledTools : [];
    mcpServers[name] = {
      type: server.type,
      url: server.url,
      headers: server.headers,
      // Workspace servers authenticate with headers. OAuth would wait for a browser.
      oauth: false,
      ...(server.enabled === false ? { disabled: true } : {}),
    };
    for (const tool of disabledTools) {
      permissions.push({ action: mcpToolAction(name, tool), resource: "*", effect: "deny" });
    }
  }
  config.mcp = { servers: mcpServers };
  config.permissions = permissions;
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
  return planningAnalysisEnabled(env) ? loadAnalysisProtocol(env) : "";
}

function catalogModelId(model) {
  return String(model || "")
    .trim()
    .replace(/^(?:openrouter|custom)\//, "");
}

// Native OpenCode 2 provider packages ship in the binary, so the runner does
// not download an AI SDK package from npm during a task.
const CUSTOM_API_PACKAGES = {
  anthropic: "@opencode/ai/providers/anthropic",
  openai: "@opencode/ai/providers/openai",
  "openai-compatible": "@opencode/ai/providers/openai-compatible",
};

function customLLMFromEnv(env) {
  if (!env) {
    return null;
  }
  const baseURL = String(env.CUSTOM_LLM_BASE_URL || "").trim();
  const apiKey = String(env.CUSTOM_LLM_API_KEY || "").trim();
  const apiType = String(env.CUSTOM_LLM_API_TYPE || "").trim();
  const providerPackage = CUSTOM_API_PACKAGES[apiType];
  if (!baseURL || !apiKey || !providerPackage) {
    return null;
  }
  return { baseURL, apiKey, apiType, package: providerPackage };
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
    /configinvaliderror|configjsonerror|configuration is invalid|config file at .* is not valid json|ignored invalid opencode configuration/.test(
      lower,
    )
  ) {
    return "configuration";
  }
  if (
    /invalid api key|incorrect api key|unauthorized|authentication|provider\.auth|insufficient credit|insufficient credits|unknown model|model not found|model unavailable|provider\.no-route|context (length|window|overflow)|maximum context|prompt is too long/.test(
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

function thinkingVariant(thinking) {
  const level = String(thinking || "")
    .trim()
    .toLowerCase();
  if (level === "low" || level === "medium" || level === "high") {
    return level;
  }
  return "";
}

// OpenCode 2 runs in the spawn cwd and takes the variant as model#variant.
// --standalone keeps each task on a private server, so the task's
// OPENCODE_* and XDG settings apply instead of a shared background service.
function opencodeRunArgs({ model, sessionID, prompt, thinking, env }) {
  const args = [
    "run",
    "--standalone",
    "--format",
    "json",
    "--thinking",
    "--auto",
    "--archived",
  ];
  const prefixed = agentModelId(model, env);
  if (prefixed) {
    const variant = thinkingVariant(thinking);
    args.push("-m", variant ? `${prefixed}#${variant}` : prefixed);
  }
  if (sessionID) {
    args.push("--session", sessionID);
  }
  args.push("--", prompt);
  return args;
}

// Match V1 instruction selection: AGENTS.md wins over CONTEXT.md, and all
// ancestors of that name are included up to the repository boundary. Claude
// compatibility stays disabled. OpenCode still loads nested instructions on read.
function repositoryDirectories(cwd) {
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
  return directories;
}

function repositoryInstructions(cwd) {
  const directories = repositoryDirectories(cwd);
  for (const name of ["AGENTS.md", "CONTEXT.md"]) {
    const matches = directories
      .map((dir) => path.join(dir, name))
      .filter((file) => fs.existsSync(file));
    if (matches.length) return matches;
  }
  return [];
}

// OPENCODE_DISABLE_PROJECT_CONFIG also stops OpenCode 2 from discovering
// repository skills, so the runner lists them, outermost first.
function repositorySkillPaths(cwd) {
  return repositoryDirectories(cwd)
    .reverse()
    .flatMap((dir) => [
      path.join(dir, ".opencode", "skill"),
      path.join(dir, ".opencode", "skills"),
      path.join(dir, ".agents", "skills"),
    ])
    .filter((dir) => {
      try {
        return fs.statSync(dir).isDirectory();
      } catch {
        return false;
      }
    });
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

// OpenCode 2 tools a task runner has no use for: schedules that outlive the
// task, session and worktree management, and image, video, and classifier
// calls billed to models other than the selected one.
const DENIED_OPENCODE_TOOLS = [
  "automation_*",
  "classify",
  "generate_image",
  "generate_video",
  "opencode_session_*",
  "opencode_worktree_*",
];

// The last matching rule wins. Code Mode (`execute`) is denied so every tool
// call reaches the live log as its own tool_use event, as in OpenCode 1.
// OpenCode 2 skips a malformed permissions value and falls back to its
// defaults, so keep each rule a plain { action, resource, effect } object.
function openCodePermissions(planning) {
  const rules = [
    { action: "*", resource: "*", effect: "allow" },
    { action: "execute", resource: "*", effect: "deny" },
    ...DENIED_OPENCODE_TOOLS.map((action) => ({ action, resource: "*", effect: "deny" })),
  ];
  if (planning) {
    rules.push(
      { action: "edit", resource: "*", effect: "deny" },
      { action: "question", resource: "*", effect: "deny" },
    );
  }
  return rules;
}

function buildOpenCodeConfig({
  taskDir,
  cwd,
  env = process.env,
  planning = false,
  models = [],
  providerOrder = [],
} = {}) {
  const config = {
    $schema: "https://opencode.ai/config.json",
    permissions: openCodePermissions(planning),
  };
  const custom = customLLMFromEnv(env);
  const modelIds = uniqueCatalogModels(models);
  if (custom) {
    const modelEntries = {};
    for (const id of modelIds) {
      modelEntries[id] = {
        name: id,
        capabilities: { input: ["text", "image"] },
      };
    }
    config.providers = {
      custom: {
        name: "Custom",
        package: custom.package,
        settings: {
          apiKey: custom.apiKey,
          baseURL: custom.baseURL,
        },
        models: modelEntries,
      },
    };
  } else {
    const settings = {};
    const apiKey = String((env && env.OPENROUTER_API_KEY) || "").trim();
    const baseURL = String((env && env.OPENROUTER_BASE_URL) || "").trim();
    if (apiKey) {
      settings.apiKey = apiKey;
    }
    if (baseURL) {
      settings.baseURL = baseURL;
    }
    const modelEntries = {};
    for (const id of modelIds) {
      modelEntries[id] = {
        capabilities: { input: ["text", "image"] },
        // The OpenRouter package sends settings.provider as the request's
        // provider routing object.
        settings: {
          provider: openRouterProviderRouting(providerOrder),
        },
      };
    }
    if (Object.keys(settings).length > 0 || Object.keys(modelEntries).length > 0) {
      config.providers = { openrouter: {} };
      if (Object.keys(settings).length > 0) {
        config.providers.openrouter.settings = settings;
      }
      if (Object.keys(modelEntries).length > 0) {
        config.providers.openrouter.models = modelEntries;
      }
    }
  }
  if ((envFlag(env, "SUPERPLANE_RUNNER_TOKEN") || envFlag(env, "SUPERPLANE_RUNNER_TOKEN_FILE")) && taskDir) {
    config.mcp = {
      servers: {
        [GLOBAL_MCP_SERVER]: {
          type: "local",
          command: ["node", path.join(taskDir, "superplane_mcp", "server.js")],
        },
      },
    };
  }
  const references = workspaceRepositoryReferences(taskDir, env);
  if (Object.keys(references).length > 0) config.references = references;
  applyWorkspaceMCPDenylist(config, workspaceMCPServers(env));
  const instructions = repositoryInstructions(cwd);
  if (Object.keys(references).length > 0) {
    instructions.push(writeWorkspaceRepositoryInstructions(taskDir, references));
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
  const skills = repositorySkillPaths(cwd);
  if (skills.length) config.skills = skills;
  return config;
}

function writeOpenCodeConfig(taskDir, env, models, cwd, providerOrder) {
  const config = buildOpenCodeConfig({
    taskDir,
    cwd,
    env,
    planning: planningEnabled(env),
    models,
    providerOrder,
  });
  fs.writeFileSync(
    path.join(taskDir, "opencode.json"),
    `${JSON.stringify(config, null, 2)}\n`,
  );
}

// Inherited OPENCODE_* variables can replace the task config, database, or
// permissions, so only the catalog mirror override passes through.
const INHERITED_OPENCODE_ENV = new Set(["OPENCODE_MODELS_URL"]);

function openCodeProcessEnv(taskDir, baseEnv = process.env) {
  const xdg = path.join(taskDir, "xdg");
  const env = {};
  for (const [key, value] of Object.entries(baseEnv || {})) {
    if (key.startsWith("OPENCODE_") && !INHERITED_OPENCODE_ENV.has(key)) {
      continue;
    }
    env[key] = value;
  }
  return Object.assign(env, {
    OPENCODE_CONFIG: path.join(taskDir, "opencode.json"),
    OPENCODE_DISABLE_PROJECT_CONFIG: "1",
    OPENCODE_DISABLE_AUTOUPDATE: "1",
    OPENCODE_DISABLE_MODELS_FETCH: "1",
    OPENCODE_DISABLE_CLAUDE_CODE: "1",
    XDG_DATA_HOME: path.join(xdg, "data"),
    XDG_CONFIG_HOME: path.join(xdg, "config"),
    XDG_CACHE_HOME: path.join(xdg, "cache"),
    XDG_STATE_HOME: path.join(xdg, "state"),
  });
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

function modelCatalogURL(env) {
  const base = String((env && env.OPENCODE_MODELS_URL) || "")
    .trim()
    .replace(/\/+$/, "");
  return `${base || DEFAULT_OPENCODE_MODELS_URL}${OPENCODE_MODELS_CATALOG_PATH}`;
}

// OpenCode 2 has no synchronous catalog refresh: `opencode models` reads its
// cache or bundled snapshot and refreshes in the background. Download the
// catalog here so the prompt process reads it through OPENCODE_MODELS_PATH.
async function downloadModelCatalog(catalogPath, env, fetchImpl) {
  const request = fetchImpl || globalThis.fetch;
  if (typeof request !== "function") {
    return false;
  }
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), MODEL_CATALOG_REFRESH_TIMEOUT_MS);
  try {
    const response = await request(modelCatalogURL(env), {
      headers: { Accept: "application/json" },
      signal: controller.signal,
    });
    if (!response || !response.ok) {
      return false;
    }
    const catalog = await response.json();
    if (!catalog || typeof catalog !== "object" || Array.isArray(catalog)) {
      return false;
    }
    fs.mkdirSync(path.dirname(catalogPath), { recursive: true });
    const partial = `${catalogPath}.partial`;
    fs.writeFileSync(partial, JSON.stringify(catalog));
    fs.renameSync(partial, catalogPath);
    return true;
  } catch (_err) {
    return false;
  } finally {
    clearTimeout(timer);
  }
}

function bundledModelListIncludes(stdout, model) {
  const expected = openRouterModelId(model);
  return String(stdout || "")
    .split(/\r?\n/)
    .some((line) => line.trim() === expected);
}

async function ensureOpenCodeModelCatalog(
  taskDir,
  model,
  childEnv,
  { run = spawnSync, fetch: fetchImpl } = {},
) {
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

  const downloaded = await downloadModelCatalog(catalogPath, childEnv, fetchImpl);
  if (modelCatalogIncludes(catalogPath, model)) {
    return "refreshed";
  }

  // Without OPENCODE_MODELS_PATH and with fetching disabled, OpenCode lists
  // models from its bundled snapshot. The prompt process uses the same
  // snapshot, so a listed model has full metadata. The generated task config
  // is left out so it cannot make an unknown model look bundled.
  const bundledEnv = { ...childEnv, OPENCODE_DISABLE_MODELS_FETCH: "1" };
  delete bundledEnv.OPENCODE_CONFIG;
  delete bundledEnv.OPENCODE_MODELS_PATH;
  const bundledResult = run("opencode", ["models", "--standalone"], {
    cwd: path.parse(path.resolve(taskDir)).root,
    encoding: "utf8",
    timeout: MODEL_CATALOG_REFRESH_TIMEOUT_MS,
    maxBuffer: MODEL_CATALOG_REFRESH_MAX_BUFFER,
    env: bundledEnv,
  });
  if (bundledModelListIncludes(bundledResult && bundledResult.stdout, model)) {
    return "bundled";
  }

  if (!downloaded) {
    return "unavailable";
  }

  throw new Error(
    `OpenCode could not refresh metadata for ${catalogModelId(model)}: the refreshed catalog does not list the model`,
  );
}

// run.js ships with the server and OpenCode ships in the runner image, so a
// fleet can run an image built before the OpenCode 2 upgrade.
function openCodeVersionError({ run = spawnSync, env } = {}) {
  const result = run("opencode", ["--version"], {
    encoding: "utf8",
    timeout: 15000,
    env,
  });
  if (result && result.error) {
    return `OpenCode is not installed on this runner: ${result.error.message}`;
  }
  const output = String((result && result.stdout) || "").trim();
  const match = output.match(/(\d+)\.\d+\.\d+/);
  if (!match || Number(match[1]) < 2) {
    return `Run OpenRouter Agent needs OpenCode 2, but this runner has ${output || "an unknown OpenCode version"}. Use a runner image built with OPENCODE_VERSION=2.5.1 or later.`;
  }
  return "";
}

function catalogSourceUsesDownload(source) {
  return source === "cache" || source === "refreshed";
}

function ensureXdgDirs(taskDir) {
  for (const name of ["data", "config", "cache", "state"]) {
    fs.mkdirSync(path.join(taskDir, "xdg", name), { recursive: true });
  }
}

function main() {
  const args = process.argv.slice(2);
  if (args.length < 1) {
    writeStderr("usage: node run.js <prompt-file> [model] [thinking]\n");
    process.exit(2);
  }
  runPrompt(args[0], args[1] || "", { thinking: args[2] || "" })
    .then((code) => process.exit(code))
    .catch((err) => {
      writeStderr(`${err && err.message ? err.message : err}\n`);
      process.exit(1);
    });
}

async function runPrompt(promptFile, model, helpers = {}) {
  const thinking = helpers.thinking || "";
  const env = helpers.env || process.env;
  const sp = env.SUPERPLANE_TASK_DIR;
  if (!sp) {
    throw new Error("SUPERPLANE_TASK_DIR is required");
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
      require(path.join(sp, "agent_message.js")).recordAgentMessage(
        text,
      ));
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
  if (planning) {
    printLiveLogLine("Planning session tools enabled");
  }

  ensureXdgDirs(sp);

  const currentModel = catalogModelId(model);
  const childEnv = openCodeProcessEnv(sp, env);
  const versionError = (helpers.openCodeVersionError || openCodeVersionError)({
    env: childEnv,
  });
  if (versionError) {
    throw new Error(versionError);
  }
  const ensureModelCatalog =
    helpers.ensureOpenCodeModelCatalog || ensureOpenCodeModelCatalog;
  const catalogSource = await ensureModelCatalog(sp, currentModel, childEnv, {
    fetch: helpers.fetch,
  });
  if (catalogSourceUsesDownload(catalogSource)) {
    childEnv.OPENCODE_MODELS_PATH = openCodeModelCatalogPath(sp);
  }
  if (catalogSource === "bundled") {
    printLiveLogLine(
      `Model catalog refresh unavailable. Using bundled metadata for ${currentModel}.`,
    );
  }
  let providerOrder = [];
  if (!customLLMFromEnv(env) && currentModel) {
    const endpoints = await listModelEndpoints(currentModel, env, helpers.fetch);
    providerOrder = orderProviderTags(endpoints);
    printLiveLogLine(providerOrderLogLine(providerOrder));
  }
  writeOpenCodeConfig(sp, env, currentModel ? [currentModel] : [], cwd, providerOrder);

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
  );
  const loadSessionUsage = helpers.readSessionUsage || readSessionUsage;
  const sessionUsageBefore = loadSessionUsage(sp);
  const sessionStepsBefore = readSessionStepUsages(sp);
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
      thinking,
      env,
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
  activity.end(failed ? "failed" : "passed");
  await activity.flush();
  const sessionSteps = newSessionStepUsages(
    readSessionStepUsages(sp),
    sessionStepsBefore,
  );
  const recorded = preferRecordedUsage(
    usageWithCost(lastUsage, lastCost),
    subtractUsage(loadSessionUsage(sp), sessionUsageBefore),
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
  fs.writeFileSync(resultFile, `${JSON.stringify(safePayload)}\n`);
  accumulateLLMUsage(safePayload);
  fs.writeFileSync(promptCountPath, `${promptCount + 1}\n`);
  if (planning) {
    await recordAgentMessage(safePayload.result);
  }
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
    text = fs.readFileSync(logPath, "utf8");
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
    if (fields.source !== configPath || !["invalid", "removed"].includes(fields.kind)) {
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
    errorText: combineErrorText(invalid.join("\n"), spawnResult.errorText || ""),
  };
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
    let finished = false;
    const flush = () => {
      if (pending) {
        writeStderr(pending);
        pending = "";
      }
    };
    const finish = () => {
      if (finished) return;
      finished = true;
      flush();
      resolve();
    };
    child.stderr.on("data", (chunk) => {
      const text = String(chunk);
      stderrText += text;
      pending += text;
      const lines = pending.split(/\r?\n/);
      pending = lines.pop() || "";
      for (const line of lines) writeStderr(`${line}\n`);
    });
    child.stderr.on("end", finish);
    child.stderr.on("error", finish);
  });

  const stdout = child.stdout;
  const rl = stdout
    ? readline.createInterface({ input: stdout, crlfDelay: Infinity })
    : null;
  if (rl) {
    rl.on("line", (raw) => formatter.handleLine(raw));
  }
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
    await Promise.all([stdoutDone, stderrDone]);
    throw err;
  }
  await Promise.all([stdoutDone, stderrDone]);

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

function parseStoredMessage(raw) {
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
  return value;
}

// Each OpenCode 2 assistant message is one model step and records its own
// tokens and cost, in the same shape as a step_finish event part.
function sessionStepUsage(key, raw) {
  const message = parseStoredMessage(raw);
  if (!message) {
    return null;
  }
  const usage = usageFromStepFinish(message);
  if (tokenTotal(usage) <= 0 && !(Number(usage.total_cost_usd) > 0)) {
    return null;
  }
  return { key, usage };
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

const SESSION_STEP_USAGE_QUERY = `SELECT id, data FROM session_message
  WHERE type = 'assistant'
  ORDER BY time_created, session_id, seq`;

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
      const rows = db.prepare(SESSION_STEP_USAGE_QUERY).all();
      return stepUsagesFromRows(dbPath, rows);
    } finally {
      db.close();
    }
  });
}

function readSessionStepUsagesFromSqliteCli(dbPath) {
  const result = spawnSync(
    "sqlite3",
    ["-readonly", "-json", dbPath, SESSION_STEP_USAGE_QUERY],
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
  let steps = [];
  for (const dbPath of openCodeDatabasePaths(openCodeDataHome(taskDir))) {
    steps = preferSessionSteps(steps, readSessionStepUsagesFromSqlite(dbPath));
  }
  return steps;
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
  if (value.cause && value.cause !== value) {
    collectErrorText(value.cause, parts, depth + 1);
  }
  if (value.response && value.response !== value) {
    collectErrorText(value.response, parts, depth + 1);
  }
}

function errorTextFromEvent(event) {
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
  fs.writeSync(1, safe);
}

function writeStderr(chunk) {
  const activity = loadActivityStreamModule();
  const safe = activity.sanitizeLogText ? activity.sanitizeLogText(chunk) : String(chunk);
  fs.writeSync(2, safe);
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

function createOpenCodeFormatter(telemetry, onSession, activityOverride) {
  const tracker = telemetry || loadTurnTelemetry();
  const activity =
    activityOverride ||
    loadActivityStreamModule().createActivityStream({ provider: "openrouter" });
  const tools = createToolTracker(tracker);
  const contentText = new Map();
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

  return {
    beginSpawn() {
      resultFailed = false;
      errorText = "";
      announcedStart = false;
      lastText = "";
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
      rememberSession(event);
      lastEvent = event;
      const type = String(event.type || "");
      const part =
        event.part && typeof event.part === "object" ? event.part : {};
      switch (type) {
        case "step_start":
          if (!announcedStart) {
            announcedStart = true;
            println("OpenCode started");
          }
          beginRound(undefined, {});
          break;
        case "text": {
          const text = openCodePartText(contentText, part);
          if (text.trim()) {
            lastText = text.replace(/\s+$/, "");
            if (!roundOpen) {
              beginRound(undefined, { message: lastText });
            }
            const contentID = emitOpenCodeContent(
              activity,
              contentText,
              "assistant",
              part,
              lastText,
            );
            activity.endContent(contentID, {
              endedAt: openCodePartTime(part, "end"),
            });
            if (!activity.enabled) {
              println(lastText);
            }
          }
          break;
        }
        case "reasoning": {
          const thinking = openCodePartText(contentText, part);
          if (thinking.trim()) {
            const contentID = emitOpenCodeContent(
              activity,
              contentText,
              "reasoning",
              part,
              thinking,
            );
            activity.endContent(contentID, {
              endedAt: openCodePartTime(part, "end"),
            });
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
            beginRound(stepUsage, { message: lastText });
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
        case "retry": {
          const attempt = Number(event.attempt) || 0;
          const reason = errorTextFromEvent({ error: event.error });
          println(
            truncateText(
              `OpenCode is retrying the model request${attempt ? ` (attempt ${attempt})` : ""}${reason ? `: ${reason}` : ""}`,
            ),
          );
          break;
        }
        case "background_wait": {
          const jobs = Array.isArray(event.jobs) ? event.jobs : [];
          const titles = jobs
            .map((job) => String((job && (job.title || job.kind)) || "").trim())
            .filter(Boolean);
          println(
            `OpenCode is waiting for ${jobs.length} background job${jobs.length === 1 ? "" : "s"}${titles.length ? `: ${titles.join(", ")}` : ""}`,
          );
          break;
        }
        default:
          break;
      }
    },
    flush(failed) {
      tools.flush(Boolean(failed));
      for (const [id] of contentText) {
        activity.endContent(id);
      }
    },
    snapshot() {
      return {
        sessionID,
        resultFailed,
        errorText,
        usage,
        cost,
        lastEvent,
        roundOpen,
        successfulRoundtrips,
        successfulRoundtripTimes,
      };
    },
    lastText() {
      return lastText;
    },
    resultFailed() {
      return resultFailed;
    },
  };
}

// OpenCode 2 prints a text part when it ends. When it prints the same part
// again, the event carries only the text added since the last print.
function openCodePartText(seenText, part) {
  const text = typeof part.text === "string" ? part.text : "";
  const id = String(part.id || part.partID || "");
  const previous = id ? seenText.get(id) : undefined;
  if (previous && !text.startsWith(previous)) {
    return previous + text;
  }
  return text;
}

function emitOpenCodeContent(activity, seenText, kind, part, nextText) {
  const id = String(part.id || part.partID || `${kind}-${seenText.size + 1}`);
  const previous = seenText.get(id) || "";
  if (!activity.enabled) {
    seenText.set(id, nextText);
    return id;
  }
  const delta = nextText.startsWith(previous)
    ? nextText.slice(previous.length)
    : nextText;
  activity.startContent(kind, id, {
    startedAt: openCodePartTime(part, "start"),
  });
  activity.appendContent(kind, id, delta);
  seenText.set(id, nextText);
  return id;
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
  const kind = openCodeToolKind(name);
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

// OpenCode 2 renamed the bash tool to shell. Live logs and the UI still key
// shell commands on the bash kind, as they do for the Claude runner.
function openCodeToolKind(name) {
  const lowered = String(name || "tool").toLowerCase();
  return lowered === "shell" ? "bash" : lowered;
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
  const lowered = openCodeToolKind(name);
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

if (require.main === module) {
  main();
}

module.exports = {
  runPrompt,
  formatOpenCodeJsonLines,
  formatTurnResult,
  opencodeRunArgs,
  thinkingVariant,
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
  openCodeVersionError,
  readSessionUsage,
  readOpenCodeConfigDiagnostics,
  workspaceMCPServers,
};
