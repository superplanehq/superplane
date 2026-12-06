"use strict";

const tools = [
  {
    definition: {
      name: "list_automations",
      description: "List this task workspace's automations, names, descriptions, columns, and invocation limits. Only entries with can_run=true can be started with run_automation. Columns organize automations; invocation does not move the task.",
      inputSchema: { type: "object", properties: {} },
    },
    handler: (_input, client) => client.request("GET", "/api/v1/runner/automations"),
  },
  {
    definition: {
      name: "list_automation_runs",
      description: "Inspect this task's automation runs, newest first (50 per page). State and result describe actual progress. Inspect outputs with list_artifacts and list_checks. If has_more is true, pass the last run's id as before_run_id for the next page.",
      inputSchema: {
        type: "object",
        properties: { before_run_id: { type: "string", description: "Optional pagination cursor from the last returned run." } },
      },
    },
    handler: (input, client) => client.request("GET", "/api/v1/runner/task/automation-runs" + (input.before_run_id ? "?before_run_id=" + encodeURIComponent(input.before_run_id) : "")),
  },
  {
    definition: {
      name: "run_automation",
      description: "Start a supported custom automation on the current task with extra instructions for this run only. Does not change the saved automation or task column. Returns an accepted run_id, not a completed result. Use list_automation_runs to inspect progress. Use a new request_id for new work, and the same ID and arguments to retry a failed or timed-out call without duplicate work.",
      inputSchema: {
        type: "object",
        properties: {
          automation_id: { type: "string", description: "ID from list_automations with can_run=true." },
          instructions: { type: "string", maxLength: 16000, description: "Self-contained scope, feedback, decisions, and relevant artifact keys for this run." },
          request_id: { type: "string", maxLength: 128, description: "Unique identifier for this request. Reuse only for identical retries." },
        },
        required: ["automation_id", "instructions", "request_id"],
      },
    },
    handler: (input, client) => client.request("POST", "/api/v1/runner/task/automation-runs", input),
  },
];

module.exports = { tools };
