#!/usr/bin/env node
"use strict";

/**
 * Run Claude Code and format stream-json into readable live logs.
 *
 *   node run.js <prompt-file> [model] [thinking]
 */

const fs = require("fs");
const path = require("path");
const readline = require("readline");
const { spawn, spawnSync } = require("child_process");

const TOOL_RESULT_MAX_CHARS = 800;
const TOOL_RESULT_MAX_LINES = 24;
const SESSION_FILE = "claude_session";
const MAX_STATUS_ATTEMPTS = 4;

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

function loadTaskChatFinalReply() {
  const taskDir = process.env.SUPERPLANE_TASK_DIR || "";
  const candidates = [];
  if (taskDir) {
    candidates.push(path.join(taskDir, "task_chat_final_reply.js"));
  }
  candidates.push(path.join(__dirname, "task_chat_final_reply.js"));
  candidates.push(path.join(__dirname, "..", "task_chat_final_reply.js"));
  for (const file of candidates) {
    if (fs.existsSync(file)) {
      return require(file);
    }
  }
  throw new Error("task_chat_final_reply.js is missing");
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
    updateToolInput: noop,
    appendToolOutput: noop,
    endTool: noop,
    notice: noop,
    end: noop,
    flush: () => Promise.resolve(),
  };
}

const SYSTEM_PROMPT =
  "Write all assistant messages as plain terminal text. " +
  "Do not use Markdown: no bold/italic markers, headings, links, tables, or fenced code blocks. " +
  "Prefer plain paths, shell commands, and simple indentation.";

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
    ? mod.analysisProtocol(`mcp__${GLOBAL_MCP_SERVER}__`)
    : "";
}

function withoutEmbeddedAnalysisProtocol(prompt) {
  const mod = loadAnalysisProtocolModule();
  if (typeof mod.withoutEmbeddedAnalysisProtocol === "function") {
    return mod.withoutEmbeddedAnalysisProtocol(prompt);
  }
  return prompt;
}

function applyAnalysisContinuation(taskDir, promptCount, prompt) {
  if (!planningAnalysisEnabled()) {
    return prompt;
  }
  const mod = loadAnalysisProtocolModule();
  if (typeof mod.withAnalysisContinuation !== "function") {
    return prompt;
  }
  return mod.withAnalysisContinuation(taskDir, promptCount, prompt);
}

const BASE_ALLOWED_TOOLS = "Bash,Read,Edit,Write";
// Planning sessions may only explore the repo (Read/Bash) and use the planning
// MCP tools. Edit/Write are intentionally excluded so the agent cannot make
// changes while drafting a task.
const PLANNING_READONLY_TOOLS = "Read,Bash";

// The global runner MCP server lists only the tools that the run token
// allows, and the backend checks the scope on every call.
const GLOBAL_MCP_SERVER = "superplane_global";

function globalMCPEnabled(env = process.env) {
  return (envFlag(env, "SUPERPLANE_RUNNER_TOKEN") || envFlag(env, "SUPERPLANE_RUNNER_TOKEN_FILE"));
}

function globalAllowedTools(env = process.env) {
  return globalMCPEnabled(env) ? [`mcp__${GLOBAL_MCP_SERVER}`] : [];
}

function envFlag(env, name) {
  return Boolean(String((env && env[name]) || "").trim());
}

function planningAnalysisEnabled(env = process.env) {
  return env.SUPERPLANE_PLANNING_SESSION_KIND === "work_order_analysis";
}

function planningSystemPrompt(env = process.env) {
  return planningAnalysisEnabled(env) ? ` ${loadAnalysisProtocol()}` : "";
}

function allowedClaudeTools(env = process.env) {
  if (envFlag(env, "SUPERPLANE_REVIEW_PROMPT")) {
    return globalAllowedTools(env).join(",");
  }
  const workspaceAllow = Object.keys(workspaceMCPServers(env)).map(
    (name) => `mcp__${name}`,
  );
  const globalAllow = globalAllowedTools(env);
  const baseTools = planningMCPEnabled(env) ? PLANNING_READONLY_TOOLS : BASE_ALLOWED_TOOLS;
  return [baseTools, ...globalAllow, ...workspaceAllow].join(",");
}

function disallowedClaudeTools(env = process.env) {
  const tools = [];
  for (const [name, server] of Object.entries(workspaceMCPServers(env))) {
    const disabled = Array.isArray(server.disabledTools) ? server.disabledTools : [];
    for (const tool of disabled) {
      const toolName = String(tool || "").trim();
      if (!toolName) {
        continue;
      }
      tools.push(`mcp__${name}__${toolName}`);
    }
  }
  return tools.join(",");
}

function claudePermissionMode(env = process.env) {
  if (envFlag(env, "SUPERPLANE_REVIEW_PROMPT")) return "default";
  if (planningMCPEnabled(env)) {
    // Planning sessions stay read-only by restricting allowedClaudeTools to
    // Read/Bash plus the planning MCP tools. We intentionally do NOT use
    // "plan" mode here: Claude Code blocks every non-read-only tool call in
    // plan mode, including our MCP publishing tools. In headless ("-p") mode,
    // "default" treats allowedTools as the allowlist, so
    // Edit/Write are still denied (there is no interactive prompt to grant
    // them) while the planning MCP tools remain callable.
    return "default";
  }
  return "acceptEdits";
}

function planningMCPEnabled(env = process.env) {
  return (
    planningAnalysisEnabled(env) &&
    envFlag(env, "SUPERPLANE_PLANNING_SESSION_ID")
  );
}

