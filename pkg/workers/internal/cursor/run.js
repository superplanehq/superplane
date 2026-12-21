"use strict";

const fs = require("node:fs");
const path = require("node:path");
const { checkoutFS } = require("./checkout_fs");

const taskDir = __dirname;
const resultFile = process.env.SUPERPLANE_RESULT_FILE;
const usageFile = path.join(taskDir, "cursor_usage.json");
const { createActivityStream, sanitizeLogText, sanitizeLogValue } = require(path.join(taskDir, "activity_stream.js"));

function checkoutDirectory() {
  const root = fs.realpathSync(fs.readFileSync(path.join(taskDir, "task_cwd"), "utf8").trim());
  const cwd = fs.realpathSync(process.cwd());
  const relative = path.relative(root, cwd);
  if (relative === ".." || relative.startsWith("../") || path.isAbsolute(relative)) throw new Error();
  return cwd;
}

// Match cursor.Variant.Key's sorted query encoding, including spaces and
// punctuation that URLSearchParams would encode differently from Go.
function variantKey(variant) {
  const values = new Map();
  for (const { id, value } of variant.params ?? []) {
    if (!id || !value || id === "maxMode" || values.has(id)) return "";
    values.set(id, value);
  }
  if (variant.isMaxMode) values.set("maxMode", "true");
  const escape = (s) => encodeURIComponent(s).replaceAll("%20", "+")
    .replace(/[!'()*]/g, (c) => "%" + c.charCodeAt(0).toString(16).toUpperCase());
  return [...values.keys()].sort((a, b) => Buffer.compare(Buffer.from(a), Buffer.from(b)))
    .map((key) => `${escape(key)}=${escape(values.get(key))}`).join("&");
}

function selectModel(models, id, variantID) {
  const entry = models.find((item) => item.id === id);
  if (!entry || !id) return undefined;
  if (variantID === "") return { id, params: [], maxMode: false };
  const variant = variantID === undefined
    ? entry.variants?.find((item) => item.isDefault) ?? entry.variants?.[0]
    : entry.variants?.find((item) => variantKey(item) === variantID);
  if (variant) return { id, params: variant.params ?? [], maxMode: variant.isMaxMode === true };
  if (variantID !== undefined) return undefined;
  const params = [];
  for (const { id, values } of entry.parameters ?? []) {
    if (!values?.length) return undefined;
    params.push({ id, value: values[0].value });
  }
  return { id, params, maxMode: false };
}

function matchesModel(actual, selected) {
  return actual?.id === selected.id && Boolean(actual.maxMode) === selected.maxMode &&
    (actual.params?.length ?? 0) === selected.params.length && selected.params.every(({ id, value }) =>
      actual.params.some((parameter) => parameter.id === id && parameter.value === value));
}

function scopedMCP(taskTools) {
  // The SDK cannot filter tools on external servers. Only mount our server,
  // which checks the task token's restricted grants for discovery and calls.
  if (!process.env.SUPERPLANE_RUNNER_TOKEN_FILE) return {};
  const names = ["PATH", "SUPERPLANE_BASE_URL", "SUPERPLANE_RUNNER_TOKEN_FILE", "SUPERPLANE_TASK_DIR", "SUPERPLANE_TASK_ID"];
  // open_pull_request runs Git in the checkout. It needs the same credential
  // helpers, commit identity and draft policy as the trusted shell steps.
  if (taskTools) names.push(
    "HOME", "BASE", "DRAFT_PULL_REQUESTS", "COAUTHORS", "GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL",
    "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL", "GITHUB_TOKEN", "GH_HOST", "GH_ENTERPRISE_TOKEN",
    "BITBUCKET_GIT_USERNAME", "BITBUCKET_TOKEN",
  );
  const env = Object.fromEntries(names
    .filter((name) => process.env[name] !== undefined).map((name) => [name, process.env[name]]));
  return {
    superplane_global: {
      type: "stdio", command: process.execPath, args: [path.join(taskDir, "superplane_mcp/server.js")], cwd: process.cwd(), env,
    },
  };
}

function availableUsage(usage = {}) {
  // The SDK includes cache reads and writes in input, and reasoning in output.
  // SuperPlane sums the five categories separately.
  const cached = (usage.cacheReadTokens ?? 0) + (usage.cacheWriteTokens ?? 0);
  return Object.fromEntries(Object.entries({
    input_tokens: usage.inputTokens === undefined ? undefined : Math.max(0, usage.inputTokens - cached),
    output_tokens: usage.outputTokens === undefined ? undefined : Math.max(0, usage.outputTokens - (usage.reasoningTokens ?? 0)),
    cache_read_input_tokens: usage.cacheReadTokens,
    cache_creation_input_tokens: usage.cacheWriteTokens,
    reasoning_tokens: usage.reasoningTokens,
  }).filter(([, value]) => typeof value === "number" && Number.isFinite(value) && value >= 0));
}

function preparePrompt(promptPath, planning, fresh, taskTools) {
  const input = fs.readFileSync(promptPath, "utf8");
  if (!planning) {
    // local.fs overlays /tmp with a fresh in-memory tree on every send.
    // Use the checkout's read-only diff mount for restricted reviewers.
    if (!taskTools) return input.replaceAll("/tmp/pr.diff", "/superplane-input/pr.diff");
    return input.replace(/\/tmp\/(pr\.diff|proposal\.json|review-request\.json)\b/g,
      (_, name) => path.join(taskDir, "cursor-" + name));
  }
  const protocol = require("./analysis_protocol");
  let prompt = protocol.withoutEmbeddedAnalysisProtocol(input);
  const file = path.join(taskDir, "planning_additional_instructions.md");
  const instructions = fs.existsSync(file) ? fs.readFileSync(file, "utf8").trim() : "";
  // The common follow-up loop already appends project instructions.
  if (instructions && !prompt.includes(instructions)) prompt += "\n\n" + instructions;
  prompt = protocol.withAnalysisContinuation(taskDir, fresh ? 0 : 1, prompt);
  // SDK 1.5.3 restricts systemPrompt to specially enabled accounts.
  return protocol.analysisProtocol(process.env) + "\n\n" + prompt;
}

function cursorFailure(error) {
  if (error?.status === 422) return "cursor_model";
  if (error?.status === 429) return "cursor_quota";
  if (error?.status === 401 || error?.status === 403) return "cursor_connection";
  return "cursor_retry";
}

function addUsage(total, usage) {
  for (const [key, value] of Object.entries(usage)) total[key] = (total[key] ?? 0) + value;
}

function turnMeasurements(state, run, result, streamed, succeeded) {
  // A rejected selection never starts a billable turn.
  if (!run) return;
  const reported = result?.model ?? run?.model;
  if (typeof reported?.id === "string" && reported.id.trim() && !reported.id.includes("\0")) {
    state.model = reported.id;
  }
  // Run and result usage are cumulative. A completed turn's stream event
  // is only a fallback when the SDK cannot return its final measurement.
  const cumulative = result?.usage ?? run?.usage;
  const usage = cumulative ? availableUsage(cumulative) : streamed;
  addUsage(state.usage, usage);
  const fields = ["input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"];
  if (!succeeded || fields.some((field) => usage[field] === undefined)) state.partial = true;
}

function readMeasurements() {
  if (!fs.existsSync(usageFile)) return { usage: {} };
  const state = JSON.parse(fs.readFileSync(usageFile, "utf8"));
  return state?.usage ? state : { usage: {} };
}

function measurementFields(state) {
  const measured = Object.keys(state.usage).length > 0;
  return {
    model: state.model,
    failure_reason: state.failureReason,
    ...(measured ? { usage: state.usage } : {}),
    ...(measured && state.partial ? { usage_partial: true } : {}),
  };
}

// WrapAgentStepCommand calls this after every step, including failed shell
// steps. Only the adapter's cumulative measurements may feed the usage parser.
function mergeUsage(file = resultFile) {
  if (!file || (!fs.existsSync(file) && !fs.existsSync(usageFile))) return;
  const fields = measurementFields(readMeasurements());
  const measured = Object.values(fields).some((value) => value !== undefined);
  let result = {};
  if (fs.existsSync(file)) {
    const raw = fs.readFileSync(file, "utf8");
    try {
      result = JSON.parse(raw);
    } catch {
      // The runner accepts only valid JSON. Keep plain text as a string.
      result = raw;
      if (!measured) fs.writeFileSync(file, JSON.stringify(raw));
    }
    if (!result || typeof result !== "object" || Array.isArray(result)) {
      if (!measured) return;
      result = {result};
    }
  }
  for (const key of [
    "model", "model_id", "usage", "usage_partial", "failure_reason", "total_cost_usd", "cost_usd",
    "input_tokens", "prompt_tokens", "output_tokens", "completion_tokens", "reasoning_tokens",
    "cache_read_input_tokens", "cached_input_tokens", "cache_read_tokens", "cache_creation_input_tokens", "cache_write_tokens",
  ]) delete result[key];
  fs.writeFileSync(file, JSON.stringify({...result, ...fields}));
}

async function runPrompt(loadSDK, promptPath, modelID, proxy, variantID) {
  let run, agent, activity;
  let canceled = false;
  const cancel = () => {
    canceled = true;
    run?.cancel().catch(() => {});
  };
  process.on("SIGINT", cancel);
  process.on("SIGTERM", cancel);
  let message = "Grok Build could not run this prompt.";
  let state = { usage: {} };
  let failureReason, result, redactionEnv = process.env;
  let succeeded = false;
  const streamed = {};
  let assistantText = "";
  let sequence = 0;

  function flushAssistantText(end = assistantText.length) {
    const raw = assistantText.slice(0, end);
    assistantText = assistantText.slice(end + 1);
    if (!raw) return;
    const text = sanitizeLogText(raw, redactionEnv);
    if (!activity.enabled) {
      console.log(text);
      return;
    }
    const id = `message-${++sequence}`;
    activity.appendContent("assistant", id, text);
    activity.endContent(id);
  }

  try {
    state = readMeasurements();
    const cwd = checkoutDirectory();
    if (!proxy) {
      message = "The Grok Build subscription proxy is unavailable.";
      throw new Error();
    }
    const { url, credential: apiKey } = proxy;
    for (const name of Object.keys(process.env)) {
      if (name.startsWith("CURSOR_")) delete process.env[name];
    }
    process.env.CURSOR_BACKEND_URL = url;
    const planning = process.env.SUPERPLANE_PLANNING_SESSION_KIND === "work_order_analysis";
    const readOnly = planning || process.env.SUPERPLANE_CURSOR_PLANNING_READ_ONLY === "yes";
    const taskTools = !readOnly && process.env.SUPERPLANE_CURSOR_TASK_TOOLS === "yes";
    if (taskTools && process.env.SUPERPLANE_VISUAL_EVIDENCE === "yes") {
      const evidence = path.join(taskDir, "evidence");
      fs.mkdirSync(evidence, { recursive: true, mode: 0o700 });
      process.env.PLAYWRIGHT_MCP_OUTPUT_DIR = evidence;
      process.env.PLAYWRIGHT_MCP_BROWSER ||= "chromium";
    }
    redactionEnv = { ...process.env, SUPERPLANE_CURSOR_PROXY_TOKEN: apiKey };
    const sdk = loadSDK();
    const { Cursor, createAgentPlatform, JsonlLocalAgentStore } = sdk;
    Cursor.configure({ local: { useHttp1ForAgent: true } });
    const models = await Cursor.models.list({ apiKey });
    const model = selectModel(models, modelID, variantID);
    if (!model) {
      message = "The selected model or variant is unavailable for the assigned member's Grok Build connection.";
      failureReason = "cursor_model";
      throw new Error();
    }
    const countFile = path.join(taskDir, "prompt_count");
    const sessionFile = path.join(taskDir, "cursor_session");
    const turn = Number(fs.readFileSync(countFile, "utf8")) + 1;
    const store = path.join(taskDir, "cursor_store");
    fs.mkdirSync(store, { recursive: true, mode: 0o700 });
    const platform = await createAgentPlatform({ workspaceRef: taskDir, stateRoot: store, localStore: new JsonlLocalAgentStore(store) });
    const fresh = turn === 1 || (planning && Boolean(process.env.SUPERPLANE_ANALYSIS_REWIND));
    const local = { cwd, settingSources: [] };
    // The SDK rejects the shell when a virtual filesystem is mounted.
    // Task agents use their ephemeral checkout, including sibling repositories.
    if (!taskTools) {
      local.fs = checkoutFS(cwd, sdk);
      local.reportedWorkspacePath = "/";
      if (readOnly) local.fs.write = local.fs.delete = async (name) => { throw new sdk.WriteFailedError(name); };
    }
    const options = {
      apiKey, model, mode: readOnly ? "plan" : "agent",
      local,
      tools: readOnly ? ["read", "grep", "glob", "ls", "mcp"] : ["read", "edit", "grep", "glob", "ls", "delete", "mcp"],
      mcpServers: scopedMCP(taskTools),
    };
    if (taskTools) options.tools.push("shell");
    if (canceled) throw new Error();
    agent = fresh ? await platform.createAgent(options) : await platform.resumeAgent(fs.readFileSync(sessionFile, "utf8"), options);
    if (!matchesModel(agent.model, model)) {
      message = "Grok Build reported a different model than the selected model.";
      failureReason = "cursor_model";
      throw new Error();
    }
    if (canceled) throw new Error();
    activity = createActivityStream({ provider: "cursor", turn, env: redactionEnv });
    activity.start();
    const prompt = preparePrompt(promptPath, planning, fresh, taskTools);
    run = await agent.send(prompt, { model, mode: options.mode, mcpServers: options.mcpServers });
    if (canceled) await run.cancel();
    for await (const event of run.stream()) {
      if (event.type === "assistant") {
        for (const block of event.message.content) {
          if (block.type !== "text") continue;
          // A credential can span SDK deltas. Redact complete lines before either output sees them.
          assistantText += block.text;
          const newline = assistantText.lastIndexOf("\n");
          if (newline >= 0) flushAssistantText(newline);
        }
      } else if (event.type === "usage") {
        addUsage(streamed, availableUsage(event.usage));
      } else if (event.type === "tool_call") {
        if (!activity.enabled) flushAssistantText();
        if (event.status === "running") activity.startTool({ id: event.call_id, kind: "tool", name: event.name });
        else activity.endTool(event.call_id, { status: event.status === "completed" ? "passed" : "failed" });
      }
    }
    flushAssistantText();
    result = await run.wait();
    if ((run.model && !matchesModel(run.model, model)) || (result.model && !matchesModel(result.model, model))) {
      message = "Grok Build reported a different model than the selected model.";
      failureReason = "cursor_model";
      throw new Error();
    }
    if (canceled || result.status !== "finished") throw result.error ?? new Error();
    if (planning && process.env.SUPERPLANE_PLANNING_SESSION_ID) {
      failureReason = "cursor_retry";
      await require("./agent_message").recordAgentMessage(sanitizeLogText(result.result ?? "", redactionEnv));
    }
    fs.writeFileSync(sessionFile, agent.agentId, { mode: 0o600 });
    fs.writeFileSync(countFile, String(turn));
    succeeded = true;
  } catch (error) {
    flushAssistantText();
    failureReason ??= cursorFailure(error);
    if (error?.status === 422) message = "Select an available Grok Build model and variant for the assigned member.";
    if (canceled) message = "Grok Build run canceled.";
    console.error(message);
  } finally {
    turnMeasurements(state, run, result, streamed, succeeded);
    state.failureReason = succeeded ? undefined : failureReason;
    const payload = sanitizeLogValue({
      type: "result", is_error: !succeeded, result: succeeded ? (result.result ?? "") : "",
      ...(succeeded ? {} : { error: message }),
      ...measurementFields(state),
    }, redactionEnv);
    try {
      fs.writeFileSync(resultFile, JSON.stringify(payload));
      fs.writeFileSync(usageFile, JSON.stringify({...state, model: payload.model}), {mode: 0o600});
      activity?.end(succeeded ? "passed" : "failed");
      await activity?.flush();
    } finally {
      try { await agent?.[Symbol.asyncDispose](); } catch { /* Never print provider diagnostics. */ }
      process.removeListener("SIGINT", cancel);
      process.removeListener("SIGTERM", cancel);
    }
  }
  return succeeded ? 0 : 1;
}

if (require.main === module) {
  let proxy;
  try {
    proxy = JSON.parse(process.env.SUPERPLANE_CURSOR_SUBSCRIPTION_PROXY ?? "null");
  } catch {
    // Report an unavailable proxy without printing session data.
  }
  delete process.env.SUPERPLANE_CURSOR_SUBSCRIPTION_PROXY;
  runPrompt(() => require("/opt/cursor-sdk/node_modules/@cursor/sdk"), process.argv[2], process.argv[3], proxy, process.argv[4])
    .then((code) => { process.exitCode = code; }, () => { process.exitCode = 1; });
}

// Review turns have no checkout, tools, inherited session or live prompt log.
async function review(loadSDK, prompt, route) {
  const { url, credential: apiKey } = JSON.parse(process.env.SUPERPLANE_CURSOR_SUBSCRIPTION_PROXY);
  delete process.env.SUPERPLANE_CURSOR_SUBSCRIPTION_PROXY;
  if (!url || !apiKey) throw new Error();
  process.env.CURSOR_BACKEND_URL = url;
  const { Cursor, createAgentPlatform, JsonlLocalAgentStore } = loadSDK();
  Cursor.configure({ local: { useHttp1ForAgent: true } });
  const model = selectModel(await Cursor.models.list({ apiKey }), route.model, route.cursor_variant);
  if (!model) throw new Error();
  const cwd = process.cwd();
  const store = path.join(cwd, "store");
  fs.mkdirSync(store, { mode: 0o700 });
  const platform = await createAgentPlatform({ workspaceRef: cwd, stateRoot: store, localStore: new JsonlLocalAgentStore(store) });
  const options = { model, mode: "plan", mcpServers: {} };
  const agent = await platform.createAgent({ ...options, apiKey, local: { cwd, settingSources: [] }, tools: [] });
  const streamed = {};
  let run, result, succeeded = false;
  try {
    if (!matchesModel(agent.model, model)) throw new Error();
    run = await agent.send(prompt, options);
    for await (const event of run.stream()) {
      if (event.type === "usage") addUsage(streamed, availableUsage(event.usage));
      if (event.type === "tool_call") {
        await run.cancel();
        throw new Error();
      }
    }
    result = await run.wait();
    if (result.status !== "finished" || (run.model && !matchesModel(run.model, model)) ||
        (result.model && !matchesModel(result.model, model))) throw new Error();
    succeeded = true;
    return { text: result.result, usage: result.usage || run.usage ? availableUsage(result.usage ?? run.usage) : streamed };
  } finally {
    try {
      const state = readMeasurements();
      turnMeasurements(state, run, result, streamed, succeeded);
      fs.writeFileSync(usageFile, JSON.stringify(state), { mode: 0o600 });
    } finally {
      await agent[Symbol.asyncDispose]();
    }
  }
}

module.exports = { runPrompt, mergeUsage, review };
