"use strict";

const catalog = require("../generated/integrations");
const { SuperPlaneError } = require("../errors");

function call(action, input = {}, client) {
  if (!input || typeof input !== "object" || Array.isArray(input)) {
    return Promise.reject(new SuperPlaneError("invalid_input", "Pass an object with the action inputs."));
  }
  return client.request("POST", `/api/v1/runner/integrations/${action.provider}/actions/${action.method}`, input);
}

function sdk(createClient) {
  const providers = Object.create(null);
  for (const action of catalog) {
    const segments = action.method.split(".");
    const method = segments.pop();
    let namespace = (providers[action.provider] ??= Object.create(null));
    for (const segment of segments) {
      namespace = (namespace[segment] ??= Object.create(null));
    }
    namespace[method] = (input) => call(action, input, createClient());
  }
  return providers;
}

const tools = catalog.map((action) => ({
  definition: {
    name: action.toolName,
    description: `${action.description}. Uses the connection selected under integrations.${action.provider}.`,
    inputSchema: action.inputSchema,
    outputSchema: { type: "object", properties: { result: action.outputSchema }, required: ["result"], additionalProperties: false },
    annotations: { readOnlyHint: action.readOnly },
  },
  handler: async (input, client) => {
    const result = await call(action, input, client);
    return { content: [{ type: "text", text: JSON.stringify(result) }], structuredContent: { result } };
  },
}));

async function available(client) {
  const { tools: names } = await client.request("GET", "/api/v1/runner/tools");
  const allowed = new Set(names);
  return catalog.filter((action) => allowed.has(action.toolName));
}

module.exports = { tools, sdk, call, available };