function visualEvidenceEnabled(env = process.env) {
  if (envFlag(env, "SUPERPLANE_VISUAL_EVIDENCE")) return true;
  return (envFlag(env, "SUPERPLANE_ARTIFACT_TOKEN") || envFlag(env, "SUPERPLANE_VISUAL_EVIDENCE")) && !publishLinksEnabled(env);
}

function publishLinksEnabled(env = process.env) {
  return envFlag(env, "SUPERPLANE_PUBLISH_LINKS");
}

function artifactMCPEnabled(env = process.env) {
  return visualEvidenceEnabled(env);
}

function configureArtifactOutput(taskDir, env = process.env) {
  if (!artifactMCPEnabled(env)) return;
  const outputDir = path.join(taskDir, "evidence");
  fs.mkdirSync(outputDir, { recursive: true });
  env.PLAYWRIGHT_MCP_OUTPUT_DIR = outputDir;
  env.PLAYWRIGHT_MCP_BROWSER = env.PLAYWRIGHT_MCP_BROWSER || "chromium";
}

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
  if (envFlag(env, "SUPERPLANE_REVIEW_PROMPT")) return {};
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
      if (!name || name === "superplane" || name === GLOBAL_MCP_SERVER) {
        continue;
      }
      out[name] = {
        type: "http",
        url: String((server && server.url) || "").trim(),
        headers: server && server.headers && typeof server.headers === "object" ? server.headers : {},
        disabledTools: Array.isArray(server.disabledTools) ? server.disabledTools : [],
      };
    }
    return out;
  } catch (_err) {
    return {};
  }
}

function writeClaudeMCPConfig(taskDir, env = process.env) {
  const mcpServers = {};
  for (const [name, server] of Object.entries(workspaceMCPServers(env))) {
    mcpServers[name] = {
      type: server.type,
      url: server.url,
      headers: server.headers,
    };
  }
  if (globalMCPEnabled(env)) {
    mcpServers[GLOBAL_MCP_SERVER] = {
      command: "node",
      args: [path.join(taskDir, "superplane_mcp", "server.js")],
    };
  }
  const names = Object.keys(mcpServers);
  if (names.length === 0) {
    return "";
  }
  const mcpConfigPath = path.join(taskDir, "mcp.runtime.json");
  fs.writeFileSync(mcpConfigPath, `${JSON.stringify({ mcpServers })}\n`);
  return mcpConfigPath;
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
  if (id) {
    fs.writeFileSync(path.join(taskDir, SESSION_FILE), `${id}\n`);
  }
}

// A Claude subscription token (CLAUDE_CODE_OAUTH_TOKEN, from `claude setup-token`)
// only works without --bare, which never reads OAuth. In that mode the task gets
// the isolation --bare would give some other way: a fresh config dir inside the
// task (no user settings, hooks, plugins, memory or credentials from the runner),
// no settings files, and only the MCP servers SuperPlane configures.
const CLAUDE_OAUTH_TOKEN_ENV = "CLAUDE_CODE_OAUTH_TOKEN";
const CLAUDE_SUBSCRIPTION_PROXY_ENV = "SUPERPLANE_CLAUDE_SUBSCRIPTION_PROXY";

function subscriptionAuthEnabled(env = process.env) {
  return (
    Boolean(env[CLAUDE_SUBSCRIPTION_PROXY_ENV]) ||
    (Boolean(String(env[CLAUDE_OAUTH_TOKEN_ENV] || "").trim()) &&
      !String(env.ANTHROPIC_API_KEY || "").trim())
  );
}

function claudeIsolationArgs(env = process.env) {
  if (!subscriptionAuthEnabled(env)) {
    return ["--bare"];
  }
  return ["--setting-sources", "", "--strict-mcp-config"];
}

function claudeChildEnv(taskDir, env = process.env) {
  if (!subscriptionAuthEnabled(env)) {
    return env;
  }
  const configDir = path.join(taskDir, "claude-config");
  fs.mkdirSync(configDir, { recursive: true, mode: 0o700 });
  const childEnv = {
    ...env,
    // Stable across the task's prompt steps, so --resume finds the session.
    CLAUDE_CONFIG_DIR: configDir,
    DISABLE_AUTOUPDATER: "1",
  };
  delete childEnv.ANTHROPIC_API_KEY;
  delete childEnv.ANTHROPIC_AUTH_TOKEN;
  delete childEnv.SUPERPLANE_CLAUDE_SUBSCRIPTION_TOKEN;
  const proxy = env[CLAUDE_SUBSCRIPTION_PROXY_ENV];
  if (proxy) {
    // Keep Claude Code in OAuth mode. The real credential stays upstream.
    childEnv[CLAUDE_OAUTH_TOKEN_ENV] = "superplane-proxy";
    childEnv.ANTHROPIC_BASE_URL = proxy;
    childEnv.CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC = "1";
    childEnv.NO_PROXY = [env.NO_PROXY || env.no_proxy, "127.0.0.1"].filter(Boolean).join(",");
    childEnv.no_proxy = childEnv.NO_PROXY;
    delete childEnv[CLAUDE_SUBSCRIPTION_PROXY_ENV];
  }
  return childEnv;
}

function claudeSubscriptionAuthFailure(text) {
  const lower = String(text || "").toLowerCase();
  return (
    /oauth token (has )?(expired|been revoked|revoked)/.test(lower) ||
    /api error:\s*401\b.*authentication_error/.test(lower) ||
    /invalid (api key|oauth token).*please run \/login/.test(lower)
  );
}

