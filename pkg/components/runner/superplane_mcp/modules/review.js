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
  // The CLI signal handler exits immediately, bypassing async finally blocks.
  const release = () => fs.rmdirSync(lock);
  process.once("exit", release);
  try {
    const { runStage } = await import("../../review/workflow.mjs");
    return await runStage(stage, { cleanup: () => removeLegacyScores(client) });
  } catch (error) {
    throw new SuperPlaneError("provider_error", error.message, { cause: error });
  } finally {
    process.off("exit", release);
    release();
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

function start(stage, dir, instructions) {
  return new Promise((resolve, reject) => {
    const fail = () => reject(new SuperPlaneError("unavailable", "The review runner is unavailable."));
    const endpoint = path.join(dir, "review.sock");
    if (!fs.existsSync(endpoint)) return fail();
    const request = require("node:http").request(
      {
        socketPath: fs.readFileSync(endpoint, "utf8"),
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
          if (response.statusCode === 400)
            return reject(new SuperPlaneError("invalid_input", "Pass this Prompt step's review instructions."));
          if (response.statusCode === 403)
            return reject(new SuperPlaneError("forbidden", "Enable code review for this automation."));
          if (response.statusCode === 409)
            return reject(new SuperPlaneError("conflict", "Another review stage is running."));
          if (response.statusCode === 422)
            return reject(new SuperPlaneError("invalid_input", "Run each review stage in a separate Prompt step."));
          if (response.statusCode !== 200) return fail();
          try {
            resolve(JSON.parse(body));
          } catch {
            fail();
          }
        });
      },
    );
    // Allow the host to finish its 60-second grant lookup and send the response.
    request.setTimeout(65_000, () => request.destroy());
    request.on("error", fail);
    request.end(instructions);
  });
}

async function inspect(dir, wait) {
  if (wait !== undefined && typeof wait !== "boolean") {
    throw new SuperPlaneError("invalid_input", "wait must be a boolean.");
  }
  // Bound each call so long reviews stay within the agent's MCP deadline.
  for (let i = 0; wait && i < 60; i++) {
    const current = status(dir);
    if (current.state !== "running") return current;
    await new Promise((resolve) => setTimeout(resolve, 500));
  }
  return status(dir);
}

function tool(stage, description, requireInstructions = false) {
  const properties =
    stage === "status"
      ? { wait: { type: "boolean", description: "Wait up to 30 seconds for completion." } }
      : {
          instructions: {
            type: "string",
            maxLength: 8192,
            description: "Copy the rules from this Prompt step verbatim.",
          },
        };
  return {
    definition: {
      name: grants[stage],
      description,
      inputSchema: {
        type: "object",
        properties,
        ...(requireInstructions ? { required: ["instructions"] } : {}),
        additionalProperties: false,
      },
    },
    async handler(input, client) {
      if (Object.keys(input).some((key) => !Object.hasOwn(properties, key))) {
        throw new SuperPlaneError("invalid_input", "Review tools use the current pull request.");
      }
      const dir = client.env.SUPERPLANE_TASK_DIR;
      if (stage === "status") {
        await authorize(stage, client);
        return inspect(dir, input.wait);
      }
      const { instructions } = input;
      if (
        (requireInstructions || instructions !== undefined) &&
        (typeof instructions !== "string" ||
          !instructions.trim() ||
          instructions.length > 8192 ||
          instructions.includes("\0"))
      ) {
        throw new SuperPlaneError("invalid_input", "Pass instructions as plain text up to 8192 characters.");
      }
      return start(stage, dir, instructions);
    },
  };
}

function reviewTools(requireInstructions) {
  return [
    tool(
      "collect",
      "Start collecting defects on this pull request. Poll get_review_status until completed.",
      requireInstructions,
    ),
    tool(
      "verify",
      "Verify the collected defects and prior fixes. Poll get_review_status until completed.",
      requireInstructions,
    ),
    tool("status", "Get the current task's review operation ID, stage, state, and counts."),
  ];
}

module.exports = {
  authorize,
  grants,
  run,
  tools: reviewTools(false),
  managedTools(stage) {
    const tools = reviewTools(true);
    if (stage !== "collect" && stage !== "verify") return tools;
    return tools.filter(({ definition }) => [grants[stage], grants.status].includes(definition.name));
  },
};
