#!/usr/bin/env node
"use strict";

/**
 * Global runner MCP server. It lists only the tools that the run token allows.
 * The backend checks the token scope again on every call.
 */

const { createClient } = require("./client");
const registry = require("./registry");
const stdio = require("./stdio");

const SERVER_NAME = "superplane_global";

// Codex stops waiting for a tool call after 300s. Claude Code and OpenCode wait
// much longer. Every tool call must return before the shortest agent limit.
const TOOL_CALL_TIMEOUT_MS = 270000;

// The task move and the assistant move share a name. A task run keeps the
// task tool. An assistant run keeps the tool that asks for intent.
// start_automation exists only on the assistant flow. list_automations is
// also on task runs, so it cannot select the assistant tool.
function asksIntent(tool) {
  const properties = tool.definition.inputSchema && tool.definition.inputSchema.properties;
  return Boolean(properties && properties.intent);
}

function chooseNamedTools(tools, names) {
  const assistant = names.has("start_automation");
  const byName = new Map();
  for (const tool of tools) {
    const name = tool.definition.name;
    if (!names.has(name)) continue;
    const current = byName.get(name);
    if (!current || assistant === asksIntent(tool)) byName.set(name, tool);
  }
  return [...byName.values()];
}

function definitionForRun({ definition, inputGrants }, names) {
  if (!inputGrants) return definition;
  const properties = { ...definition.inputSchema.properties };
  for (const [input, grant] of Object.entries(inputGrants)) {
    if (!names.has(grant)) delete properties[input];
  }
  return { ...definition, inputSchema: { ...definition.inputSchema, properties } };
}

function createHandler({
  client = createClient(),
  tools = client.env?.SUPERPLANE_REVIEW_PROMPT
    ? require("./modules/review").managedTools(client.env.SUPERPLANE_REVIEW_STAGE)
    : registry.allTools(),
  prepare = (names) => registry.prepare(names, client),
  toolCallTimeoutMs = TOOL_CALL_TIMEOUT_MS,
} = {}) {
  let allowed;
  let prepared = false;

  // A failed lookup is not cached, so the next request can retry it.
  function allowedNames(refresh = false) {
    if (refresh) allowed = undefined;
    if (!allowed) {
      allowed = client.request("GET", "/api/v1/runner/tools").then((result) => {
        const names = new Set(Array.isArray(result.tools) ? result.tools : []);
        try {
          if (!prepared) {
            prepare(names);
            prepared = true;
          }
        } catch (err) {
          process.stderr.write(`prepare global runner tools: ${stdio.errorMessage(err)}\n`);
        }
        return names;
      });
      allowed.catch(() => {
        allowed = undefined;
      });
    }
    return allowed;
  }

  async function callTool(id, params, transport) {
    const name = params && params.name;
    const names = await allowedNames();
    const tool = chooseNamedTools(tools, names).find((candidate) => candidate.definition.name === name);
    if (!tool) {
      transport.sendError(id, -32601, `Unknown tool: ${name}`);
      return;
    }
    try {
      const result = await withDeadline(
        tool.handler((params && params.arguments) || {}, client),
        toolCallTimeoutMs,
        `${name} did not finish in ${toolCallTimeoutMs / 1000}s and was stopped.`,
      );
      transport.sendResult(id, toolResult(result));
    } catch (err) {
      transport.sendResult(id, {
        content: [{ type: "text", text: stdio.errorMessage(err) }],
        isError: true,
      });
    }
  }

  return async function handle(message, transport) {
    const { id, method, params } = message || {};
    switch (method) {
      case "initialize":
        transport.sendResult(id, {
          protocolVersion: "2024-11-05",
          capabilities: { tools: {} },
          serverInfo: { name: SERVER_NAME, version: "1.0.0" },
        });
        return;
      case "notifications/initialized":
      case "notifications/cancelled":
        return;
      case "ping":
        transport.sendResult(id, {});
        return;
      case "tools/list": {
        const names = await allowedNames(true);
        const visible = chooseNamedTools(tools, names);
        transport.sendResult(id, { tools: visible.map((tool) => definitionForRun(tool, names)) });
        return;
      }
      case "tools/call":
        await callTool(id, params, transport);
        return;
      default:
        if (id != null) transport.sendError(id, -32601, `Unknown method: ${method}`);
    }
  };
}

function withDeadline(promise, timeoutMs, message) {
  let timer;
  const deadline = new Promise((_resolve, reject) => {
    timer = setTimeout(() => reject(new Error(message)), timeoutMs);
  });
  return Promise.race([Promise.resolve(promise), deadline]).finally(() => clearTimeout(timer));
}

// Image tools return their own content blocks, so the base64 image stays out
// of structuredContent.
function toolResult(result) {
  if (result && Array.isArray(result.content)) {
    return { content: result.content, structuredContent: result.structuredContent };
  }
  return { content: [{ type: "text", text: JSON.stringify(result) }], structuredContent: result };
}

if (require.main === module) {
  stdio.start(createHandler());
  registry.stopOnExit(process.stdin);
}

module.exports = { SERVER_NAME, createHandler };
