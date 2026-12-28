// Run one isolated turn with the task's existing authentication and usage helpers.
// Only the structured completion goes to stdout. Never forward provider diagnostics.
"use strict";

const fs = require("node:fs");
const path = require("node:path");
const { execFileSync } = require("node:child_process");
const { setTimeout: wait } = require("node:timers/promises");
const taskDir = process.env.SUPERPLANE_TASK_DIR;
const run = require(path.join(taskDir, "run.js"));
const task = JSON.parse(fs.readFileSync(0, "utf8"));
const { route, instructions, schema, limit } = task;
const input = JSON.stringify(task.evidence);
const system = instructions + "\nReturn only JSON matching this schema.\n" + JSON.stringify(schema);

function cli(program, args, env) {
  env = { ...env };
  for (const name of Object.keys(env)) if (name.startsWith("SUPERPLANE_")) delete env[name];
  return execFileSync(program, args, {
    env, input, encoding: "utf8", stdio: "pipe", timeout: 330000, maxBuffer: 8 << 20,
  });
}

function codex() {
  const env = run.codexExecEnv();
  fs.writeFileSync("schema.json", JSON.stringify(schema));
  const args = ["exec", "--json", "--ephemeral", "--skip-git-repo-check", "--ignore-user-config", "--ignore-rules",
    "--sandbox", "read-only", "--output-schema", "schema.json", "--output-last-message", "answer.json",
    "-m", route.model, ...run.thinkingArgs(route.thinking_level),
    "-c", "features.shell_tool=false", "-c", "features.unified_exec=false",
    "-c", "features.view_image=false", "-c", "features.goals=false", "-c", "features.image_generation=false",
    "-c", "features.multi_agent=false", "-c", "features.apps=false", "-c", 'web_search="disabled"',
    "-c", "developer_instructions=" + JSON.stringify(instructions)];
  if (env.OPENAI_BASE_URL) args.push("-c", "openai_base_url=" + JSON.stringify(env.OPENAI_BASE_URL));
  const events = cli("codex", [...args, "-"], env).trim().split("\n").map(line => JSON.parse(line));
  const turns = events.filter(e => e.type === "turn.completed");
  if (turns.length !== 1 || events.some(e => e.type === "turn.failed" ||
      (e.item && !["agent_message", "reasoning", "error"].includes(e.item.type)))) throw new Error();
  return { text: fs.readFileSync("answer.json", "utf8"), usage: inclusiveUsage(turns[0].usage) };
}

async function claude() {
  const env = run.claudeChildEnv(process.cwd());
  if (!env.ANTHROPIC_API_KEY && !env.CLAUDE_CODE_OAUTH_TOKEN) throw new Error();
  const raw = cli("claude", ["-p", ...run.claudeIsolationArgs(), "--tools", "", "--disable-slash-commands",
    "--no-session-persistence", "--output-format", "json", "--system-prompt", system,
    "--model", route.model, ...run.thinkingArgs(route.thinking_level)], { ...env, CLAUDE_CODE_MAX_OUTPUT_TOKENS: String(limit) });
  const result = JSON.parse(raw);
  await run.reportSubscriptionUsage({ model: route.model, windows: [] });
  return { text: result.result, usage: result.usage, cost: result.total_cost_usd,
    failed: result.is_error || result.subtype !== "success" };
}

// Responses, Chat Completions and Codex include cache reads and reasoning in their totals.
function inclusiveUsage(u) {
  const cached = u.cached_input_tokens ?? u.input_tokens_details?.cached_tokens ?? u.prompt_tokens_details?.cached_tokens ?? 0;
  const reasoning = u.reasoning_output_tokens ?? u.output_tokens_details?.reasoning_tokens ?? u.completion_tokens_details?.reasoning_tokens ?? 0;
  return { input_tokens: (u.input_tokens ?? u.prompt_tokens) - cached,
    output_tokens: (u.output_tokens ?? u.completion_tokens) - reasoning,
    cache_read_input_tokens: cached, reasoning_tokens: reasoning };
}