// Save observations from an actual prompt. Reading Settings never spends a member's quota.
async function reportSubscriptionUsage(usage, env = process.env) {
  const proxy = env[CLAUDE_SUBSCRIPTION_PROXY_ENV];
  if (!proxy || (!usage.model && !usage.windows.length)) return;
  try {
    const response = await fetch(`${proxy}/usage`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(usage),
      redirect: "error",
      signal: AbortSignal.timeout(5000),
    });
    if (response.ok) return;
  } catch {
    // Usage reporting is best effort after a completed CLI turn.
  }
  process.stderr.write("Claude subscription usage could not be saved.\n");
}

function claudeContinuationArgs(promptCount, sessionID, env = process.env) {
  if (planningAnalysisEnabled(env) && envFlag(env, "SUPERPLANE_ANALYSIS_REWIND")) {
    return [];
  }
  if (Number(promptCount) < 1) {
    return [];
  }
  const id = String(sessionID || "").trim();
  if (!id) {
    throw new Error("Claude session ID is missing for a follow-up prompt");
  }
  return ["--resume", id];
}

function claudeSessionIDFromEvent(event) {
  return String((event && event.session_id) || "").trim();
}

function thinkingArgs(thinking) {
  const level = String(thinking || "")
    .trim()
    .toLowerCase();
  if (["low", "medium", "high", "xhigh", "max"].includes(level)) {
    return ["--effort", level];
  }
  return [];
}

function main() {
  const args = process.argv.slice(2);
  if (args.length < 1) {
    writeStderr("usage: node run.js <prompt-file> [model] [thinking]\n");
    process.exit(2);
  }
  runPrompt(args[0], args[1] || "", args[2] || "")
    .then((code) => process.exit(code))
    .catch((err) => {
      writeStderr(`${err && err.message ? err.message : err}\n`);
      process.exit(1);
    });
}

async function runPrompt(promptFile, model, thinking) {
  const sp = process.env.SUPERPLANE_TASK_DIR;
  if (!sp) {
    throw new Error("SUPERPLANE_TASK_DIR is required");
  }
  if (fs.existsSync(path.join(sp, "reviewer.json"))) {
    const { serve } = await import("./review/host.mjs");
    await serve(sp, { promptFile });
  }
  const resultFile = process.env.SUPERPLANE_RESULT_FILE;
  if (!resultFile) {
    throw new Error("SUPERPLANE_RESULT_FILE is required");
  }

  const promptCountPath = path.join(sp, "prompt_count");
  const promptCount =
    Number.parseInt(fs.readFileSync(promptCountPath, "utf8").trim(), 10) || 0;
  const sessionID = readSessionID(sp);
  const continuationArgs = claudeContinuationArgs(promptCount, sessionID);
  let prompt = applyAnalysisContinuation(
    sp,
    continuationArgs.length > 0 ? promptCount : 0,
    fs.readFileSync(promptFile, "utf8"),
  );
  if (planningAnalysisEnabled()) {
    prompt = withoutEmbeddedAnalysisProtocol(prompt);
  }
  const planningToolsEnabled = planningMCPEnabled();
  configureArtifactOutput(sp);

  const claudeArgs = [
    ...claudeIsolationArgs(),
    "-p",
    "--output-format",
    "stream-json",
    "--verbose",
    "--include-partial-messages",
    "--permission-mode",
    claudePermissionMode(),
    "--add-dir",
    ".",
    "--append-system-prompt",
    SYSTEM_PROMPT,
  ];
  if (planningToolsEnabled) {
    println("Planning session tools enabled");
    println(`permission mode: ${claudePermissionMode()}`);
    claudeArgs[claudeArgs.length - 1] =
      SYSTEM_PROMPT + planningSystemPrompt();
  }
  if (envFlag(process.env, "SUPERPLANE_REVIEW_PROMPT")) {
    claudeArgs.push("--tools", "");
  }
  const mcpConfigPath = writeClaudeMCPConfig(sp);
  if (mcpConfigPath) {
    claudeArgs.push("--mcp-config", mcpConfigPath);
  }
  if (planningToolsEnabled) {
    claudeArgs.push("--allowedTools", allowedClaudeTools());
    println(`allowed tools: ${allowedClaudeTools()}`);
  } else {
    claudeArgs.push("--allowedTools", allowedClaudeTools());
  }
  const disallowed = disallowedClaudeTools();
  if (disallowed) {
    claudeArgs.push("--disallowedTools", disallowed);
  }
  if (model) {
    claudeArgs.push("--model", model);
  }
  claudeArgs.push(...thinkingArgs(thinking));
  claudeArgs.push(...continuationArgs);
  claudeArgs.push("--", prompt);

  let command = "claude";
  let args = claudeArgs;
  if (commandExists("stdbuf")) {
    command = "stdbuf";
    args = ["-oL", "-eL", "claude", ...claudeArgs];
  }

  const activity = loadActivityStreamModule().createActivityStream({
    provider: "claude",
    turn: promptCount + 1,
  });
  activity.start();
  const formatter = createFormatter(
    promptFile,
    (id) => writeSessionID(sp, id),
    activity,
    model,
  );
  if (subscriptionAuthEnabled()) {
    println("Using Claude subscription credentials");
  }
  const child = spawn(command, args, {
    stdio: ["ignore", "pipe", "pipe"],
    env: claudeChildEnv(sp),
  });
  const stderrDone = pipeRedactedStderr(child.stderr);

  const rl = readline.createInterface({
    input: child.stdout,
    crlfDelay: Infinity,
  });
  rl.on("line", (raw) => formatter.handleLine(raw));

  const exitCode = await Promise.all([
    new Promise((resolve, reject) => {
      child.on("error", reject);
      child.on("close", (code) => resolve(code == null ? 1 : code));
    }),
    new Promise((resolve) => rl.on("close", resolve)),
    stderrDone,
  ]).then(([code]) => code);

  // A nonzero exit code always means failure. But `claude -p` exits 0 even
  // when its own result event reports is_error: it treated a soft failure
  // (an invalid API key, a rate limit it never recovered from, …) as a
  // completed turn. Trust that verdict too, so the node execution — and
  // everything downstream that reads it — actually fails.
  const failed = exitCode !== 0 || formatter.resultFailed();
  formatter.flush(failed);
  const resultJSON = formatter.resultWithTelemetry({ failed, model });
  await reportSubscriptionUsage(formatter.subscriptionUsage());
  if (failed && process.env[CLAUDE_SUBSCRIPTION_PROXY_ENV] &&
      claudeSubscriptionAuthFailure(claudeErrorText(JSON.parse(resultJSON)))) {
    const message = "Claude rejected the subscription token. Reconnect Claude in Settings > Claude Code.";
    activity.notice("claude_reconnect_required", message);
    println(message);
  }
  activity.end(failed ? "failed" : "passed");
  await activity.flush();
  fs.writeFileSync(resultFile, `${resultJSON}\n`);
  accumulateLLMUsage(resultJSON, model);
  fs.writeFileSync(promptCountPath, `${promptCount + 1}\n`);
  if (failed) {
    return exitCode !== 0 ? exitCode : 1;
  }
  await postClaudeFinalReply({
    text: formatter.finalReply(),
    lastPostedText: formatter.lastPostedText(),
    writeError: writeStderr,
  });
  return exitCode;
}

