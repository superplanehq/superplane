"use strict";

const fs = require("node:fs");
const path = require("node:path");

const { createClient } = require("./superplane_mcp/client");
const registry = require("./superplane_mcp/registry");
const integrations = require("./superplane_mcp/modules/integrations");

const labelFlags = ["name", "title", "key"];
const labelAlias = { name: "title" };

const review = require("./superplane_mcp/modules/review");
const COMMANDS = [
  ...Object.entries(review.grants).map(([stage, tool]) => ({
    words: ["task", "review", stage],
    usage: 'superplane task review ' + stage,
    flags: [],
    tool,
    reviewStage: stage,
    requiresGrant: true,
  })),
  {
    words: ["task", "members"],
    usage: "superplane task members",
    flags: [],
    tool: "list_members",
  },
  {
    words: ["task", "owner", "suggest"],
    usage: "superplane task owner suggest [--path PATH]",
    flags: ["path"],
    repeat: ["path"],
    alias: { path: "paths" },
    tool: "suggest_task_owner",
  },
  {
    words: ["task", "owner", "assign"],
    usage: "superplane task owner assign --user USER [--reason TEXT] [--only-if-unassigned]",
    flags: ["user", "reason", "only-if-unassigned"],
    boolean: ["only-if-unassigned"],
    alias: { "only-if-unassigned": "only_if_unassigned" },
    required: ["user"],
    tool: "assign_task_owner",
  },
  {
    words: ["task", "list"],
    usage: "superplane task list [--state STATE] [--limit N]",
    labelGrant: "list_task_labels",
    flags: ["state", "label", "limit"],
    repeat: ["state", "label"],
    alias: { label: "labels" },
    tool: "list_tasks",
  },
  {
    words: ["task", "label", "list"],
    requiresGrant: true,
    usage: "superplane task label list [--search TEXT] [--limit N] [--offset N]",
    flags: ["search", "limit", "offset"],
    tool: "list_task_labels",
  },
  {
    words: ["task", "label", "update"],
    requiresGrant: true,
    usage: "superplane task label update [--task TASK] [--add NAME] [--remove NAME]",
    flags: ["task", "add", "remove"],
    repeat: ["add", "remove"],
    tool: "update_task_labels",
  },
  {
    words: ["task", "get"],
    usage: "superplane task get (--task TASK | --pull-request URL | --number N [--repository OWNER/NAME] | --commit SHA | --origin URL)",
    flags: ["task", "pull-request", "number", "repository", "commit", "origin"],
    alias: { "pull-request": "pull_request" },
    tool: "get_task",
  },
  {
    words: ["task", "create"],
    usage: "superplane task create --title TITLE [--description TEXT] [--origin URL]",
    labelGrant: "update_task_labels",
    flags: ["title", "description", "origin", "label"],
    repeat: ["label"],
    alias: { label: "labels" },
    required: ["title"],
    tool: "create_task",
  },
  {
    words: ["task", "import-pull-request"],
    usage: "superplane task import-pull-request --pull-request URL --line LINE_ID [--owner-from-pr]",
    flags: ["pull-request", "line", "owner-from-pr"],
    boolean: ["owner-from-pr"],
    alias: { "pull-request": "pull_request_url", line: "line_id", "owner-from-pr": "owner_from_pr" },
    required: ["pull_request_url", "line_id"],
    tool: "import_pull_request",
  },
  {
    words: ["task", "close"],
    usage: "superplane task close [--task KEY] [--result completed|rejected|failed|archived]",
    flags: ["task", "result"],
    tool: "close_task",
  },
  {
    words: ["task", "plan"],
    usage: "superplane task plan [--file PATH] [--scores PATH] [--survey PATH]",
    flags: ["file", "scores", "survey"],
    tool: "propose_plan",
    prepare: planInput,
  },
  {
    words: ["task", "evidence", "unavailable"],
    usage: "superplane task evidence unavailable --reason TEXT --attempts PATH",
    flags: ["reason", "attempts"],
    required: ["reason", "attempts"],
    tool: "report_visual_evidence_unavailable",
    prepare: evidenceUnavailableInput,
  },
  {
    words: ["task", "artifact", "list"],
    usage: "superplane task artifact list [--type markdown|link|file]",
    flags: ["type"],
    tool: "list_artifacts",
  },
  {
    words: ["task", "artifact", "get"],
    usage: "superplane task artifact get (--id ID | --key KEY | --path PATH)",
    flags: ["id", "key", "path"],
    tool: "get_artifact",
    prepare: shellPaths,
  },
  {
    words: ["task", "artifact", "add-link"],
    usage: "superplane task artifact add-link --url URL [--name NAME] [--key KEY]",
    flags: ["url", ...labelFlags],
    alias: labelAlias,
    required: ["url"],
    tool: "add_artifact",
    prepare: (input) => ({ ...input, type: "link" }),
    line: (result) => result.url,
  },
  {
    words: ["task", "artifact", "add-markdown"],
    usage: "superplane task artifact add-markdown --file PATH [--name NAME] [--key KEY]",
    flags: ["file", ...labelFlags],
    alias: labelAlias,
    required: ["file"],
    tool: "add_artifact",
    prepare: markdownInput,
    line: (result) => result.title,
  },
  {
    words: ["task", "artifact", "add-file"],
    usage: "superplane task artifact add-file --file PATH [--poster PATH] [--name NAME] [--key KEY]",
    flags: ["file", "poster", ...labelFlags],
    alias: { file: "path", poster: "posterPath", ...labelAlias },
    required: ["path"],
    tool: "add_artifact",
    prepare: (input) => ({ ...shellPaths(input), type: "file" }),
    line: (result) => result.title,
  },
  {
    words: ["task", "artifact", "remove"],
    usage: "superplane task artifact remove [--name NAME] [--key KEY]",
    flags: ["name", "title", "key"],
    alias: { name: "title" },
    tool: "remove_artifact",
  },
  {
    words: ["task", "check", "report"],
    usage: "superplane task check report --check ID --score N --summary TEXT",
    flags: ["check", "score", "summary"],
    required: ["check", "score", "summary"],
    tool: "report_merge_check",
  },
  {
    words: ["task", "check", "list"],
    usage: "superplane task check list [--task TASK]",
    flags: ["task"],
    env: { task: "SUPERPLANE_TASK_ID" },
    required: ["task"],
    tool: "list_checks",
  },
  {
    words: ["task", "check", "add"],
    usage:
      "superplane task check add --key KEY --name NAME --score N --max-score N --level positive|caution|critical --reason TEXT",
    flags: ["key", "name", "score", "max-score", "level", "reason"],
    alias: { "max-score": "max_score" },
    required: ["key", "name", "score", "max_score", "level", "reason"],
    tool: "add_checks",
    prepare: (input) => ({ checks: [input] }),
  },
  {
    words: ["task", "check", "remove"],
    usage: "superplane task check remove --key KEY [--key KEY]",
    flags: ["key"],
    repeat: ["key"],
    alias: { key: "keys" },
    required: ["keys"],
    tool: "remove_checks",
  },
  {
    words: ["task", "pr", "open"],
    usage: "superplane task pr open --title TITLE [--body-file PATH] [--directory DIR] [--base BRANCH] [--draft]",
    flags: ["title", "body-file", "directory", "base", "draft"],
    boolean: ["draft"],
    alias: { "body-file": "bodyFile" },
    required: ["title"],
    tool: "open_pull_request",
    prepare: pullRequestInput,
    line: (result) => result.url,
  },
  {
    words: ["task", "pr", "list"],
    usage: "superplane task pr list",
    flags: [],
    tool: "list_pull_requests",
  },
  {
    words: ["task", "pr", "review-candidates"],
    usage: "superplane task pr review-candidates [--pull-request-id ID]",
    flags: ["pull-request-id"],
    alias: { "pull-request-id": "pull_request_id" },
    tool: "list_pull_request_review_candidates",
  },
  {
    words: ["task", "pr", "ensure-reviewers"],
    usage: "superplane task pr ensure-reviewers --reviewers-file PATH [--expected-head-sha SHA] [--pull-request-id ID]",
    flags: ["reviewers-file", "expected-head-sha", "pull-request-id"],
    alias: { "reviewers-file": "reviewersFile", "expected-head-sha": "expected_head_sha", "pull-request-id": "pull_request_id" },
    required: ["reviewersFile"],
    prepare: ({ reviewersFile, ...input }) => ({ ...input, reviewers: readJSON(reviewersFile) }),
    tool: "ensure_pull_request_reviewers",
  },
  {
    words: ["task", "pr", "comment"],
    usage: "superplane task pr comment --body-file PATH [--pull-request-id ID]",
    flags: ["body-file", "pull-request-id"],
    alias: { "body-file": "bodyFile", "pull-request-id": "pull_request_id" },
    required: ["bodyFile"],
    prepare: pullRequestInput,
    tool: "add_pull_request_comment",
  },
  {
    words: ["task", "pr", "close"],
    usage: "superplane task pr close [--pull-request-id ID]",
    flags: ["pull-request-id"],
    alias: { "pull-request-id": "pull_request_id" },
    tool: "close_pull_request",
  },
  {
    words: ["task", "pr", "merge"],
    usage: "superplane task pr merge --method merge|squash|rebase --expected-head-sha SHA [--pull-request-id ID]",
    flags: ["method", "expected-head-sha", "pull-request-id"],
    alias: { "expected-head-sha": "expected_head_sha", "pull-request-id": "pull_request_id" },
    required: ["method", "expected_head_sha"],
    tool: "merge_pull_request",
  },
  {
    words: ["task", "move"],
    usage: "superplane task move [--task TASK] (--stage STAGE | --next | --previous)",
    flags: ["task", "stage", "column", "next", "previous"],
    boolean: ["next", "previous"],
    alias: { column: "stage" },
    tool: "move_task",
  },
  {
    words: ["task", "attach"],
    usage: "superplane task attach --task TASK",
    flags: ["task"],
    required: ["task"],
    tool: "attach_task",
  },
];

