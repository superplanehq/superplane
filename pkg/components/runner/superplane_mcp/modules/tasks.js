"use strict";

const TASK_STATES = new Set(["draft", "open", "closed"]);
const CLOSE_RESULTS = new Set(["completed", "rejected", "failed"]);
const MAX_LIST_LIMIT = 100;
const MAX_STATE_VALUES = 3;
const MAX_TITLE_LENGTH = 256;
const MAX_DESCRIPTION_LENGTH = 20000;
const MAX_OWNER_PATHS = 10;

function exceedsCodePoints(value, max) {
  let count = 0;
  for (let index = 0; index < value.length; ) {
    count += 1;
    if (count > max) return true;
    const code = value.codePointAt(index);
    index += code > 0xffff ? 2 : 1;
  }
  return false;
}

function stateValues(raw) {
  if (raw == null || raw === "") return [];
  const values = Array.isArray(raw) ? raw : [raw];
  return values.map((value) => String(value || "").trim().toLowerCase()).filter(Boolean);
}

async function listTasks(input, client) {
  const states = stateValues(input && input.state);
  if (states.length > MAX_STATE_VALUES) throw new Error("state must be draft, open, or closed");
  const params = new URLSearchParams();
  for (const state of states) {
    if (!TASK_STATES.has(state)) throw new Error("state must be draft, open, or closed");
    params.append("state", state);
  }
  if (input && input.limit != null && input.limit !== "") {
    const limit = Number(input.limit);
    if (!Number.isInteger(limit) || limit < 1 || limit > MAX_LIST_LIMIT) {
      throw new Error("limit must be an integer from 1 to 100");
    }
    params.set("limit", String(limit));
  }
  const query = params.toString();
  const path = query ? `/api/v1/runner/tasks?${query}` : "/api/v1/runner/tasks";
  return client.request("GET", path);
}

async function createTask(input, client) {
  const title = String((input && input.title) || "").trim();
  if (!title) throw new Error("title is required");
  if (exceedsCodePoints(title, MAX_TITLE_LENGTH)) throw new Error("title must be at most 256 characters");
  const description = String((input && input.description) || "").trim();
  if (exceedsCodePoints(description, MAX_DESCRIPTION_LENGTH)) {
    throw new Error("description must be at most 20000 characters");
  }
  const origin = String((input && input.origin) || "").trim();
  return client.request("POST", "/api/v1/runner/tasks", origin ? { title, description, origin } : { title, description });
}

async function closeTask(input, client) {
  const result = String((input && input.result) || "").trim().toLowerCase();
  if (result && !CLOSE_RESULTS.has(result)) {
    throw new Error("result must be completed, rejected, or failed");
  }
  const body = result ? { result } : {};
  return client.request("POST", "/api/v1/runner/task/close", body);
}

async function moveTask(input, client) {
  const stage = input && input.stage;
  const next = input && input.next;
  const previous = input && input.previous;
  const task = input && input.task;
  const chosen = [stage, next, previous].filter((value) => value !== undefined).length;
  if (
    chosen !== 1 ||
    (stage !== undefined && (typeof stage !== "string" || !stage.trim())) ||
    (next !== undefined && next !== true) ||
    (previous !== undefined && previous !== true)
  ) {
    throw new Error("Pass exactly one of stage, next: true, or previous: true");
  }
  if (task !== undefined && (typeof task !== "string" || !task.trim())) throw new Error("task must be a task id or key");
  const body = stage !== undefined ? { stage: stage.trim() } : next ? { next: true } : { previous: true };
  if (task !== undefined) body.task = task.trim();
  return client.request("POST", "/api/v1/runner/task/move", body);
}