function commandExists(name) {
  const result = spawnSync("sh", ["-c", `command -v ${name}`], {
    encoding: "utf8",
  });
  return result.status === 0;
}

function accumulateLLMUsage(raw, fallbackModel) {
  const taskDir = process.env.SUPERPLANE_TASK_DIR;
  if (!taskDir) {
    return;
  }
  const script = path.join(taskDir, "llm_usage.js");
  if (!fs.existsSync(script)) {
    return;
  }
  let parsed = {};
  try {
    parsed = JSON.parse(raw);
  } catch (_err) {
    return;
  }
  require(script).accumulate(taskDir, {
    model: parsed.model || fallbackModel,
    usage: parsed.usage,
    total_cost_usd: parsed.total_cost_usd,
    modelCallOutcomes: parsed.modelCallOutcomes,
  });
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

function createFormatter(promptFile, onSession, activityOverride, model) {
  let streamedText = false;
  let inText = false;
  let textBuf = "";
  let lastLine = "";
  let resultLine = "";
  let streamMessageId = "";
  let resultFailed = false;
  let lastPostedText = "";
  const pendingPosts = new Map();
  let finalReply = "";
  let apiRetryCount = 0;
  let sawRateLimit = false;
  let errorText = "";
  let lastRecordedMessageId = "";
  const successfulCalls = [];
  const subscriptionWindows = new Map();
  let subscriptionModel = "";
  const telemetry = loadTurnTelemetry();
  const tools = createToolTracker(telemetry);
  const activity =
    activityOverride ||
    loadActivityStreamModule().createActivityStream({ provider: "claude" });
  const activityBlocks = new Map();

  return {
    handleLine(raw) {
      const line = raw.trim();
      if (!line) {
        return;
      }
      lastLine = line;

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
      const sessionID = claudeSessionIDFromEvent(event);
      if (onSession && sessionID) {
        onSession(sessionID);
      }

      switch (event.type) {
        case "system":
          if (event.subtype === "init" && typeof event.model === "string") subscriptionModel = event.model;
          formatSystem(event);
          if (event.subtype === "api_retry") {
            apiRetryCount += 1;
            activity.notice("retry", "Claude API request retry");
          }
          break;
        case "stream_event": {
          streamMessageId = applyStreamTelemetry(
            event,
            telemetry,
            streamMessageId,
          );
          handleClaudeActivityEvent(
            event.event,
            activity,
            activityBlocks,
            streamMessageId,
          );
          const next = formatStreamEvent(
            event,
            streamedText,
            inText,
            textBuf,
            activity.enabled,
          );
          streamedText = next.streamedText;
          inText = next.inText;
          textBuf = next.textBuf;
          break;
        }
        case "assistant": {
          const ended = endTextStream(inText, textBuf);
          inText = ended.inText;
          textBuf = ended.textBuf;
          const message =
            event.message && typeof event.message === "object"
              ? event.message
              : {};
          const reply = loadTaskChatFinalReply();
          for (const block of Array.isArray(message.content) ? message.content : []) {
            if (block?.type === "tool_use" && block.id && reply.isPostMessageTool(block.name)) {
              pendingPosts.set(block.id, reply.postMessageText(block.input));
            }
          }
          const messageId = String(message.id || event.uuid || "");
          telemetry.beginTurn(message.usage || event.usage, {
            messageId,
            message: assistantTextFromMessage(message),
            hasTools:
              Array.isArray(message.content) &&
              message.content.some(
                (block) => block && block.type === "tool_use",
              ),
          });
          if (!messageId || messageId !== lastRecordedMessageId) {
            lastRecordedMessageId = messageId;
            const occurredAt = new Date().toISOString();
            successfulCalls.push({
              apiRetryCount,
              occurredAt,
            });
            apiRetryCount = 0;
          }
          formatAssistant(event, streamedText, tools, activity);
          streamedText = false;
          break;
        }
        case "user": {
          const content = event.message?.content;
          for (const block of Array.isArray(content) ? content : []) {
            if (block?.type !== "tool_result") continue;
            const text = pendingPosts.get(block.tool_use_id);
            pendingPosts.delete(block.tool_use_id);
            if (text && !block.is_error) lastPostedText = text;
          }
          const ended = endTextStream(inText, textBuf);
          inText = ended.inText;
          textBuf = ended.textBuf;
          formatUser(event, tools, activity);
          break;
        }
        case "result": {
          const ended = endTextStream(inText, textBuf);
          inText = ended.inText;
          textBuf = ended.textBuf;
          telemetry.applyBilledUsage(event);
          resultLine = line;
          resultFailed = Boolean(event.is_error);
          if (typeof event.result === "string") {
            finalReply = event.result.trim();
          }
          errorText = claudeErrorText(event);
          formatResult(event);
          break;
        }
        case "rate_limit_event": {
          const info = event.rate_limit_info;
          for (const id of ["five_hour", "seven_day"]) {
            const window = info?.unifiedWindows?.[id] ?? (info?.rateLimitType === id ? info : undefined);
            if (!Number.isFinite(window?.utilization)) continue;
            subscriptionWindows.set(id, {
              id,
              usedPercent: Math.max(0, Math.min(100, window.utilization * 100)),
              resetsAt: Number.isSafeInteger(window.resetsAt) && window.resetsAt > 0 ? window.resetsAt : undefined,
            });
          }
          if (info?.status === "allowed") break;
          if (info?.status === "allowed_warning") {
            activity.notice("rate_limit", "Approaching a Claude usage limit");
            break;
          }
          sawRateLimit = true;
          activity.notice("rate_limit", "Claude rate limit notice");
          println("Rate limit notice — waiting to continue…");
          break;
        }
      }
    },
    flush(failed) {
      const ended = endTextStream(inText, textBuf);
      inText = ended.inText;
      textBuf = ended.textBuf;
      flushClaudeActivityToolInputs(activity, activityBlocks);
      tools.flush(Boolean(failed));
    },
    subscriptionUsage() {
      return { model: subscriptionModel, windows: [...subscriptionWindows.values()] };
    },
    resultJSON() {
      if (resultLine) {
        return resultLine;
      }
      if (lastLine) {
        return lastLine;
      }
      return "{}";
    },
    resultWithTelemetry(options) {
      let parsed;
      try {
        parsed = JSON.parse(this.resultJSON());
      } catch (_err) {
        parsed = {};
      }
      if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
        parsed = {};
      }
      const failed = Boolean(options && options.failed);
      const model = (options && options.model) || parsed.model || "";
      const occurredAt = new Date().toISOString();
      const outcomes = [];
      for (const call of successfulCalls) {
        outcomes.push(
          ...claudeModelCallOutcomes({
            failed: false,
            apiRetryCount: call.apiRetryCount,
            model,
            occurredAt: call.occurredAt,
          }),
        );
      }
      if (failed) {
        const failedOutcomes = claudeModelCallOutcomes({
          failed: true,
          sawRateLimit,
          errorText,
          model,
          occurredAt,
        });
        outcomes.push(...failedOutcomes);
      } else if (outcomes.length === 0) {
        const fallback = claudeModelCallOutcomes({
          failed: false,
          apiRetryCount,
          model,
          occurredAt,
        });
        outcomes.push(...fallback);
      }
      if (outcomes.length > 0) {
        parsed.modelCallOutcomes = outcomes;
      }
      telemetry.attachToResult(parsed, { name: promptSeriesName(promptFile) });
      const activity = loadActivityStreamModule();
      return JSON.stringify(activity.sanitizeLogValue ? activity.sanitizeLogValue(parsed) : parsed);
    },
    // Claude Code's own "result" event is the authoritative verdict: headless
    // (-p) mode exits 0 even when the turn ended in an error (e.g. the API
    // key it was given is invalid), because the CLI still produced a result,
    // just one that says it failed. The process exit code alone would hide
    // that failure from the rest of the pipeline.
    resultFailed() {
      return resultFailed;
    },
    lastPostedText() {
      return lastPostedText;
    },
    finalReply() {
      return finalReply;
    },
  };
}

