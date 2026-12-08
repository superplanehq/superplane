"use strict";

const { createClient } = require("./client");
const { SuperPlaneError } = require("./errors");
const registry = require("./registry");

let handlesShutdown = false;

class SuperPlane {
  constructor() {
    const call = async (name, input = {}) => {
      try {
        const client = createClient();
        // A script reading an image does not mean an agent inspected it.
        client.recordInspection = false;
        if (!input || typeof input !== "object" || Array.isArray(input)) {
          throw new SuperPlaneError(
            "invalid_input",
            "Pass an object with the tool inputs.",
          );
        }
        if (name === "list_checks")
          input = {
            ...input,
            task: input.task ?? client.env.SUPERPLANE_TASK_ID,
          };
        if (name === "open_pull_request" && !handlesShutdown) {
          registry.stopOnExit();
          handlesShutdown = true;
        }
        return await registry.findTool(name).handler(input, client);
      } catch (error) {
        if (error instanceof SuperPlaneError) throw error;
        throw new SuperPlaneError("invalid_input", error.message, {
          cause: error,
        });
      }
    };

    const integrationCall = (provider, method, input) => {
      if (!input || typeof input !== "object" || Array.isArray(input)) {
        return Promise.reject(
          new SuperPlaneError(
            "invalid_input",
            "Pass an object with the action inputs.",
          ),
        );
      }
      return createClient().request(
        "POST",
        `/api/v1/runner/integrations/${provider}/actions/${method}`,
        input,
      );
    };
    this.github = {
      getIssue: (input) => integrationCall("github", "getIssue", input),
      createIssueComment: (input) =>
        integrationCall("github", "createIssueComment", input),
    };
    this.jira = {
      getIssue: (input) => integrationCall("jira", "getIssue", input),
      createIssue: (input) => integrationCall("jira", "createIssue", input),
    };

    this.members = { list: () => call("list_members") };
    this.tasks = {
      list: (input) => call("list_tasks", input),
      get: (input) => call("get_task", input),
      getCurrent: async () => {
        const task = process.env.SUPERPLANE_TASK_ID?.trim();
        return task ? call("get_task", { task }) : null;
      },
      create: (input) => call("create_task", input),
      importPullRequest: (input) => call("import_pull_request", input),
      close: (input) => call("close_task", input),
      move: (input) => call("move_task", input),
      attach: (input) => call("attach_task", input),
      suggestOwner: (input) => call("suggest_task_owner", input),
      assignOwner: (input) => call("assign_task_owner", input),
    };
    this.checks = {
      list: (input) => call("list_checks", input),
      add: (input) => call("add_checks", input),
      remove: (input) => call("remove_checks", input),
    };
    this.artifacts = {
      list: (input) => call("list_artifacts", input),
      get: (input) => call("get_artifact", input),
      add: (input) => call("add_artifact", input),
      remove: (input) => call("remove_artifact", input),
    };
    this.pullRequests = {
      list: () => call("list_pull_requests"),
      open: (input) => call("open_pull_request", input),
      listReviewCandidates: (input) =>
        call("list_pull_request_review_candidates", input),
      ensureReviewers: (input) => call("ensure_pull_request_reviewers", input),
      addComment: (input) => call("add_pull_request_comment", input),
      close: (input) => call("close_pull_request", input),
      merge: (input) => call("merge_pull_request", input),
    };
  }
}

const superplane = new SuperPlane();

module.exports = { superplane, SuperPlane, SuperPlaneError };