const MOVE_TASK = {
  definition: {
    name: "move_task",
    description:
      "Move an open task immediately to a stage on its recorded line. Pass exactly one of stage, next: true, or previous: true. stage is a stage key or name, for example Done, Backlog, or a custom stage name. next and previous follow the recorded stage order. get_task shows the current, next, and previous stage. A task run moves its own task: omit task. Unfinished source work is replaced. A run with no task, such as a webhook run, must pass task. It can move only a task that waits in the stage of this automation after the stage work passed. Destination work starts or queues under existing limits. Returns task identity, from_stage, stage, and state. Moving to the current stage changes nothing. Planning runs, tasks without a line, stale runs, and closed or archived tasks cannot move. A missing stage fails.",
    inputSchema: {
      type: "object",
      properties: {
        task: {
          type: "string",
          minLength: 1,
          description: "Task id, number, or key, for example SP-42. Required for a run with no task. Use get_task to find it.",
        },
        stage: { type: "string", minLength: 1, description: "Stage key or name on this task's recorded line, for example Done." },
        next: { type: "boolean", const: true, description: "Move to the next stage in recorded line order." },
        previous: { type: "boolean", const: true, description: "Move to the previous stage in recorded line order." },
      },
      oneOf: [
        { required: ["stage"], not: { anyOf: [{ required: ["next"] }, { required: ["previous"] }] } },
        { required: ["next"], not: { anyOf: [{ required: ["stage"] }, { required: ["previous"] }] } },
        { required: ["previous"], not: { anyOf: [{ required: ["stage"] }, { required: ["next"] }] } },
      ],
      additionalProperties: false,
    },
  },
  handler: moveTask,
};

async function attachTask(input, client) {
  const task = input && input.task;
  if (typeof task !== "string" || !task.trim()) throw new Error("task must be a task id or key");
  return client.request("POST", "/api/v1/runner/task/attach", { task: task.trim() });
}

const ATTACH_TASK = {
  definition: {
    name: "attach_task",
    description:
      "Attach this run to a task so the task timeline shows the run in the stage of this automation. Only a run with no task, such as a webhook run, can attach. The task must wait in the stage of this automation after the stage work passed. Attach before move_task. Attaching the same task again has no effect. Returns the task like get_task, with stage, next_stage, and previous_stage.",
    inputSchema: {
      type: "object",
      properties: {
        task: { type: "string", minLength: 1, description: "Task id, number, or key, for example SP-42. Use get_task to find it." },
      },
      required: ["task"],
      additionalProperties: false,
    },
  },
  handler: attachTask,
};

function ownerPaths(raw) {
  const values = Array.isArray(raw) ? raw : [];
  return values
    .map((value) => String(value || "").trim())
    .filter(Boolean)
    .slice(0, MAX_OWNER_PATHS);
}

async function suggestTaskOwner(input, client) {
  return client.request("POST", "/api/v1/runner/task/suggest-owners", {
    paths: ownerPaths(input && input.paths),
  });
}

async function assignTaskOwner(input, client) {
  const user = String((input && input.user) || "").trim();
  if (!user) throw new Error("user is required");
  const reason = String((input && input.reason) || "").trim();
  const body = { user };
  if (reason) body.reason = reason;
  if (input && input.only_if_unassigned === true) body.only_if_unassigned = true;
  return client.request("PUT", "/api/v1/runner/task/owner", body);
}

const ASSIGN_TASK_OWNER = {
  definition: {
    name: "assign_task_owner",
    description:
      "Set one person as the owner of this run's task. That person replaces all current owners, including manually assigned owners. Pass user as a user_id or github_login from list_members. Returns status assigned with the new owner, or kept with the current owners. A closed or archived task cannot change owners.",
    inputSchema: {
      type: "object",
      properties: {
        user: {
          type: "string",
          description: "user_id or github_login from list_members.",
        },
        reason: {
          type: "string",
          description:
            "Optional. One sentence that SuperPlane shows on the task, for example: You changed pkg/payments/charge.go 3 times this month. SuperPlane keeps the first 280 characters.",
        },
        only_if_unassigned: {
          type: "boolean",
          description:
            "Optional. When true, keep the current owners if the task already has one. The result status is kept. Use this for the default planning assignment.",
        },
      },
      required: ["user"],
    },
  },
  handler: assignTaskOwner,
};