async function openRouter() {
  const custom = route.provider === "custom";
  const config = custom ? run.customLLMFromEnv(process.env) : {
    baseURL: run.openRouterAPIBaseURL(process.env), apiKey: process.env.OPENROUTER_API_KEY, apiType: "openai-compatible",
  };
  if (!config?.apiKey) throw new Error();
  const { apiType, baseURL, apiKey } = config;
  const model = run.catalogModelId(route.model);
  const headers = { "Content-Type": "application/json", Authorization: "Bearer " + apiKey };
  const user = { role: "user", content: input };
  let endpoint = "/chat/completions";
  let body = { model, messages: [{ role: "system", content: system }, user], max_tokens: limit };
  if (!custom) {
    body.provider = run.openRouterProviderRouting([]);
    if (route.thinking_level) body.reasoning = { effort: route.thinking_level };
  } else if (apiType === "anthropic") {
    endpoint = "/messages";
    delete headers.Authorization;
    headers["x-api-key"] = apiKey;
    headers["anthropic-version"] = "2023-06-01";
    body = { model, system, messages: [user], max_tokens: limit };
  } else if (apiType === "openai") {
    endpoint = "/responses";
    body = { model, instructions: system, input, max_output_tokens: limit, store: false };
  }
  for (let attempt = 1; ; attempt++) {
    const response = await fetch(baseURL.replace(/\/+$/, "") + endpoint, {
      method: "POST", headers, body: JSON.stringify(body), redirect: "error", signal: AbortSignal.timeout(300000),
    });
    if (!response.ok) {
      await response.body?.cancel();
      if (attempt >= 4 || (response.status !== 429 && response.status < 500)) throw new Error();
      const delay = run.retryWaitMs("retry-after: " + response.headers.get("retry-after"), attempt);
      if (delay > 60000) throw new Error();
      await wait(delay);
      continue;
    }
    const result = await response.json();
    const outcome = run.attemptOutcome(attempt);
    if (apiType === "anthropic") {
      return { text: result.content?.find(c => c.type === "text")?.text, usage: result.usage, outcome,
        failed: result.stop_reason !== "end_turn" };
    }
    const usage = inclusiveUsage(result.usage);
    if (apiType === "openai") {
      return { text: result.output?.find(m => m.type === "message")?.content?.find(c => c.type === "output_text")?.text,
        usage, outcome, failed: result.status !== "completed" };
    }
    const choice = result.choices?.[0];
    return { text: choice?.message?.content, usage, cost: result.usage.cost, outcome,
      failed: choice?.finish_reason !== "stop" || Boolean(result.error) };
  }
}

async function main() {
  let result;
  switch (route.harness) {
    case "codex": result = codex(); break;
    case "claude-code": result = await claude(); break;
    case "openrouter": result = await openRouter(); break;
    case "cursor":
      result = await run.review(() => require("/opt/cursor-sdk/node_modules/@cursor/sdk"), system + "\n" + input, route);
      break;
    default: throw new Error();
  }
  const { usage, text, cost, failed, outcome } = result;
  const model = route.model;
  if (route.harness !== "cursor") {
    require(path.join(taskDir, "llm_usage.js")).accumulate(taskDir, {
      model, usage, total_cost_usd: cost, modelCallOutcomes: [{ model, outcome: outcome ?? "attempt_1" }],
    });
  }
  if (failed) throw new Error();
  const cached = usage.cache_read_input_tokens ?? 0;
  process.stdout.write(JSON.stringify({
    model, data: JSON.parse(text), usd: cost, cached_tokens: cached,
    input_tokens: usage.input_tokens + cached + (usage.cache_creation_input_tokens ?? 0),
    output_tokens: usage.output_tokens + (usage.reasoning_tokens ?? 0),
  }));
}

main().catch(() => { process.exitCode = 1; });
