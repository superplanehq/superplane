"use strict";

const fs = require("node:fs");
const path = require("node:path");

const taskDir = process.env.SUPERPLANE_TASK_DIR;
const resultFile = process.env.SUPERPLANE_RESULT_FILE;
const { createActivityStream, sanitizeLogText, sanitizeLogValue } = require(path.join(taskDir, "activity_stream.js"));
const redactionEnv = { ...process.env };
const model = { id: "composer-2.5" };

function taskMCPServers() {
  const servers = Object.create(null);
  const config = path.join(taskDir, "workspace_mcp.json");
  if (fs.existsSync(config)) {
    for (const server of JSON.parse(fs.readFileSync(config, "utf8")).servers) {
      if (server.disabledTools?.length) {
        // The SDK has no per-tool MCP filter. Keep restricted servers closed.
        console.log(sanitizeLogText(`Skipping MCP server ${server.name} because it has restricted tools.`, redactionEnv));
        continue;
      }
      servers[server.name] = { type: "http", url: server.url, headers: server.headers };
    }
  }
  if (process.env.SUPERPLANE_RUNNER_TOKEN) {
    servers.superplane_global = {
      type: "stdio",
      command: process.execPath,
      args: [path.join(taskDir, "superplane_mcp/server.js")],
      env: { ...process.env },
      cwd: process.cwd(),
    };
  }
  return servers;
}

function logEvent(activity, event, sequence) {
  if (event.type === "assistant") {
    for (const block of event.message.content) {
      if (block.type !== "text") continue;
      if (activity.enabled) {
        const id = `message-${sequence++}`;
        activity.appendContent("assistant", id, block.text);
        activity.endContent(id);
      } else {
        console.log(sanitizeLogText(block.text, redactionEnv));
      }
    }
  } else if (event.type === "tool_call") {
    if (!activity.enabled) {
      console.log(sanitizeLogText(`${event.name} ${event.status}`, redactionEnv));
    } else if (event.status === "running") {
      activity.startTool({ id: event.call_id, kind: "tool", name: event.name });
    } else {
      activity.endTool(event.call_id, { status: event.status === "completed" ? "passed" : "failed" });
    }
  }
  return sequence;
}

async function runPrompt() {
  const key = fs.readFileSync(path.join(taskDir, "cursor_owner_key"), "utf8").trim();
  if (!key) throw new Error("The task owner must connect Cursor in Workspace Settings → Models.");
  redactionEnv.SUPERPLANE_CURSOR_API_KEY = key;
  // A workspace environment can contain SDK overrides from another integration.
  for (const name of Object.keys(process.env)) {
    if (name.startsWith("CURSOR_")) delete process.env[name];
  }
  const { createAgentPlatform, JsonlLocalAgentStore } = require("/opt/cursor-sdk/node_modules/@cursor/sdk");
  const sessionFile = path.join(taskDir, "cursor_session");
  const countFile = path.join(taskDir, "prompt_count");
  const turn = Number(fs.readFileSync(countFile, "utf8").trim()) + 1;
  const session = turn === 1 ? "" : fs.readFileSync(sessionFile, "utf8").trim();
  if (turn !== 1 && (!session || session.startsWith("bc-"))) {
    throw new Error("The local Cursor conversation is unavailable.");
  }
  const options = {
    apiKey: key,
    model,
    local: { cwd: process.cwd(), settingSources: [] },
    // Include the local coding and task tools. Model-backed tools and subagents
    // can start additional requests with a different model.
    tools: ["read", "edit", "grep", "glob", "ls", "shell", "delete", "readLints", "updateTodos", "readTodos", "mcp"],
    mcpServers: taskMCPServers(),
  };
  let prompt = fs.readFileSync(process.argv[2], "utf8");
  const planning = process.env.SUPERPLANE_PLANNING_SESSION_KIND === "work_order_analysis";
  if (planning) {
    const protocol = require(path.join(taskDir, "analysis_protocol.js"));
    prompt = protocol.withAnalysisContinuation(taskDir, turn - 1, prompt);
    if (!prompt.includes(protocol.analysisProtocol())) prompt = protocol.analysisProtocol() + "\n\n" + prompt;
  }

  const activity = createActivityStream({ provider: "cursor", turn, env: redactionEnv });
  if (activity.enabled) process.env.SUPERPLANE_ACTIVITY_ID = activity.activityId;
  // SDK checkpoint lookup is scoped to workspaceRef. Keep that scope stable
  // while each shell or prompt step chooses its own working directory.
  const platform = await createAgentPlatform({
    workspaceRef: taskDir,
    localStore: new JsonlLocalAgentStore(path.join(taskDir, "cursor_store")),
  });
  const agent = session ? await platform.resumeAgent(session, options) : await platform.createAgent(options);
  let run;
  let cancelled = false;
  const cancel = () => {
    cancelled = true;
    run?.cancel().catch(() => {});
  };
  process.once("SIGTERM", cancel);
  process.once("SIGINT", cancel);
  try {
    activity.start();
    if (agent.model?.id !== model.id || agent.model.maxMode || agent.model.params?.length) {
      throw new Error("Composer 2.5 at its standard rate is unavailable for this connection.");
    }
    fs.writeFileSync(sessionFile, agent.agentId, { mode: 0o600 });
    run = await agent.send(prompt, { model });
    if (cancelled) await run.cancel();
    let sequence = 0;
    for await (const event of run.stream()) sequence = logEvent(activity, event, sequence);
    const result = await run.wait();
    if (result.status !== "finished") throw new Error(result.error?.message || `Cursor run ${result.status}.`);
    const usage = result.usage || {};
    const payload = sanitizeLogValue({
      type: "result",
      is_error: false,
      model: model.id,
      result: result.result || "",
      usage: {
        input_tokens: usage.inputTokens || 0,
        // SDK reasoning tokens are included in outputTokens.
        output_tokens: Math.max(0, (usage.outputTokens || 0) - (usage.reasoningTokens || 0)),
        cache_read_input_tokens: usage.cacheReadTokens || 0,
        cache_creation_input_tokens: usage.cacheWriteTokens || 0,
        reasoning_tokens: usage.reasoningTokens || 0,
      },
    }, redactionEnv);
    fs.writeFileSync(resultFile, JSON.stringify(payload));
    require(path.join(taskDir, "llm_usage.js")).accumulate(taskDir, payload);
    fs.writeFileSync(countFile, String(turn));
    if (planning) await require(path.join(taskDir, "agent_message.js")).recordAgentMessage(payload.result);
    activity.end("passed");
  } catch (error) {
    activity.end("failed");
    throw error;
  } finally {
    process.removeListener("SIGTERM", cancel);
    process.removeListener("SIGINT", cancel);
    await activity.flush();
    await agent[Symbol.asyncDispose]();
  }
}

runPrompt().catch((error) => {
  const message = sanitizeLogText(error.message, redactionEnv);
  console.error(message);
  fs.writeFileSync(resultFile, JSON.stringify({ type: "result", is_error: true, error: message, result: "" }));
  process.exitCode = 1;
});