const SUGGEST_TASK_OWNER = {
  definition: {
    name: "suggest_task_owner",
    description:
      "Rank the members who changed the repository paths of this task. Returns members with name, roles, GitHub login, and open_tasks, the current owners of the task, and code_owners: members ranked by their recent commits on the paths. Only members with a linked GitHub account can appear in code_owners.",
    inputSchema: {
      type: "object",
      properties: {
        paths: {
          type: "array",
          maxItems: MAX_OWNER_PATHS,
          items: { type: "string" },
          description:
            "Optional. Repository-relative files or directories, most specific first, for example pkg/payments or web_src/src/pages/checkout.tsx.",
        },
      },
    },
  },
  handler: suggestTaskOwner,
};

const LIST_TASKS = {
  definition: {
    name: "list_tasks",
    description:
      "List tasks in this workspace. Returns at most 100 tasks, newest update first. Pass state to keep draft, open, or closed tasks. Repeat state to combine them. Archived tasks stay hidden. There is no offset. Each task includes id, key, title, state, and url. url is the SuperPlane task link. If a task has a saved external issue link, origin contains its url and label. Use origin.url to identify the issue before commenting with your existing GitHub access. Tasks without a saved origin omit origin. Do not infer issue numbers from task numbers.",
    inputSchema: {
      type: "object",
      properties: {
        state: {
          description: "draft, open, or closed. Pass one value or a list.",
          anyOf: [
            { type: "string", enum: ["draft", "open", "closed"] },
            { type: "array", items: { type: "string", enum: ["draft", "open", "closed"] } },
          ],
        },
        limit: {
          type: "integer",
          minimum: 1,
          maximum: 100,
          description: "Maximum number of tasks to return. The default and the maximum are 100.",
        },
      },
    },
  },
  handler: listTasks,
};

function selectorText(value) {
  return value == null ? "" : String(value).trim();
}

async function getTask(input, client) {
  const task = selectorText(input && input.task);
  const pullRequest = selectorText(input && input.pull_request);
  const repository = selectorText(input && input.repository);
  const number = selectorText(input && input.number);
  const commit = selectorText(input && input.commit);
  const origin = selectorText(input && input.origin);
  const selectors = [task, pullRequest, number, commit, origin].filter(Boolean);
  if (selectors.length !== 1 || (repository && !number)) {
    throw new Error("Pass exactly one of task, pull_request, number with an optional repository, commit, or origin");
  }
  const params = new URLSearchParams();
  if (task) params.set("task", task);
  if (pullRequest) params.set("pull_request", pullRequest);
  if (number) {
    if (!/^[1-9][0-9]*$/.test(number)) throw new Error("number must be a positive integer");
    params.set("number", number);
    if (repository) params.set("repository", repository);
  }
  if (commit) params.set("commit", commit);
  if (origin) params.set("origin", origin);
  return client.request("GET", `/api/v1/runner/task/get?${params.toString()}`);
}

const GET_TASK = {
  definition: {
    name: "get_task",
    description:
      "Find one task in this workspace. Pass exactly one selector: task (id, number, or key such as SP-42), pull_request (the pull request URL), number with an optional repository (owner/name), commit (a commit SHA of a pull request of the task), or origin (the link passed to create_task, such as an alert URL). origin returns the newest task with that link and prefers a task that is not closed. Returns relationships with parent, children, blocked_by, and blocking. Each related task has its id, key, title, state, and result. Follow the parent for the shared goal and blocked_by links for prerequisite results. Also returns id, key, title, description, state, url, origin, stage (the current stage key and name), next_stage and previous_stage on the recorded line when the task is open, and pull_requests with repository, number, url, state, and head_sha. A selector that matches more than one task fails and lists the task keys. Pass repository, or use a more exact selector.",
    inputSchema: {
      type: "object",
      properties: {
        task: { type: "string", minLength: 1, description: "Task id, number, or key." },
        pull_request: { type: "string", minLength: 1, description: "Pull request URL." },
        repository: { type: "string", minLength: 1, description: "Repository as owner/name. Use it with number." },
        number: { type: "integer", minimum: 1, description: "Pull request number." },
        commit: { type: "string", minLength: 7, description: "Commit SHA." },
        origin: { type: "string", minLength: 1, description: "Origin link of the task, as passed to create_task." },
      },
      additionalProperties: false,
    },
  },
  handler: getTask,
};

