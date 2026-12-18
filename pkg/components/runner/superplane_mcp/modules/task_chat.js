"use strict";

function text(input, name) {
  return String((input && input[name]) || "").trim();
}

async function listAutomations(_input, client) {
  return client.request("GET", "/api/v1/runner/task-chat/automations");
}

async function startAutomation(input, client) {
  const automation = text(input, "automation");
  const manifestID = text(input, "manifest_id");
  const canvasID = text(input, "canvas_id");
  const requestID = text(input, "request_id");
  const intent = text(input, "intent");
  const origin = text(input, "origin_message_id");
  if ([automation, manifestID, canvasID].filter(Boolean).length !== 1) {
    throw new Error("Specify exactly one of automation, manifest_id, or canvas_id");
  }
  if (!requestID) throw new Error("request_id is required");
  if (intent !== "explicit" && intent !== "inferred") throw new Error("intent must be explicit or inferred");
  if (!origin) throw new Error("origin_message_id is required");
  const instructions = String((input && input.instructions) || "");
  if (Buffer.byteLength(instructions) > 16000) throw new Error("instructions must be at most 16000 bytes");
  const body = { instructions, request_id: requestID, intent, origin_message_id: origin };
  if (automation) body.automation = automation;
  if (manifestID) body.manifest_id = manifestID;
  if (canvasID) body.canvas_id = canvasID;
  if (input && input.revision) body.revision = input.revision;
  return client.request("POST", "/api/v1/runner/task-chat/start", body);
}

async function askUser(input, client) {
  const questions = input && Array.isArray(input.questions) ? input.questions : [];
  if (questions.length === 0) throw new Error("questions is required");
  return client.request("POST", "/api/v1/runner/task-chat/ask", { questions });
}

async function postMessage(input, client) {
  const message = text(input, "text");
  if (!message) throw new Error("text is required");
  return client.request("POST", "/api/v1/runner/task-chat/messages", { text: message });
}

async function listRuns(_input, client) {
  return client.request("GET", "/api/v1/runner/task-chat/runs");
}

async function getRun(input, client) {
  const runID = text(input, "run_id");
  if (!runID) throw new Error("run_id is required");
  return client.request("GET", `/api/v1/runner/task-chat/runs/${encodeURIComponent(runID)}`);
}

async function stopRun(input, client) {
  const runID = text(input, "run_id");
  const intent = text(input, "intent");
  const origin = text(input, "origin_message_id");
  if (!runID) throw new Error("run_id is required");
  if (intent !== "explicit" && intent !== "inferred") throw new Error("intent must be explicit or inferred");
  if (!origin) throw new Error("origin_message_id is required");
  return client.request("POST", "/api/v1/runner/task-chat/stop", {
    run_id: runID,
    intent,
    origin_message_id: origin,
  });
}

async function moveTask(input, client) {
  const stage = text(input, "stage");
  const intent = text(input, "intent");
  const origin = text(input, "origin_message_id");
  if (!stage) throw new Error("stage is required");
  if (intent !== "explicit" && intent !== "inferred") throw new Error("intent must be explicit or inferred");
  if (!origin) throw new Error("origin_message_id is required");
  return client.request("POST", "/api/v1/runner/task-chat/move", {
    stage,
    intent,
    origin_message_id: origin,
  });
}

async function searchHistory(input, client) {
  const query = new URLSearchParams();
  const q = text(input, "query");
  if (q) query.set("q", q);
  const before = text(input, "before");
  if (before) query.set("before", before);
  const after = text(input, "after");
  if (after) query.set("after", after);
  const suffix = query.toString() ? `?${query.toString()}` : "";
  return client.request("GET", `/api/v1/runner/task-chat/search${suffix}`);
}

const questionSchema = {
  type: "object",
  properties: {
    prompt: { type: "string" },
    recommended_option: { type: "string" },
    options: {
      type: "array",
      items: {
        type: "object",
        properties: {
          label: { type: "string" },
          action: {
            type: "object",
            properties: {
              type: { type: "string", enum: ["start_automation"] },
              automation: { type: "string", description: "Manifest id of the automation to start. Use only an automation with can_run true." },
              instructions: { type: "string", description: "Context for the run, as in start_automation. The user's answer is added after it." },
              revision: { type: "object", description: "Existing pull request or branch to update, as in start_automation." },
            },
            required: ["type", "automation"],
          },
        },
        required: ["label"],
      },
    },
  },
  required: ["prompt", "options"],
};

