"use strict";

const fs = require("node:fs");
const path = require("node:path");
const { checkoutFS } = require("./checkout_fs");

const taskDir = __dirname;
const resultFile = process.env.SUPERPLANE_RESULT_FILE;
const { createActivityStream, sanitizeLogText, sanitizeLogValue } = require(path.join(taskDir, "activity_stream.js"));

function checkoutDirectory() {
  const root = fs.realpathSync(fs.readFileSync(path.join(taskDir, "task_cwd"), "utf8").trim());
  const cwd = fs.realpathSync(process.cwd());
  const relative = path.relative(root, cwd);
  if (relative === ".." || relative.startsWith("../") || path.isAbsolute(relative)) throw new Error();
  return cwd;
}

function selectModel(models, id) {
  const entry = models.find((item) => item.id === id);
  if (!entry) throw new Error();
  const variant = entry.variants?.find((item) => item.isDefault) ?? entry.variants?.[0];
  const params = variant?.params ?? (entry.parameters ?? []).map((parameter) => ({ id: parameter.id, value: parameter.values[0].value }));
  return { id, params, maxMode: variant?.isMaxMode === true };
}

function matchesModel(actual, selected) {
  return actual?.id === selected.id && Boolean(actual.maxMode) === selected.maxMode &&
    (actual.params?.length ?? 0) === selected.params.length && selected.params.every(({ id, value }) =>
      actual.params.some((parameter) => parameter.id === id && parameter.value === value));
}

function scopedMCP() {
  // The SDK cannot filter tools on external servers. Only mount our server,
  // which checks the task token's restricted grants for discovery and calls.
  if (!process.env.SUPERPLANE_RUNNER_TOKEN_FILE) return {};
  const env = Object.fromEntries(["PATH", "SUPERPLANE_BASE_URL", "SUPERPLANE_RUNNER_TOKEN_FILE", "SUPERPLANE_TASK_DIR", "SUPERPLANE_TASK_ID"]
    .filter((name) => process.env[name] !== undefined).map((name) => [name, process.env[name]]));
  return {
    superplane_global: {
      type: "stdio", command: process.execPath, args: [path.join(taskDir, "superplane_mcp/server.js")], cwd: process.cwd(), env,
    },
  };
}

function availableUsage(usage = {}) {
  return Object.fromEntries(Object.entries({
    input_tokens: usage.inputTokens,
    output_tokens: usage.outputTokens === undefined ? undefined : Math.max(0, usage.outputTokens - (usage.reasoningTokens ?? 0)),
    cache_read_input_tokens: usage.cacheReadTokens,
    cache_creation_input_tokens: usage.cacheWriteTokens,
    reasoning_tokens: usage.reasoningTokens,
  }).filter(([, value]) => typeof value === "number" && Number.isFinite(value) && value >= 0));
}