const CREATE_TASK = {
  definition: {
    name: "create_task",
    description:
      "Create a draft task in this workspace. The task has no owner. Pass origin, the link of the source item such as an alert or issue, to find the task later with get_task. If a task that is not closed already has that origin, it is returned and no task is created. Returns id, key, title, state, url, origin, and created (false when the task already existed).",
    inputSchema: {
      type: "object",
      properties: {
        title: { type: "string", maxLength: 256, description: "Task title. At most 256 characters." },
        description: {
          type: "string",
          maxLength: 20000,
          description: "Task description. Optional. At most 20000 characters.",
        },
        origin: { type: "string", minLength: 1, description: "Optional http or https link of the source item." },
      },
      required: ["title"],
    },
  },
  handler: createTask,
};

const taskReference = { type: "string", minLength: 1, description: "Task id, number, or key, for example SP-42." };

const CREATE_SUBTASK = {
  definition: {
    name: "create_subtask",
    description:
      "Create one draft child of this run's task, or of a direct child specified by parent. Discuss a proposed breakdown before creating it. For an approved breakdown, use a stable key per child. Reusing the same key on the same parent returns the original task and created=false. To link an existing task, use update_task_relationship. Record execution order separately with blocked_by.",
    inputSchema: {
      type: "object",
      properties: {
        parent: taskReference,
        key: { type: "string", minLength: 1, maxLength: 128, description: "Stable identifier for this child in the approved proposal, for example status-api." },
        title: { type: "string", minLength: 1, maxLength: MAX_TITLE_LENGTH },
        description: { type: "string", maxLength: MAX_DESCRIPTION_LENGTH, description: "Scope and expected result for this child." },
      },
      required: ["key", "title"],
      additionalProperties: false,
    },
  },
  handler: (input, client) => client.request("POST", "/api/v1/runner/task/subtasks", input),
};

const UPDATE_TASK_RELATIONSHIP = {
  definition: {
    name: "update_task_relationship",
    description:
      "Add or remove a link between existing tasks in this workspace. task defaults to the current task and may also name one of its direct children. relationship describes related_task from task's perspective: child adds a subtask; parent links to its parent; blocked_by means task needs related_task's result; blocking means related_task needs task's result. Repeating the same edit is safe. get_task shows links on both ends. Linking does not start or move either task.",
    inputSchema: {
      type: "object",
      properties: {
        task: taskReference,
        related_task: taskReference,
        relationship: { type: "string", enum: ["parent", "child", "blocked_by", "blocking"] },
        remove: { type: "boolean", description: "Pass true to remove this specific link. Defaults to false." },
      },
      required: ["related_task", "relationship"],
      additionalProperties: false,
    },
  },
  handler: (input, client) => client.request("POST", "/api/v1/runner/task/relationships", input),
};

const CLOSE_TASK = {
  definition: {
    name: "close_task",
    description:
      "Close this run's task. On a planning run, this closes the session draft. result is completed, rejected, or failed. The default is completed. A draft task can be rejected. An open task can be completed, rejected, or failed. A closed or archived task cannot be closed again.",
    inputSchema: {
      type: "object",
      properties: {
        result: {
          type: "string",
          enum: ["completed", "rejected", "failed"],
          description: "How the task ended. The default is completed.",
        },
      },
    },
  },
  handler: closeTask,
};

module.exports = {
  tools: [ASSIGN_TASK_OWNER, SUGGEST_TASK_OWNER, LIST_TASKS, GET_TASK, CREATE_TASK, CREATE_SUBTASK, UPDATE_TASK_RELATIONSHIP, CLOSE_TASK, MOVE_TASK, ATTACH_TASK],
};
