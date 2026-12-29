"use strict";

const fs = require("node:fs");
const path = require("node:path");
const { removeChecks } = require("./checks");
const { SuperPlaneError } = require("../errors");

const grants = {
  collect: "start_review_collection",
  verify: "start_review_verification",
  status: "get_review_status",
  // Publication is CLI-only. It requires the same task reviewer grant.
  publish: "start_review_verification",
};

async function authorize(stage, client) {
  const catalog = await client.request("GET", "/api/v1/runner/tools");
  if (!catalog.tools?.includes(grants[stage])) {
    throw new SuperPlaneError("forbidden", "Enable code review for this automation.");
  }
}

function status(dir) {
  const file = path.join(dir, "review-status.json");
  return fs.existsSync(file) ? JSON.parse(fs.readFileSync(file, "utf8")) : { state: "idle", stage: "idle" };
}

// Bash and JavaScript steps wait for completion. Only Bash invokes publication.
async function run(stage, client) {
  await authorize(stage, client);
  const dir = client.env.SUPERPLANE_TASK_DIR;
  if (stage === "status") return status(dir);
  if (fs.existsSync(path.join(dir, "review.sock"))) {
    throw new SuperPlaneError("forbidden", "Use review tools in a Prompt step. Publish from a Bash step.");
  }
  // A second publisher could read the same open threads before the first posts.
  const lock = path.join(dir, "review.lock");
  try {
    fs.mkdirSync(lock, { mode: 0o700 });
  } catch (error) {
    if (error.code === "EEXIST") throw new SuperPlaneError("conflict", "A review stage is already running.");
    throw new SuperPlaneError("unavailable", "Cannot start the review.", { cause: error });
  }
  try {
    const { runStage } = await import("../../review/workflow.mjs");
    return await runStage(stage, { cleanup: () => removeLegacyScores(client) });
  } catch (error) {
    throw new SuperPlaneError("provider_error", error.message, { cause: error });
  } finally {
    fs.rmdirSync(lock);
  }
}

function removeLegacyScores(client) {
  const keys = [
    "code-review-confidence",
    "code-review-correctness",
    "code-review-security",
    "code-review-performance",
  ];
  return removeChecks({ keys }, client);
}

function start(stage, dir) {
  return new Promise((resolve, reject) => {
    const fail = () => reject(new SuperPlaneError("unavailable", "The review runner is unavailable."));
    const request = require("node:http").request(
      {
        socketPath: fs.readFileSync(path.join(dir, "review.sock"), "utf8"),
        path: "/" + stage,
        method: "POST",
        agent: false,
      },
      (response) => {
        let body = "";
        response.on("data", (chunk) => {
          body += chunk;
        });
        response.on("error", fail);
        response.on("end", () => {
          if (response.statusCode === 409)
            return reject(new SuperPlaneError("conflict", "Another review stage is running."));
          if (response.statusCode !== 200) return fail();
          try {
            resolve(JSON.parse(body));
          } catch {
            fail();
          }
        });
      },
    );
    request.setTimeout(5000, () => request.destroy());
    request.on("error", fail);
    request.end();
  });
}

function tool(stage, description) {
  return {
    definition: {
      name: grants[stage],
      description,
      inputSchema: { type: "object", properties: {}, additionalProperties: false },
    },
    async handler(input, client) {
      if (Object.keys(input).length)
        throw new SuperPlaneError("invalid_input", "Review tools use the current pull request.");
      await authorize(stage, client);
      const dir = client.env.SUPERPLANE_TASK_DIR;
      if (stage === "status") return status(dir);
      return start(stage, dir);
    },
  };
}

module.exports = {
  grants,
  run,
  tools: [
    tool("collect", "Start collecting defects on this pull request. Poll get_review_status until completed."),
    tool("verify", "Verify the collected defects and prior fixes. Poll get_review_status until completed."),
    tool("status", "Get the current task's review operation ID, stage, state, and counts."),
  ],
};