module.exports = {
  tools: [
    {
      definition: {
        name: "list_automations",
        description:
          "List the workspace automations for this task. Use canvas_id when you start one. can_run is false when this task cannot run that automation: do not start it, and do not offer it as an option. reason says why.",
        inputSchema: { type: "object", properties: {} },
      },
      handler: listAutomations,
    },
    {
      definition: {
        name: "start_automation",
        description:
          "Start one task automation. Pass intent explicit only when the user's message or chosen option names this action. The backend may ask for confirmation. " +
          "Choose a canvas_id with can_run true from list_automations. Pass revision only if the selected automation supports updating the existing pull request or branch.",
        inputSchema: {
          type: "object",
          properties: {
            manifest_id: { type: "string", description: "The manifest_id from list_automations, when present." },
            canvas_id: { type: "string", description: "The canvas_id from list_automations." },
            automation: { type: "string", description: "Legacy reference. Matches a manifest ID first, then a canvas UUID." },
            instructions: { type: "string" },
            request_id: { type: "string", description: "A new id for each new action. A repeated request_id returns the first result." },
            intent: { type: "string", enum: ["explicit", "inferred"] },
            origin_message_id: { type: "string" },
            revision: { type: "object", description: "Existing pull request or branch to update." },
          },
          required: ["request_id", "intent", "origin_message_id"],
          oneOf: [{ required: ["manifest_id"] }, { required: ["canvas_id"] }, { required: ["automation"] }],
        },
      },
      handler: startAutomation,
    },
    {
      definition: {
        name: "ask_user",
        description:
          "Ask the user a question in the task chat. An option can include an action that starts an automation when the user picks it. " +
          "The action takes the same instructions and revision as start_automation.",
        inputSchema: { type: "object", properties: { questions: { type: "array", items: questionSchema } }, required: ["questions"] },
      },
      handler: askUser,
    },
    {
      definition: {
        name: "post_message",
        description:
          "Post a short progress note into the task chat while you work. If your final reply is posted to the chat for you, do not repeat it here.",
        inputSchema: { type: "object", properties: { text: { type: "string" } }, required: ["text"] },
      },
      handler: postMessage,
    },
    {
      definition: {
        name: "list_runs",
        description: "List runs linked to this task, including runs that a trigger started.",
        inputSchema: { type: "object", properties: {} },
      },
      handler: listRuns,
    },
    {
      definition: {
        name: "get_run",
        description: "Read one run of this task: status, artifact versions, checks, and questions.",
        inputSchema: { type: "object", properties: { run_id: { type: "string" } }, required: ["run_id"] },
      },
      handler: getRun,
    },
    {
      definition: {
        name: "stop_run",
        description: "Stop one run of this task. Pass intent explicit only when the user asked to stop that run. A run the user did not start from chat needs confirmation.",
        inputSchema: {
          type: "object",
          properties: {
            run_id: { type: "string" },
            intent: { type: "string", enum: ["explicit", "inferred"] },
            origin_message_id: { type: "string" },
          },
          required: ["run_id", "intent", "origin_message_id"],
        },
      },
      handler: stopRun,
    },
    {
      definition: {
        name: "move_task",
        description: "Move this task to a stage. Pass the stage key. Pass intent explicit only when the user asked for that stage. Closing the task needs confirmation.",
        inputSchema: {
          type: "object",
          properties: {
            stage: { type: "string" },
            intent: { type: "string", enum: ["explicit", "inferred"] },
            origin_message_id: { type: "string" },
          },
          required: ["stage", "intent", "origin_message_id"],
        },
      },
      handler: moveTask,
    },
    {
      definition: {
        name: "search_chat_history",
        description: "Read older task chat messages that are not in the recent window. before and after are RFC3339 times.",
        inputSchema: {
          type: "object",
          properties: {
            query: { type: "string" },
            before: { type: "string" },
            after: { type: "string" },
          },
        },
      },
      handler: searchHistory,
    },
  ],
};