function usage(grants = []) {
  const commands = COMMANDS.filter((command) => !command.requiresGrant || grants.includes(command.tool));
  return ["usage:", ...commands.map((command) => {
    const labelFlag = grants.includes(command.labelGrant) ? " [--label NAME]" : "";
    return `  ${command.usage}${labelFlag}`;
  }),
    "  superplane integrations list",
    "  superplane integrations describe PROVIDER.METHOD",
    "  superplane integrations call PROVIDER.METHOD [--json JSON | --file PATH|-]",
  ].join("\n");
}

function findCommand(args) {
  return COMMANDS.find((command) => command.words.every((word, index) => args[index] === word));
}

// env names the environment variable that fills a flag the caller omits.
function parseCommand(argv, env = {}) {
  const args = Array.isArray(argv) ? argv : [];
  const command = findCommand(args);
  if (!command) throw new Error(usage());

  const input = {};
  const repeat = new Set(command.repeat || []);
  const boolean = new Set(command.boolean || []);
  for (let index = command.words.length; index < args.length; index += 1) {
    const flag = args[index];
    const name = flag.startsWith("--") ? flag.slice(2) : "";
    if (!command.flags.includes(name)) throw new Error(`usage: ${command.usage}`);
    const stored = (command.alias && command.alias[name]) || name;
    if (boolean.has(name)) {
      input[stored] = true;
      continue;
    }
    const value = args[index + 1];
    if (!value || value.startsWith("--")) throw new Error(`usage: ${command.usage}`);
    if (repeat.has(name)) {
      const current = input[stored];
      input[stored] = current ? [...current, value] : [value];
    } else {
      input[stored] = value;
    }
    index += 1;
  }

  for (const [name, variable] of Object.entries(command.env || {})) {
    const value = String(env[variable] || "").trim();
    if (input[name] === undefined && value) input[name] = value;
  }

  for (const name of command.required || []) {
    const value = input[name];
    if (Array.isArray(value) ? value.length === 0 : !String(value || "").trim()) {
      throw new Error(`usage: ${command.usage}`);
    }
  }
  return { command, input };
}