async function runPrompt(loadSDK, promptPath, modelID, proxy) {
  let run, agent, activity;
  let canceled = false;
  const cancel = () => {
    canceled = true;
    run?.cancel().catch(() => {});
  };
  process.on("SIGINT", cancel);
  process.on("SIGTERM", cancel);
  let message = "Cursor could not run this prompt.";
  const usageFile = path.join(taskDir, "cursor_usage.json");
  let total = {};
  try {
    if (fs.existsSync(usageFile)) total = JSON.parse(fs.readFileSync(usageFile, "utf8")) ?? {};
    const cwd = checkoutDirectory();
    if (!proxy) {
      message = "The Cursor subscription proxy is unavailable.";
      throw new Error();
    }
    const { url, credential: apiKey } = proxy;
    for (const name of Object.keys(process.env)) {
      if (name.startsWith("CURSOR_")) delete process.env[name];
    }
    process.env.CURSOR_BACKEND_URL = url;
    const redactionEnv = { ...process.env, SUPERPLANE_CURSOR_PROXY_TOKEN: apiKey };
    const sdk = loadSDK();
    const { Cursor, createAgentPlatform, JsonlLocalAgentStore } = sdk;
    Cursor.configure({ local: { useHttp1ForAgent: true } });
    message = "The selected model is unavailable for the assigned member's Cursor connection.";
    const models = await Cursor.models.list({ apiKey });
    const model = selectModel(models, modelID);
    message = "Cursor could not run this prompt.";
    const countFile = path.join(taskDir, "prompt_count");
    const sessionFile = path.join(taskDir, "cursor_session");
    const turn = Number(fs.readFileSync(countFile, "utf8")) + 1;
    const store = path.join(taskDir, "cursor_store");
    fs.mkdirSync(store, { recursive: true, mode: 0o700 });
    const platform = await createAgentPlatform({ workspaceRef: taskDir, stateRoot: store, localStore: new JsonlLocalAgentStore(store) });
    const fsView = checkoutFS(cwd, sdk);
    const options = {
      apiKey, model, mode: "agent",
      local: { cwd, settingSources: [], fs: fsView, reportedWorkspacePath: "/" },
      tools: ["read", "edit", "grep", "glob", "ls", "delete", "mcp"],
      mcpServers: scopedMCP(),
    };
    if (canceled) throw new Error();
    agent = turn === 1 ? await platform.createAgent(options) : await platform.resumeAgent(fs.readFileSync(sessionFile, "utf8"), options);
    if (!matchesModel(agent.model, model)) {
      message = "Cursor reported a different model than the selected model.";
      throw new Error();
    }
    if (canceled) throw new Error();
    activity = createActivityStream({ provider: "cursor", turn, env: redactionEnv });
    activity.start();
    run = await agent.send(fs.readFileSync(promptPath, "utf8"), { model, mode: "agent", mcpServers: options.mcpServers });
    if (canceled) await run.cancel();
    let sequence = 0;
    for await (const event of run.stream()) {
      if (event.type === "assistant") {
        for (const block of event.message.content) {
          if (block.type !== "text") continue;
          const text = sanitizeLogText(block.text, redactionEnv);
          if (activity.enabled) {
            const id = `message-${++sequence}`;
            activity.appendContent("assistant", id, text);
            activity.endContent(id);
          } else {
            console.log(text);
          }
        }
      } else if (event.type === "tool_call") {
        if (event.status === "running") activity.startTool({ id: event.call_id, kind: "tool", name: event.name });
        else activity.endTool(event.call_id, { status: event.status === "completed" ? "passed" : "failed" });
      }
    }
    const result = await run.wait();
    if ((run.model && !matchesModel(run.model, model)) || (result.model && !matchesModel(result.model, model))) {
      message = "Cursor reported a different model than the selected model.";
      throw new Error();
    }
    const succeeded = !canceled && result.status === "finished";
    const usage = availableUsage(result.usage);
    for (const [key, value] of Object.entries(usage)) total[key] = (total[key] ?? 0) + value;
    const payload = sanitizeLogValue({
      type: "result", model: model.id, is_error: !succeeded, result: succeeded ? (result.result ?? "") : "",
      ...(succeeded ? {} : { error: canceled ? "Cursor run canceled." : message }),
      ...(Object.keys(total).length ? { usage: total } : {}),
    }, redactionEnv);
    fs.writeFileSync(resultFile, JSON.stringify(payload));
    if (!succeeded) {
      console.error(payload.error);
      activity.end("failed");
      return 1;
    }
    fs.writeFileSync(usageFile, JSON.stringify(total));
    fs.writeFileSync(sessionFile, agent.agentId, { mode: 0o600 });
    fs.writeFileSync(countFile, String(turn));
    activity.end("passed");
    return 0;
  } catch {
    if (canceled) message = "Cursor run canceled.";
    console.error(message);
    fs.writeFileSync(resultFile, JSON.stringify({
      type: "result", is_error: true, error: message, result: "",
      ...(Object.keys(total).length ? { usage: total } : {}),
    }));
    activity?.end("failed");
    return 1;
  } finally {
    try { await activity?.flush(); } finally {
      try { await agent?.[Symbol.asyncDispose](); } catch { /* Never print provider diagnostics. */ }
      process.removeListener("SIGINT", cancel);
      process.removeListener("SIGTERM", cancel);
    }
  }
}

if (require.main === module) {
  let proxy;
  try {
    proxy = JSON.parse(process.env.SUPERPLANE_CURSOR_SUBSCRIPTION_PROXY ?? "null");
  } catch {
    // Report an unavailable proxy without printing session data.
  }
  delete process.env.SUPERPLANE_CURSOR_SUBSCRIPTION_PROXY;
  runPrompt(() => require("/opt/cursor-sdk/node_modules/@cursor/sdk"), process.argv[2], process.argv[3], proxy)
    .then((code) => { process.exitCode = code; }, () => { process.exitCode = 1; });
}

module.exports = { runPrompt };