function writeLiveLogRecord(rec) {
  const activity = loadActivityStreamModule();
  const safe = activity.sanitizeLogValue ? activity.sanitizeLogValue(rec) : rec;
  process.stdout.write(`${JSON.stringify(safe)}\n`);
}

function println(text = "") {
  const activity = loadActivityStreamModule();
  const safe = activity.sanitizeLogText ? activity.sanitizeLogText(text) : String(text);
  process.stdout.write(`${safe}\n`);
}

function writeStderr(value) {
  const activity = loadActivityStreamModule();
  const safe = activity.sanitizeLogText ? activity.sanitizeLogText(value) : String(value);
  process.stderr.write(safe);
}

function pipeRedactedStderr(stream) {
  const lines = readline.createInterface({ input: stream, crlfDelay: Infinity });
  lines.on("line", (line) => {
    writeStderr(`${line}\n`);
  });
  return new Promise((resolve) => lines.on("close", resolve));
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
      const startedAt = Date.now();
      openTools.set(key, {
        kind,
        text: text || kind,
        startedAt,
        emitted: false,
      });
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

function classifyClaudeProviderError(text) {
  const raw = String(text || "");
  const lower = raw.toLowerCase();
  if (
    /invalid api key|incorrect api key|unauthorized|authentication|insufficient credit|insufficient credits|unknown model|model not found|context (length|window|overflow)|maximum context|prompt is too long/.test(
      lower,
    )
  ) {
    return "hard";
  }
  if (
    /rate limit exceeded|rate limit reached|please retry shortly|\b429\b/.test(
      lower,
    ) ||
    /too many requests/.test(lower)
  ) {
    return "rate_limit";
  }
  if (
    /\b(502|503|504|529)\b/.test(lower) ||
    /overloaded|unavailable|temporarily|capacity|timeout|econnreset|fetch failed|server error|bad gateway|service unavailable/.test(
      lower,
    )
  ) {
    return "retryable";
  }
  return "other";
}

function claudeErrorText(event) {
  if (!event || typeof event !== "object") {
    return "";
  }
  if (typeof event.result === "string" && event.result.trim()) {
    return event.result;
  }
  if (typeof event.error === "string" && event.error.trim()) {
    return event.error;
  }
  return "";
}

function claudeModelCallOutcomes({
  failed,
  apiRetryCount,
  sawRateLimit,
  errorText,
  model,
  occurredAt,
}) {
  const id = String(model || "").trim();
  if (!id) {
    return [];
  }
  const stamp = String(occurredAt || "").trim() || new Date().toISOString();
  if (!failed) {
    const attempt = Math.min(
      MAX_STATUS_ATTEMPTS,
      Math.max(1, (Number(apiRetryCount) || 0) + 1),
    );
    return [{ model: id, outcome: `attempt_${attempt}`, occurredAt: stamp }];
  }
  const kind = classifyClaudeProviderError(errorText);
  if (sawRateLimit || kind === "rate_limit" || kind === "retryable") {
    return [{ model: id, outcome: "error", occurredAt: stamp }];
  }
  // Auth and context-length failures are not provider availability.
  return [];
}

function formatSystem(event) {
  if (event.subtype !== "init") {
    if (event.subtype === "api_retry") {
      const attempt = event.attempt ?? "?";
      const maxRetries = event.max_retries ?? "?";
      const delay = event.retry_delay_ms;
      const delayPart = delay != null ? ` in ${delay}ms` : "";
      println(`Retrying API (${attempt}/${maxRetries})${delayPart}…`);
    }
    return;
  }

  const parts = ["Claude Code started"];
  if (event.model) {
    parts.push(`model=${event.model}`);
  }
  if (event.cwd) {
    parts.push(`cwd=${event.cwd}`);
  }
  println(parts.join(" · "));
  if (event.mcp_server_errors) {
    println(`mcp errors: ${JSON.stringify(event.mcp_server_errors)}`);
  }
  println();
}

function applyStreamTelemetry(event, telemetry, streamMessageId) {
  const payload = event && event.event;
  if (!payload || typeof payload !== "object" || Array.isArray(payload)) {
    return streamMessageId;
  }
  if (payload.type === "message_start") {
    const message =
      payload.message && typeof payload.message === "object"
        ? payload.message
        : {};
    const messageId =
      message.id != null && String(message.id).trim()
        ? String(message.id).trim()
        : "";
    telemetry.beginTurn(message.usage || payload.usage, { messageId });
    return messageId;
  }
  if (payload.type === "message_delta" && payload.usage) {
    if (streamMessageId) {
      telemetry.beginTurn(payload.usage, { messageId: streamMessageId });
      return streamMessageId;
    }
    telemetry.mergeCurrentUsage(payload.usage);
  }
  return streamMessageId;
}

function formatStreamEvent(
  event,
  streamedText,
  inText,
  textBuf,
  structuredActivity = false,
) {
  const payload = event.event;
  if (!payload || typeof payload !== "object" || Array.isArray(payload)) {
    return { streamedText, inText, textBuf };
  }

  const kind = payload.type;
  if (kind === "content_block_start") {
    const block = payload.content_block;
    if (block && typeof block === "object" && block.type === "text") {
      return { streamedText, inText: !structuredActivity, textBuf };
    }
    return { streamedText, inText, textBuf };
  }

  if (kind === "content_block_delta") {
    const delta = payload.delta;
    if (delta && typeof delta === "object" && delta.type === "text_delta") {
      const text = delta.text;
      if (typeof text === "string" && text) {
        if (structuredActivity) {
          return { streamedText: true, inText: false, textBuf };
        }
        // Buffer until newline or block end so live logs (one CloudWatch
        // event per flush chunk) do not show mid-word line breaks.
        return {
          streamedText: true,
          inText: true,
          textBuf: emitCompleteLines(textBuf + text),
        };
      }
    }
    return { streamedText, inText, textBuf };
  }

  if (kind === "content_block_stop" && inText) {
    const ended = endTextStream(true, textBuf);
    println();
    return { streamedText, inText: false, textBuf: ended.textBuf };
  }

  return { streamedText, inText, textBuf };
}

function handleClaudeActivityEvent(payload, activity, blocks, messageId) {
  if (
    !activity.enabled ||
    !payload ||
    typeof payload !== "object" ||
    Array.isArray(payload)
  ) {
    return;
  }
  const index = Number.isFinite(Number(payload.index))
    ? Number(payload.index)
    : blocks.size;
  if (payload.type === "content_block_start") {
    const block =
      payload.content_block && typeof payload.content_block === "object"
        ? payload.content_block
        : {};
    const id = String(
      block.id || `${messageId || activity.activityId}-block-${index}`,
    );
    if (block.type === "text" || block.type === "thinking") {
      const kind = block.type === "thinking" ? "reasoning" : "assistant";
      blocks.set(index, { id, kind });
      activity.startContent(kind, id);
      return;
    }
    if (block.type === "tool_use") {
      const name = String(block.name || "tool");
      blocks.set(index, { id, kind: "tool", name, partialInput: "" });
      activity.startTool({
        id,
        kind: normalizeClaudeToolKind(name),
        name,
        input: activityToolInputDetail(name, block.input),
      });
    }
    return;
  }
  const tracked = blocks.get(index);
  if (!tracked) {
    return;
  }
  if (payload.type === "content_block_delta") {
    const delta =
      payload.delta && typeof payload.delta === "object" ? payload.delta : {};
    if (delta.type === "text_delta" && tracked.kind === "assistant") {
      activity.appendContent("assistant", tracked.id, delta.text || "");
    } else if (
      delta.type === "thinking_delta" &&
      tracked.kind === "reasoning"
    ) {
      activity.appendContent("reasoning", tracked.id, delta.thinking || "");
    } else if (delta.type === "input_json_delta" && tracked.kind === "tool") {
      tracked.partialInput += String(delta.partial_json || "");
    }
    return;
  }
  if (payload.type !== "content_block_stop") {
    return;
  }
  if (tracked.kind === "tool") {
    if (tracked.partialInput && !validJSONObject(tracked.partialInput)) {
      activity.notice(
        "malformed_tool_input",
        `Claude returned malformed input for ${tracked.name}.`,
      );
    }
    activity.updateToolInput(
      tracked.id,
      normalizedToolInput(tracked.partialInput, tracked.name),
      true,
    );
  } else {
    activity.endContent(tracked.id);
  }
  blocks.delete(index);
}

function flushClaudeActivityToolInputs(activity, blocks) {
  if (!activity.enabled) {
    return;
  }
  for (const tracked of blocks.values()) {
    if (
      tracked.kind !== "tool" ||
      !tracked.partialInput ||
      !validJSONObject(tracked.partialInput)
    ) {
      continue;
    }
    activity.updateToolInput(
      tracked.id,
      normalizedToolInput(tracked.partialInput, tracked.name),
      true,
    );
  }
}

function validJSONObject(text) {
  try {
    const value = JSON.parse(text);
    return Boolean(value && typeof value === "object" && !Array.isArray(value));
  } catch (_err) {
    return false;
  }
}

function normalizedToolInput(partialInput, name) {
  const text = String(partialInput || "");
  if (!text) {
    return "";
  }
  try {
    const value = JSON.parse(text);
    if (value && typeof value === "object" && !Array.isArray(value)) {
      return activityToolInputDetail(name, value) || JSON.stringify(value);
    }
  } catch (_err) {
    // Keep malformed provider input visible for diagnosis.
  }
  return text;
}

function normalizeClaudeToolKind(name) {
  const kind = String(name || "tool").toLowerCase();
  if (kind === "bash") return "bash";
  if (kind === "read") return "read";
  if (["edit", "multiedit", "notebookedit"].includes(kind)) return "edit";
  if (kind === "write") return "write";
  if (kind === "websearch") return "web_search";
  if (kind === "webfetch") return "web_fetch";
  if (kind.includes("search") || kind === "grep" || kind === "glob")
    return "search";
  return kind;
}

function activityToolInputDetail(name, input) {
  if (!input || typeof input !== "object" || Array.isArray(input)) {
    return input == null ? "" : String(input);
  }
  if (Object.keys(input).length === 0) {
    return "";
  }
  const lowered = String(name || "").toLowerCase();
  if (lowered === "bash" && typeof input.command === "string") {
    return input.command;
  }
  for (const key of ["file_path", "path", "pattern", "query", "command"]) {
    if (typeof input[key] === "string" && input[key].trim()) {
      return input[key];
    }
  }
  return JSON.stringify(input);
}

function emitCompleteLines(buf) {
  while (true) {
    const idx = buf.indexOf("\n");
    if (idx < 0) {
      return buf;
    }
    println(buf.slice(0, idx));
    buf = buf.slice(idx + 1);
  }
}

function endTextStream(inText, textBuf) {
  if (!inText && !textBuf) {
    return { inText: false, textBuf: "" };
  }
  if (textBuf) {
    println(textBuf);
  } else if (inText) {
    println();
  }
  return { inText: false, textBuf: "" };
}

function assistantTextFromMessage(message) {
  const content =
    message && Array.isArray(message.content) ? message.content : [];
  return content
    .filter(
      (block) =>
        block && block.type === "text" && typeof block.text === "string",
    )
    .map((block) => block.text.replace(/\s+$/, ""))
    .filter((text) => text.trim())
    .join("\n\n");
}

function formatAssistant(
  event,
  streamedText,
  tools,
  activity = createDisabledActivityStream(),
) {
  const message = event.message;
  if (!message || typeof message !== "object") {
    return;
  }
  const content = message.content;
  if (!Array.isArray(content)) {
    return;
  }

  for (const block of content) {
    if (!block || typeof block !== "object") {
      continue;
    }
    if (block.type === "text" && !streamedText) {
      const text = block.text;
      if (typeof text === "string" && text.trim()) {
        println(text.replace(/\s+$/, ""));
        println();
      }
    } else if (block.type === "tool_use") {
      formatToolUse(block, tools);
    } else if (block.type === "thinking") {
      const thinking = block.thinking;
      if (
        !activity.enabled &&
        typeof thinking === "string" &&
        thinking.trim()
      ) {
        println("Thinking");
        println(truncateText(thinking.trim()));
        println();
      }
    }
  }
}

function formatUser(event, tools, activity = createDisabledActivityStream()) {
  const message = event.message;
  if (!message || typeof message !== "object") {
    return;
  }
  const content = message.content;
  if (!Array.isArray(content)) {
    return;
  }

  for (const block of content) {
    if (!block || typeof block !== "object" || block.type !== "tool_result") {
      continue;
    }
    const body = toolResultText(block.content);
    tools.emitStart(block.tool_use_id);
    if (body.trim()) {
      if (activity.enabled) {
        activity.appendToolOutput(
          block.tool_use_id,
          body.replace(/\s+$/, ""),
          block.is_error ? "stderr" : "stdout",
        );
      } else {
        println(truncateText(body.replace(/\s+$/, "")));
      }
    }
    activity.endTool(block.tool_use_id, {
      status: block.is_error ? "failed" : "passed",
    });
    tools.end(Boolean(block.is_error), block.tool_use_id);
  }
}

function formatResult(event) {
  const isError = Boolean(event.is_error);
  const status = isError ? "failed" : "done";
  const parts = [isError ? `✗ ${status}` : `✓ ${status}`];

  if (event.num_turns != null) {
    parts.push(`${event.num_turns} turns`);
  }
  if (event.total_cost_usd != null) {
    const cost = Number(event.total_cost_usd);
    parts.push(
      Number.isFinite(cost)
        ? `$${cost.toFixed(4)}`
        : `$${event.total_cost_usd}`,
    );
  }
  if (event.duration_ms != null) {
    const ms = Number(event.duration_ms);
    if (Number.isFinite(ms)) {
      parts.push(`${(ms / 1000).toFixed(1)}s`);
    }
  }

  println(parts.join(" · "));

  const result = event.result;
  if (typeof result === "string" && result.trim() && isError) {
    println(result.replace(/\s+$/, ""));
  }
}

function formatToolUse(block, tools) {
  const name = String(block.name || "tool");
  const kind = name.toLowerCase();
  tools.start(kind, toolInputDetail(name, block.input) || kind, block.id);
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
      return command.trim().split(/\r?\n/).join(" ");
    }
  }
  if (["read", "write", "edit", "notebookedit"].includes(lowered)) {
    for (const key of ["file_path", "path", "notebook_path"]) {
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

function toolResultText(content) {
  if (content == null) {
    return "";
  }
  if (typeof content === "string") {
    return content;
  }
  if (Array.isArray(content)) {
    return content
      .map((item) => {
        if (item && typeof item === "object") {
          if (item.type === "image") {
            return `[image: ${item.mimeType || "unknown type"}; content omitted from logs]`;
          }
          if (typeof item.text === "string") {
            return item.text;
          }
          return JSON.stringify(item);
        }
        return String(item);
      })
      .join("\n");
  }
  return String(content);
}

function truncateText(text) {
  const activity = loadActivityStreamModule();
  text = activity.sanitizeLogText ? activity.sanitizeLogText(text) : String(text);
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

function chatReplyFromClaudeLines(rawLines) {
  const reply = loadTaskChatFinalReply();
  const formatter = createFormatter();
  for (const line of rawLines) {
    formatter.handleLine(typeof line === "string" ? line : JSON.stringify(line));
  }
  const finalText = formatter.finalReply();
  const lastPostedText = formatter.lastPostedText();
  return {
    finalText,
    lastPostedText,
    shouldPost: reply.shouldPostFinalReply(finalText, lastPostedText),
  };
}

function formatStreamJsonLines(rawLines, options) {
  const formatter = createFormatter(
    undefined,
    undefined,
    undefined,
    options && options.model,
  );
  for (const line of rawLines) {
    formatter.handleLine(line);
  }
  const failed = formatter.resultFailed();
  formatter.flush(failed);
  let result = {};
  try {
    result = JSON.parse(
      formatter.resultWithTelemetry({
        failed,
        model: options && options.model,
      }),
    );
  } catch (_err) {
    result = {};
  }
  return { failed, result };
}

if (require.main === module) {
  main();
}

// postClaudeFinalReply saves the turn text after the same redaction the log uses.
async function postClaudeFinalReply(options) {
  const activity = loadActivityStreamModule();
  const raw = String((options && options.text) || "");
  const safe = activity.sanitizeLogText ? activity.sanitizeLogText(raw, options && options.env) : raw;
  const reply = loadTaskChatFinalReply();
  return reply.postFinalChatReply({
    text: raw,
    postText: safe,
    lastPostedText: options && options.lastPostedText,
    writeError: options && options.writeError,
    env: options && options.env,
    request: options && options.request,
  });
}

module.exports = {
  reportSubscriptionUsage,
  thinkingArgs,
  allowedClaudeTools,
  postClaudeFinalReply,
  claudeSubscriptionAuthFailure,
  claudeChildEnv,
  claudeIsolationArgs,
  subscriptionAuthEnabled,
  disallowedClaudeTools,
  claudeContinuationArgs,
  claudePermissionMode,
  claudeSessionIDFromEvent,
  claudeModelCallOutcomes,
  formatStreamJsonLines,
  chatReplyFromClaudeLines,
  planningSystemPrompt,
  workspaceMCPServers,
  writeClaudeMCPConfig,
};