function readText(file) {
  try {
    return fs.readFileSync(file, "utf8");
  } catch (_error) {
    throw new Error(`cannot read ${file}`);
  }
}

function readJSON(file) {
  let text;
  try {
    text = fs.readFileSync(file, "utf8");
  } catch (_error) {
    throw new Error(`cannot read ${file}`);
  }
  try {
    return JSON.parse(text);
  } catch (_error) {
    throw new Error(`${file} must be JSON`);
  }
}

// A shell path is relative to the current directory, not the task directory.
function shellPaths(input) {
  const resolved = { ...input };
  for (const name of ["path", "posterPath"]) {
    if (resolved[name]) resolved[name] = path.resolve(resolved[name]);
  }
  return resolved;
}

function planInput(input) {
  const body = {};
  if (input.file) body.spec = readText(input.file);
  if (input.scores) body.scores = readJSON(input.scores);
  if (input.survey) body.survey = readJSON(input.survey);
  if (!body.spec && !body.scores && !body.survey) {
    throw new Error("usage: superplane task plan [--file PATH] [--scores PATH] [--survey PATH]");
  }
  return body;
}

function evidenceUnavailableInput(input) {
  return { reason: input.reason, attempts: readJSON(input.attempts) };
}

// A shell directory is relative to the current directory.
function pullRequestInput(input) {
  const { bodyFile, ...rest } = input;
  const prepared = { ...rest };
  if (bodyFile) prepared.body = readText(bodyFile);
  if (prepared.directory) prepared.directory = path.resolve(prepared.directory);
  return prepared;
}

function markdownInput(input) {
  return { type: "markdown", body: readText(input.file), title: input.title, key: input.key };
}

function render(result) {
  if (result && Array.isArray(result.content) && result.structuredContent) return result.structuredContent;
  return result == null ? {} : result;
}

async function callTool(name, input, env, fetchImpl) {
  const tool = registry.findTool(name);
  if (!tool) throw new Error(`unknown tool: ${name}`);
  const client = createClient(env, fetchImpl);
  // A shell cannot return an image content block. Do not record an
  // inspection here. get_artifact records it when the model sees the image.
  if (name === "get_artifact") client.recordInspection = false;
  return tool.handler(input, client);
}

async function integrationCommand(argv, client) {
  const [group, operation, name, ...flags] = argv;
  if (group !== "integrations" || !["list", "describe", "call"].includes(operation)) throw new Error(usage());
  if (operation === "list" && name !== undefined) throw new Error(usage());
  if (operation !== "list" && !name) throw new Error(usage());
  if (operation === "describe" && flags.length) throw new Error(usage());
  let input = {};
  if (operation === "call" && flags.length) {
    if (flags.length !== 2 || !["--json", "--file"].includes(flags[0])) throw new Error(usage());
    input = flags[0] === "--json" ? JSON.parse(flags[1]) : readJSON(flags[1] === "-" ? 0 : flags[1]);
  }
  const actions = await integrations.available(client);
  if (operation === "list") return actions.map(({ name, description, readOnly }) => ({ name, description, readOnly }));
  const action = actions.find((action) => action.name === name);
  if (!action) throw new Error(`Action is unavailable for this run: ${name}`);
  if (operation === "describe") return action;
  return integrations.call(action, input, client);
}

async function main(argv, env = process.env, fetchImpl = fetch, stdout = process.stdout, stderr = process.stderr) {
  if (Array.isArray(argv) && ["task", "integrations"].includes(argv[0]) && ["help", "--help", "-h"].includes(argv[1])) {
    const grants = await createClient(env, fetchImpl, { request: 2000 })
      .request("GET", "/api/v1/runner/tools")
      .then((result) => Array.isArray(result.tools) ? result.tools : [])
      .catch(() => []);
    stdout.write(`${usage(grants)}\n`);
    return 0;
  }
  try {
    if (argv?.[0] === "integrations") {
      const result = await integrationCommand(argv, createClient(env, fetchImpl));
      stdout.write(`${JSON.stringify(result)}\n`);
      return 0;
    }
    const { command, input } = parseCommand(argv, env);
    if (!command.tool) {
      throw new Error(`superplane ${command.words.join(" ")} is not available yet`);
    }
    const toolInput = command.prepare ? command.prepare(input) : input;
    const result = command.reviewStage
      ? await review.run(command.reviewStage, createClient(env, fetchImpl))
      : await callTool(command.tool, toolInput, env, fetchImpl);
    const shown = command.line ? command.line(result) : JSON.stringify(render(result));
    stdout.write(`${String(shown ?? "").trim()}\n`);
  } catch (error) {
    stderr.write(`${error && error.message ? error.message : error}\n`);
    return 1;
  }
  return 0;
}

if (require.main === module) {
  registry.stopOnExit();
  main(process.argv.slice(2)).then((code) => process.exit(code));
}

module.exports = {
  main,
  parseCommand,
};
