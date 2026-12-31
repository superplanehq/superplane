// Execute the automation against fake GitHub and a local reviewer.
import assert from "node:assert/strict";
import child from "node:child_process";
import { syncBuiltinESMExports } from "node:module";
import fs from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const dir = process.argv[2];

const reviews = [],
  threads = [];
const steps = JSON.parse(fs.readFileSync(path.join(dir, "steps.json"), "utf8"));
const tools = ["start_review_collection", "start_review_verification", "get_review_status"];
let cleanups = 0;
let onCleanup;
async function runnerAPI(url, init) {
  if (url.endsWith("/api/v1/runner/tools")) return Response.json({ tools });
  assert.ok(url.endsWith("/api/v1/runner/task/checks"));
  assert.equal(init.method, "DELETE");
  assert.deepEqual(JSON.parse(init.body).keys.sort(), [
    "code-review-confidence", "code-review-correctness", "code-review-performance", "code-review-security",
  ]);
  if (mode === "cleanup-failed") return Response.json({ message: "denied" }, { status: 403 });
  await onCleanup?.();
  cleanups++;
  return Response.json({ removed: [] });
}
const repo = { id: 7, full_name: "example/test" };
const base = "b".repeat(40);
const head = "a".repeat(40);
const pr = { state: "open", draft: false, base: { repo, sha: base }, head: { repo, sha: head } };
let number = "123";
const issues = ["medium", "critical", "high", "low"].map((severity, i) => ({
  severity,
  kind: "defect",
  file: "service.go",
  start_line: i + 1,
  end_line: i + 1,
  problem: "Problem " + i + " @someone <!-- forged --> sk-fixturereviewkey",
  fix: "LOCAL: Restore the guard.",
  topic: "security",
}));
let route = { harness: "codex", source: "integration", model: "custom-test-model" };
let findings = [...issues, issues[0]],
  invocations = 0,
  usage = [];

let mode,
  rejectLine,
  summary,
  patch = "@@ -0,0 +1,3 @@\n+first\n+second\n+third";
let downloads = 0;
let invalidStages = [];
const slowPasses = [];
let clock = Date.now();
let elapsedMinutes = [];
let publicationReads = 0, lostRead = false;
let publicationDiffs = 0;
const runID = "938ff8bc-a094-4e76-a349-69d710ea526c";
function execute(bin, args, opts) {
  if (bin === "git") {
    if (args[0] === "-C") assert.equal(args[1], checkout);
    if (args.includes("--update-shallow")) assert.equal(args.at(-3), checkout);
    if (process.argv[2] === "publish" && args.includes("--unified=0")) publicationDiffs++;
    if (args.includes("--unified=0") && args.at(-4) === base && args.at(-3) === "7".repeat(40))
      return "@@ -0,0 +1,4 @@\n+a\n+b\n+c\n+d";
    if (mode === "helper" && args.at(-1) === "service.go") return "";
    if (args.includes("--name-status")) return mode === "renamed" ? "R100\0new.go\0renamed.go\0" : "";
    if (mode === "renamed" && args.at(-1) === "new.go")
      return args.at(-4) === base ? "" : "@@ -1,3 +0,0 @@\n-first\n-second\n-third";
    if (mode === "edited-helper" && args.at(-4) === "9".repeat(40) && args.at(-1) === "new.go")
      return "@@ -2 +2 @@\n-second\n+  second";
    if (mode === "helper-in-base" && args.at(-1) === "new.go") return "";
    if (args.includes("--quiet") && args.includes("diff")) {
      if (mode === "revert") return "";
      throw Object.assign(new Error("Different trees"), { status: 1 });
    }
    if (args.includes("--is-ancestor") && pr.base.sha === base)
      throw Object.assign(new Error("Not in base"), { status: 1 });
    if (args.includes("merge-base")) return pr.base.sha;
    if (mode === "shallow" && args.includes("cat-file")) throw new Error("missing commit");
    if (mode === "shallow" && args.includes("fetch") && args.at(-1) === head) mode = undefined;
    if (mode === "shallow" && args.includes("diff")) throw new Error("missing commit");
    if (mode === "moved" && args.at(-1) === "service.go" && args.at(-3) === pr.head.sha) return "";
    if (args.includes("--unified=0")) return patch;
    if (args.includes("diff")) return "service.go\0";
    if (args.includes("rev-parse")) return pr.head.sha;
    if (mode === "config" && args.includes("ls-tree")) return ".roborev.toml";
    return "";
  }
  if (bin === "sh" && args.at(-1) === "claude") {
    const stub = path.join(dir, "claude");
    fs.writeFileSync(
      stub,
      "#!" + process.execPath + "\nconsole.log(JSON.stringify(process.argv.slice(2)));",
      { mode: 0o700 },
    );
    return stub;
  }
  if (bin === "sh") return "/usr/local/bin/" + args.at(-1);
  if (bin === "curl") {
    downloads++;
    assert.ok(args.at(-1).startsWith("https://github.com/kenn-io/roborev/releases/download/v0.79.0/"));
    fs.writeFileSync(args[args.indexOf("--output") + 1], "verified fixture");
    return "";
  }
  if (bin === "sha256sum") {
    assert.match(opts.input, /^[0-9a-f]{64}  .*roborev\.tar\.gz\n$/);
    if (mode === "checksum") throw new Error("invalid downloaded archive");
    return "";
  }
  if (bin === "tar") return "";
  if (bin === "timeout") {
    invocations++;
    if (process.env.SUPERPLANE_REVIEW_JOB_DIR) assert.equal(args.shift(), "--foreground");
    assert.equal(args[0], "--kill-after=10s");
    if (mode === "edited-policy") {
      const config = fs.readFileSync(path.join(opts.env.ROBOREV_DATA_DIR, "config.toml"), "utf8");
      const rule = process.argv[2] === "collect" ? "Check retry limits." : "Verify the retry count.";
      assert.ok(config.includes(rule), "Each RoboRev pass must use its edited prompt.");
    }
    if (mode === "empty-policy") {
      const config = fs.readFileSync(path.join(opts.env.ROBOREV_DATA_DIR, "config.toml"), "utf8");
      assert.doesNotMatch(config, /Report only proven defects|Keep only proven regressions/);
    }
    if (mode === "slow") {
      slowPasses.push(args[1]);
      clock += elapsedMinutes.shift() * 60_000;
    } else {
      assert.equal(args[1], route.harness === "openrouter" ? "40m" : "10m");
    }
    const flag = (name) => args[args.indexOf(name) + 1];
    assert.equal(
      flag("--agent"),
      { codex: "codex", "claude-code": "claude-code", openrouter: "opencode" }[route.harness],
    );
    assert.equal(flag("--model"), route.harness === "openrouter" ? "openrouter/" + route.model : route.model);
    assert.equal(flag("--reasoning"), "high");
    const levels = { P0: "critical", P1: "high", P2: "medium", P3: "low", medium: "medium", low: "low" };
    assert.equal(flag("--min-severity"), levels[process.env.REVIEW_MIN_SEVERITY ?? "P2"]);
    for (const key of ["GH_TOKEN", "GITHUB_TOKEN", "SUPERPLANE_RUNNER_TOKEN"])
      assert.equal(opts.env[key], undefined);
    if (route.harness === "codex") assert.equal(opts.env.CODEX_API_KEY, "sk-fixturereviewkey");

    if (route.harness === "claude-code") {
      const wrapper = path.join(opts.env.PATH.split(":")[0], "claude");
      const result = child.spawnSync(
        process.execPath,
        [
          wrapper,
          "--allowedTools",
          "Read,Glob,Grep",
          "--tools",
          "Read,Glob,Grep",
          "--disallowedTools",
          "mcp__*",
        ],
        { encoding: "utf8" },
      );
      assert.equal(result.status, 0, result.stderr);
      const argv = JSON.parse(result.stdout);
      assert.equal(argv[argv.indexOf("--tools") + 1], "");
      assert.ok(!argv.includes("Read,Glob,Grep"));
    }
    if (mode === "advance") pr.head.sha = "d".repeat(40);
    if (mode === "malformed") return "No result";
    if (mode === "timeout") {
      const stdout = JSON.stringify({ type: "step_finish", part: { type: "step-finish" } });
      throw Object.assign(new Error("provider diagnostic"), { code: 124, stdout });
    }
    let response = summary ?? "Checked";
    if (process.argv[2] === "collect") response = "Checked";
    if (Array.isArray(response)) response = response.shift();
    const doc = {
      schema_version: 4,
      summary: mode === "no-summary" ? undefined : response,
      verdict: findings.length ? "fail" : "pass",
      findings,
    };
    if (route.harness === "claude-code")
      return JSON.stringify({
        type: "result",
        structured_output: doc,
        usage: { input_tokens: 20, output_tokens: 8 },
      });
    if (route.harness === "openrouter") {
      let text = JSON.stringify(doc);
      if (mode === "preamble")
        text = process.argv[2] === "collect"
          ? 'The caller receives {"status":404}. Using "schema_version" 4.\n```json\n' + text + "\n```"
          : "The caller receives {}.\n" + text;
      if (invalidStages[0] === process.argv[2]) {
        invalidStages.shift();
        text = text.slice(0, -1);
      }
      if (mode === "two-reports") text += "\n```json\n" + text + "\n```";
      return JSON.stringify({ type: "text", part: { type: "text", text } });
    }
    return [
      { type: "item.completed", item: { type: "agent_message", text: JSON.stringify(doc) } },
      {
        type: "turn.completed",
        usage: { input_tokens: 20, cached_input_tokens: 5, output_tokens: 8, reasoning_output_tokens: 3 },
      },
    ]
      .map(JSON.stringify)
      .join("\n");
  }
  assert.equal(bin, "gh");
  const body = opts.input && JSON.parse(opts.input);
  if (body?.query?.includes("node(id:")) {
    return JSON.stringify({ data: { node: threads.find((t) => t.id === body.variables.id) } });
  }
  if (body?.query?.includes("updatePullRequestReviewComment")) {
    if (mode === "edit-failed") throw new Error("Comment edit failed");
    const root = threads.flatMap((t) => t.comments.nodes).find((c) => c.id === body.variables.id);
    root.body = body.variables.body;
    return JSON.stringify({ data: { updatePullRequestReviewComment: { pullRequestReviewComment: root } } });
  }
  if (body?.query?.includes("unresolveReviewThread")) {
    const thread = threads.find((t) => t.id === body.variables.id);
    assert.ok(thread.isResolved && thread.resolvedBy.login === "bot[bot]");
    thread.isResolved = false;
    return JSON.stringify({ data: { unresolveReviewThread: { thread } } });
  }
  if (body?.query?.includes("resolveReviewThread")) {
    const thread = threads.find((t) => t.id === body.variables.id);
    assert.ok(thread && !thread.isResolved);
    if (mode === "revoked") throw new Error("Forbidden");
    thread.isResolved = true;
    thread.resolvedBy = { login: "bot[bot]" };
    thread.viewerCanUnresolve = false;
    return JSON.stringify({ data: { resolveReviewThread: { thread } } });
  }
  if (args.some((arg) => arg.includes("/check-runs"))) {
    const id = mode === "superseded" ? "other" : runID;
    const check = {
      status: "in_progress",
      head_sha: pr.head.sha,
      name: "SuperPlane / Code review",
      details_url: "https://example.com/automations/app/runs/" + id,
    };
    if (mode === "retry" || mode === "finished") {
      check.status = "completed";
      check.conclusion = "failure";
      check.output = { title: mode === "retry" ? "SuperPlane is reviewing this commit." : "Code review incomplete." };
    }
    return JSON.stringify([{ check_runs: [check] }]);
  }
  if (args.includes("graphql")) {
    if (process.argv[2] === "publish") publicationReads++;
    if (mode === "lost" && reviews.length && !lostRead) {
      lostRead = true;
      throw new Error("GitHub could not confirm the accepted comments");
    }
    return JSON.stringify([{ data: { repository: { pullRequest: { reviewThreads: { nodes: threads } } } } }]);
  }
  if (!body) return JSON.stringify(pr);
  assert.ok(args[3].endsWith("/reviews"));
  assert.equal(body.event, "COMMENT");
  assert.equal(body.commit_id, pr.head.sha);
  assert.equal(body.body, undefined);
  assert.ok(body.comments.length);
  if (body.comments.some((c) => c.line === rejectLine))
    throw Object.assign(new Error("position"), { stderr: "HTTP 422" });
  reviews.push(body);
  for (const c of body.comments) {
    threads.push({
      id: "thread-" + threads.length,
      viewerCanResolve: true,
      isResolved: false,
      comments: {
        totalCount: 1,
        nodes: [
          {
            ...c,
            id: "root-" + threads.length,
            viewerCanUpdate: true,
            viewerDidAuthor: true,
            author: { login: "bot" },
            originalCommit: { oid: pr.head.sha },
            originalLine: c.line,
          },
        ],
      },
    });
  }
  if (mode === "lost") throw new Error("Lost response");
  return "{}";
}
const read = fs.readFileSync;

const execFile = child.execFile;
child.execFile = (bin, args, opts, callback) => {
  if (mode === "held-pipes") {
    // Simulate timeout exiting while a descendant holds both output pipes.
    return execFile("sh", ["-c", "sleep 5 & exit 124"], { ...opts, cwd: dir }, callback);
  }
  try {
    callback(null, execute(bin, args, opts), "");
  } catch (error) {
    callback(error, error.stdout, error.stderr);
  }
  return new child.ChildProcess();
};
child.execFileSync = execute;
syncBuiltinESMExports();
const work = dir;
const workspace = fs.mkdtempSync(path.join(dir, "workspace-"));
const checkout = path.join(fs.realpathSync(workspace), "repo");
fs.mkdirSync(checkout);
fs.writeFileSync(path.join(dir, "task_cwd"), workspace + "\n");
const result = path.join(dir, "result.json");
process.env.SUPERPLANE_RESULT_FILE = result;
Object.assign(process.env, {
  SUPERPLANE_BASE_URL: "https://example.test",
  SUPERPLANE_RUNNER_TOKEN: "fixture-token",
  REPO: repo.full_name,
  REVIEW_RUN_ID: runID,
  PR_NUMBER: number,
  SUPERPLANE_TASK_DIR: work,
  GITHUB_TOKEN: "ghp-fixture",
  OPENAI_API_KEY: "sk-fixturereviewkey",
  OPENROUTER_API_KEY: "sk-openrouter-fixture",
});
fs.writeFileSync(path.join(work, "reviewer.json"), JSON.stringify(route));
globalThis.recordUsage = (value) => usage.push(value);
fs.writeFileSync(
  path.join(work, "llm_usage.js"),
  "exports.accumulate = (_, value) => globalThis.recordUsage(value);",
);
fs.writeFileSync(
  path.join(work, "run.js"),
  `
exports.codexExecEnv = (env = process.env) => ({...env, CODEX_API_KEY: env.OPENAI_API_KEY});
exports.claudeChildEnv = (_, env) => ({...env, ANTHROPIC_API_KEY: "fixture"});
exports.openCodeVersion = () => 2;
exports.validateOpenCodeConfig = () => {};
exports.openCodeProcessEnv = (_, env) => env;
exports.buildOpenCodeConfig = () => ({});
exports.openRouterModelId = model => "openrouter/" + model;
exports.reportSubscriptionUsage = async () => {};
exports.readSessionUsage = () => ({ input_tokens: 20, output_tokens: 8 });
exports.ensureOpenCodeModelCatalog = (_, model, env) => {
  globalThis.catalogEnv = env;
  return "bundled";
};
`,
);
fs.writeFileSync(
  path.join(work, "activity_stream.js"),
  "exports.redactSensitiveText = s => s.replaceAll('sk-fixturereviewkey', '[REDACTED]');",
);

const { main } = await import(pathToFileURL(path.join(dir, "task_cli.js")));
async function command(args) {
  let error = "", output = "";
  // Capture the actual stream, including diagnostics printed by nested tools.
  const write = process.stdout.write;
  let code;
  try {
    process.stdout.write = (chunk) => { output += chunk; return true; };
    code = await main(args, process.env, runnerAPI, process.stdout, { write: s => error += s });
  } finally {
    process.stdout.write = write;
  }
  if (code !== 0) throw new Error(error);
  return JSON.parse(output);
}
async function review() {
  fs.writeFileSync(path.join(dir, "reviewer.json"), JSON.stringify(route));
  fs.writeFileSync(result, '{"usage":1}');
  // Simulate the Prompt host's environment. Use the CLI to run the same
  // stages in-process with the GitHub and RoboRev fixtures.
  process.env.REVIEW_INSTRUCTIONS = steps[0].prompt.split("\n\n")[0];
  process.env.REVIEW_VERIFICATION_INSTRUCTIONS = steps[1].prompt.split("\n\n")[0];
  process.argv[2] = "collect";
  await command(["task", "review", "collect"]);
  process.argv[2] = "decide";
  await command(["task", "review", "verify"]);
  process.argv[2] = "publish";
  const [bin, ...args] = steps[2].bash.split(/\s+/);
  assert.equal(bin, "superplane");
  await command(args);
  const report = JSON.parse(read(result, "utf8"));
  assert.equal(report.usage, 1);
  return report.codeReview;
}

await assert.rejects(command(["task", "review", "publish"]), /verify/i);
assert.equal(cleanups, 0);
pr.draft = true;
await assert.rejects(review(), /revision changed/);
pr.draft = false;
for (mode of ["checksum", "malformed", "timeout", "config", "advance"]) {
  await assert.rejects(review(), /checksum|structured review|timed out|Repository RoboRev|revision changed/);
}
pr.head.sha = head;
mode = undefined;
findings = [
  issues[3],
  { ...issues[0], kind: "improvement" },
  { ...issues[1], nit: true },
  { ...issues[2], unlikely: true },
];
assert.deepEqual(await review(), { head, target: base, p0: 0, p1: 0, p2: 0, p3: 0, unplaced: 0, newFindings: false });
assert.equal(reviews.length, 0);
assert.equal(cleanups, 1);
assert.equal(publicationReads, 1, "A clean publication reads the latest threads once.");
mode = "no-summary";
findings = [];
await assert.rejects(review(), /incomplete/);
route.harness = "openrouter";
mode = "preamble";
findings = [{ ...issues[2], start_line: 20, problem: "The ``` block hides the removed route." }];
summary = "C1|KEEP|Removed route|The caller still uses the route.";
assert.equal((await review()).unplaced, 1);
invalidStages = ["collect", "decide"];
const beforeRetry = invocations;
assert.equal((await review()).unplaced, 1);
assert.equal(invocations - beforeRetry, 4, "Retry only the pass that returned malformed JSON.");
mode = undefined;
const beforeMissingSummary = invocations;
summary = [undefined, summary];
assert.equal((await review()).unplaced, 1);
assert.equal(invocations - beforeMissingSummary, 3, "Retry verification once when its summary is missing.");
mode = "two-reports";
const beforeConflict = invocations;
await assert.rejects(review(), /RoboRev returned invalid review JSON/);
assert.equal(invocations - beforeConflict, 2);
await assert.rejects(command(["task", "review", "publish"]), /verify/i);
mode = "timeout";
await assert.rejects(review(), /timed out after 40 minutes using opencode/);
mode = "slow";
findings = [issues[0]];
summary = ["C1|KEEP|No problem", "C1|DROP"];
const now = Date.now;
Date.now = () => clock;
try {
  elapsedMinutes = [39, 4, 1];
  await review();
  assert.deepEqual(slowPasses, ["40m", "360s", "120s"], "Verification and retry share the remaining time.");
  slowPasses.length = 0;
  elapsedMinutes = [39, 6];
  summary = [undefined, "C1|DROP"];
  await assert.rejects(review(), /ran out of review time/);
  assert.deepEqual(slowPasses, ["40m", "360s"], "A missing summary cannot extend the review deadline.");
} finally {
  Date.now = now;
}
route.harness = "codex";
mode = undefined;
assert.equal(reviews.length, 0);
const beforeMalformed = invocations;
summary = "C2|KEEP|Unknown|Invalid.";
await assert.rejects(review(), /unexpected decisions/);
assert.equal(invocations - beforeMalformed, 3, "Collect once and retry invalid decisions only once.");
assert.equal(reviews.length, 0);
mode = "superseded";
summary = "C1|KEEP|Regression|Failure.";
await assert.rejects(review(), /no active check/);
assert.equal(reviews.length, 0);
findings = [...issues, issues[0]];
summary = [
  "Checked all defects.",
  "C1|KEEP|Critical|Fails for a || b.\nC2|KEEP|High|" + issues[0].problem + "\nC3|DROP",
];
mode = "lost";
downloads = 0;
fs.rmSync(path.join(dir, "roborev.tar.gz"), { force: true });
await assert.rejects(review(), /incomplete/);
assert.equal(lostRead, true);
const recovered = await command(["task", "review", "publish"]);
assert.deepEqual(recovered.codeReview, { head, target: base, p0: 1, p1: 1, p2: 0, p3: 0, unplaced: 0, newFindings: true });
assert.equal(reviews.length, 1);
assert.equal(downloads, 1, "collection, verification and retry share one verified download");
assert.deepEqual(
  reviews[0].comments.map((c) => c.line),
  [2, 3],
);
assert.match(reviews[0].comments[1].body, /P1\.svg" alt="P1" .*align="absmiddle">&nbsp; \*\*High\*\*/);
assert.doesNotMatch(reviews[0].comments[1].body, /@someone|forged -->|sk-fixture|LOCAL:|batch=/);
mode = undefined;
findings = [issues[1], issues[2]];
const callsBeforeRetry = invocations;
const firstRoot = threads[0].comments.nodes[0];
const beforeMove = firstRoot.body;
const file = Buffer.from("service.go").toString("hex");
firstRoot.body += `\n<!-- superplane-reviewer:v1 anchor=added:${head}:2:${file} -->`;
publicationDiffs = 0;
const repeat = await review();
assert.equal(publicationDiffs, 1, "Moved and original findings in one file share the same PR diff.");
firstRoot.body = beforeMove;
assert.equal(invocations, callsBeforeRetry + 1);
assert.equal(repeat.p0 + repeat.p1, 2);
assert.equal(repeat.newFindings, false);
findings = [{ ...issues[2], severity: "critical" }];
const upgraded = await review();
assert.equal(upgraded.p0, 2, "A retry can change priority without opening a duplicate thread.");
assert.equal(upgraded.p1, 0);
findings = [issues[2]];
assert.equal((await review()).p1, 1);
findings = [];
assert.equal((await review()).p1, 1, "A missed scan preserves the downgrade.");
assert.equal(reviews.length, 1);
// A saved thread from before badges uses a different finding ID.
const oldRoot = threads[0].comments.nodes[0];
const originalBody = oldRoot.body;
oldRoot.body =
  originalBody.split("\n")[0].replace(/roborev-[a-f0-9]{24}/, "roborev-" + "0".repeat(24)) +
  "\n\n**RoboRev · P0**\n\nFails for a \\|\\| b.";
findings = [{ ...issues[1], problem: "Fails for a || b." }];
summary = "C1|KEEP|A new title|Rephrased explanation.";
assert.equal((await review()).p0, 1);
assert.equal(reviews.length, 1);
oldRoot.body = originalBody;
// New wording in collection cannot duplicate a verified comment.
findings = [{ ...issues[1], problem: "Rephrased failure" }];
summary = "C1|KEEP|Critical|Fails for a || b.";
assert.equal((await review()).p0, 1);
assert.equal(reviews.length, 1);
summary = "C1|SAME|R1";
assert.equal((await review()).p0, 1);
assert.equal(reviews.length, 1);
pr.base.sha = "f".repeat(40);
patch = "@@ -0,0 +1 @@\n+first";
findings = [];
assert.equal((await review()).p0, 0, "A retargeted PR no longer introduces the problem.");
pr.head.sha = "d".repeat(40);
summary = "R1|OPEN\nR2|OPEN";
assert.equal((await review()).p0, 0, "A retarget also excludes previous commits already in the base.");
pr.base.sha = base;
assert.equal(
  (await review()).p0,
  0,
  "A cherry-pick can put the original line in the base without its commit.",
);
pr.head.sha = head;
patch = "@@ -0,0 +1,3 @@\n+first\n+second\n+third";
threads[1].isResolved = true;
threads[1].resolvedBy = { login: "human" };
findings = [issues[0]];
summary = "C1|SAME|R2";
assert.equal((await review()).p1, 0);
assert.equal(reviews.length, 1);

pr.head.sha = "c".repeat(40);
findings = [];
mode = "moved";
summary = "R1|OPEN";
assert.equal((await review()).p0, 1, "An open defect must survive a file move even if collection misses it.");
assert.equal(reviews.length, 1);
mode = undefined;
summary = "R1|FIXED|L1|Restores the guard.";
patch = "";
await assert.rejects(review(), /could not verify/);
patch = "@@ -1 +1 @@\n-old()\n+guard()";
const original = firstRoot.body;
threads[0].comments.totalCount = 3; // Finding, fix request, and agent reply.
mode = "edit-failed";
await assert.rejects(review(), /Review incomplete/);
assert.equal(threads[0].isResolved, true, "GitHub accepted the resolution before the marker edit failed.");
mode = undefined;
await command(["task", "review", "publish"]);
assert.match(firstRoot.body, /superplane-reviewer:v1 resolved -->/, "Retry the missing marker after resolution.");
threads[0].isResolved = false;
threads[0].resolvedBy = null;
assert.equal((await review()).p0, 0, "A manual reopen does not invalidate the fix.");
assert.equal(threads[0].isResolved, false, "Respect a manual reopen on retry.");
patch = "";
assert.equal((await review()).p0, 0, "A verified fix stays cleared without the old diff.");
pr.head.sha = "d".repeat(40);
patch = "@@ -0,0 +1,3 @@\n+first\n+second\n+third";
findings = [issues[1]];
summary = "C1|KEEP|Critical|Fails for a || b.\nR1|RETURNED|L2|Restored.";
assert.equal((await review()).p0, 1, "A revert makes the existing discussion active again.");
assert.equal(reviews.length, 1);
assert.equal(firstRoot.body.replace(/\n<!-- superplane-reviewer:v1 .*? -->/g, ""), original);
pr.head.sha = "e".repeat(40);
findings = [];
summary = "R1|FIXED|L1|Restores the guard.";
assert.equal((await review()).p0, 0);
assert.equal(threads[0].isResolved, false, "A later fix must respect the manual reopen.");
firstRoot.body = original;
threads[0].viewerCanResolve = false;
patch = "@@ -1 +0,0 @@\n-" + "x".repeat(600);
assert.equal((await review()).p0, 0);
assert.equal(threads[0].isResolved, true, "An app can resolve its own finding on a human PR despite viewerCanResolve.");
threads[0].isResolved = false;
threads[0].resolvedBy = null;
// Older runs only recorded verification when viewerCanResolve was false.
firstRoot.body = original + "\n<!-- superplane-reviewer:v1 verified=" + pr.head.sha + " -->";
await review();
assert.equal(threads[0].isResolved, true, "Resolve a previous verification on retry of the same commit.");
threads[0].isResolved = false;
threads[0].resolvedBy = null;
firstRoot.body = original + "\n<!-- superplane-reviewer:v1 verified=" + pr.head.sha + " -->";
pr.head.sha = "d".repeat(40);
summary = "R1|CLEAR";
await review();
assert.equal(threads[0].isResolved, true, "Resolve an older verification after confirming the fix on a new head.");
summary = "R1|FIXED|L1|Restores the guard.";
firstRoot.body = original;
threads[0].isResolved = false;
threads[0].resolvedBy = null;
pr.head.sha = "c".repeat(40);
mode = "revoked";
await assert.rejects(review(), /incomplete/);
mode = "shallow";
assert.equal((await review()).p0, 0);
assert.equal(mode, undefined);
assert.equal(threads[0].isResolved, true);
pr.head.sha = head;
patch = "@@ -0,0 +1,3 @@\n+first\n+second\n+third";
assert.equal(
  (await review()).p0,
  1,
  "Restoring the defective commit reopens the bot thread even when collection misses it.",
);
assert.equal(threads[0].isResolved, false);
assert.equal(threads[1].isResolved, true);
pr.head.sha = "c".repeat(40);
assert.equal((await review()).p0, 0);
assert.equal(threads[0].isResolved, true, "A reviewer reopen allows the next verified fix to resolve.");
pr.head.sha = "d".repeat(40);
mode = "revert";
assert.equal((await review()).p0, 1, "Reverting the fix can restore the same tree under a new commit.");
// A separate change can prevent an exact tree match.
threads[0].isResolved = true;
mode = undefined;
summary = "R1|CLEAR";
assert.equal((await review()).p0, 0, "Leave a verified fix alone on an unrelated push.");
assert.match(firstRoot.body, /superplane-reviewer:v1 resolved -->/, "A later review repairs a missing marker.");
pr.head.sha = "5".repeat(40);
summary = "R1|RETURNED|L99|No matching addition.";
await assert.rejects(review(), /could not verify/);
assert.equal(threads[0].isResolved, true);
summary = "R1|RETURNED|L2|The old failure is reachable again.";
mode = "superseded";
await assert.rejects(review(), /no active check/);
assert.equal(threads[0].isResolved, true);
mode = "finished";
await assert.rejects(review(), /no active check/);
assert.equal(threads[0].isResolved, true);
mode = "retry";
await assert.rejects(review(), /no active check/, "A stale pending title cannot revive a completed check.");
mode = undefined;
assert.equal((await review()).p0, 1, "Recheck a previous fix even when the scan misses the regression.");
assert.equal(threads[0].isResolved, false);
mode = "moved";
summary = "R1|OPEN";
assert.equal((await review()).p0, 0, "The base includes the replacement at the original location.");
// The regression can come from deleting a guard without adding a new line.
threads[0].isResolved = true;
mode = undefined;
const beforeDeletion = patch;
patch = "@@ -1 +0,0 @@\n-if (!ready) return";
findings = [issues[1]];
summary = "C1|SAME|R1\nR1|RETURNED|L1|The caller no longer checks readiness.";
mode = "edit-failed";
await assert.rejects(review(), /Review incomplete/);
assert.equal(threads[0].isResolved, true, "Persist the deletion before reopening the thread.");
mode = undefined;
const reopened = await review();
assert.equal(reopened.p0, 1);
assert.equal(reopened.newFindings, true);
assert.equal(threads[0].isResolved, false);
findings = [];
summary = "R1|OPEN";
const retried = await review();
assert.equal(retried.p0, 1, "A retry must retain the verified deletion on the same revision.");
assert.equal(retried.newFindings, false);
pr.head.sha = "8".repeat(40);
assert.equal((await review()).p0, 1, "An unrelated push leaves the verified deletion active.");
pr.base.sha = "7".repeat(40);
pr.head.sha = "6".repeat(40);
patch = "@@ -5 +4,0 @@\n-if (!ready) return";
assert.equal((await review()).p0, 1, "A rebase can shift the deleted guard without restoring it.");
patch = "@@ -30 +29,0 @@\n-if (!ready) return";
assert.equal((await review()).p0, 0, "Deleting an identical guard in another function is a different change.");
pr.base.sha = "4".repeat(40);
patch = "@@ -5 +4,0 @@\n-unrelated()";
assert.equal((await review()).p0, 0, "A different deletion cannot stand in for the guard.");
pr.base.sha = base;
patch = "@@ -1 +0,0 @@\n-if (!ready) return";
threads[0].isResolved = true;
pr.head.sha = "9".repeat(40);
mode = "revert";
summary = "R1|RETURNED|L1|The same guard is missing again.";
assert.equal((await review()).p0, 1, "Check deletions even when the tree matches an earlier commit.");
assert.equal(threads[0].isResolved, false);
patch = beforeDeletion;
// Start again from the bot resolution, this time with a moved defect.
threads[0].isResolved = true;
mode = "helper";
findings = [{ ...issues[1], file: "new.go", severity: "high" }];
summary = "C1|SAME|R1\nR1|CLEAR";
const moved = await review();
assert.equal(moved.p1, 1, "Count the current priority when the defect affects another file.");
assert.equal(moved.p0, 0);
assert.equal(threads[0].isResolved, false);
assert.equal(threads[1].isResolved, true);
assert.equal(reviews.length, 1);

findings = [];
summary = "R1|OPEN";
assert.equal((await review()).p1, 1, "The last confirmed priority survives a missed scan.");
assert.match(threads[0].comments.nodes[0].body, /P1\.svg" alt="P1"/);

mode = "renamed";
pr.head.sha = "3".repeat(40);
assert.equal((await review()).p1, 1, "A rename preserves the verified defect when the scan misses it.");
mode = "edited-helper";
pr.head.sha = "6".repeat(40);
assert.equal((await review()).p1, 1, "Reformatting the moved line leaves the verified defect open.");
mode = "helper-in-base";
pr.base.sha = "5".repeat(40);
assert.equal((await review()).p1, 0, "The base now includes the moved defect even though its old line still differs.");
pr.base.sha = base;
pr.head.sha = "2".repeat(40);
findings = [{ ...issues[1], severity: "high" }];
summary = "C1|SAME|R1\nR1|OPEN";
assert.equal((await review()).p1, 1, "A confirmed return to the original file replaces the move.");
findings = [];
summary = "R1|OPEN";
assert.equal((await review()).p1, 1, "A retry checks the latest confirmed location.");

// Independent PR with an invalid review position.
mode = undefined;
threads.length = 0;
pr.head.sha = "e".repeat(40);
patch = "@@ -0,0 +1,3 @@\n+first\n+second\n+third";
findings = [issues[1], issues[0], { ...issues[2], start_line: 20 }];
summary = "C1|KEEP|Critical|Regression.\nC2|KEEP|High|Outside.\nC3|KEEP|Medium|Invalid anchor.";
rejectLine = 1;
assert.deepEqual(await review(), {
  head: pr.head.sha,
  target: base,
  p0: 1,
  p1: 0,
  p2: 0,
  p3: 0,
  unplaced: 2,
  newFindings: true,
});
assert.equal(reviews.length, 2);
assert.equal(reviews[1].comments.length, 1);
threads.at(-1).comments.nodes[0].viewerDidAuthor = false;
findings = [];
for (route.harness of ["claude-code", "openrouter", "codex"]) {
  const before = invocations;
  assert.equal((await review()).p0, 0);
  assert.equal(invocations, before + 1);
  assert.equal(usage.at(-1).model, route.model);
}
assert.equal(usage.at(-1).usage.input_tokens, 15);
assert.equal(reviews.length, 2);
findings = [
  { ...issues[1], problem: "Fails on Foo" },
  { ...issues[1], problem: "Fails on foo" },
];
summary = "C1|KEEP|One|First trigger.\nC2|KEEP|Two|Second trigger.";
mode = "lost";
assert.equal((await review()).p0, 2);
assert.equal(reviews[2].comments.length, 2);
mode = undefined;

findings = [{ ...issues[0], kind: "defcet" }];
await assert.rejects(review(), /invalid finding kind/);
findings = [{ ...issues[0], severity: "High", nit: true }];
await assert.rejects(review(), /invalid defect severity/);

// P3 is opt-in. A subsequent run still tracks an existing low-priority thread.
rejectLine = undefined;
findings = [{ ...issues[3], start_line: 3 }];
assert.equal((await review()).p3, 0);
assert.equal(reviews.length, 3);
process.env.REVIEW_MIN_SEVERITY = "P3";
summary = "C1|KEEP|Low impact|A small but reproducible regression.";
delete process.env.REVIEW_RUN_ID;
process.env.REVIEW_HEAD = pr.head.sha;
await assert.rejects(review(), /no run ID/);
delete process.env.REVIEW_HEAD;
assert.equal((await review()).p3, 1, "A review without a GitHub check can still post feedback.");
assert.equal(reviews.length, 4);
assert.match(reviews[3].comments[0].body, /P3\.svg" alt="P3" .*align="absmiddle">/);
delete process.env.REVIEW_MIN_SEVERITY;
assert.equal((await review()).p3, 1);
assert.equal(reviews.length, 4);

// SDK stages and the final Bash step use the same task state.
threads.length = 0;
globalThis.fetch = runnerAPI;
const { superplane } = await import(pathToFileURL(path.join(dir, "superplane_mcp/sdk.js")));
process.env.REVIEW_MIN_SEVERITY = "P1";
findings = [issues[0]];
process.argv[2] = "collect";
const cwd = process.cwd();
process.chdir(checkout);
const collected = await superplane.review.collect();
assert.equal(process.cwd(), checkout);
process.chdir(cwd);
assert.equal(collected.candidates, 0);
assert.deepEqual(await superplane.review.status(), collected);
process.argv[2] = "decide";
assert.equal((await superplane.review.verify()).new_findings, 0);
assert.equal(superplane.review.publish, undefined);
mode = "cleanup-failed";
await assert.rejects(command(["task", "review", "publish"]), /incomplete/);
assert.equal((await superplane.review.status()).state, "failed");
mode = undefined;
onCleanup = async () => {
  onCleanup = undefined;
  await assert.rejects(command(["task", "review", "publish"]), /already running/);
};
assert.equal((await command(["task", "review", "publish"])).codeReview.newFindings, false);
assert.equal(onCleanup, undefined);

// A failed second verification must invalidate the earlier plan, even on retry.
await assert.rejects(superplane.review.verify(), /collect/);
await assert.rejects(command(["task", "review", "publish"]), /verify/i);
await assert.rejects(command(["task", "review", "publish"]), /verify/i);

// Do not publish a previous plan after a failed recollection.
mode = "timeout";
await assert.rejects(superplane.review.collect(), /timed out/);
await assert.rejects(command(["task", "review", "publish"]), /verify/i);
mode = undefined;

// A legacy task can have a checkout without a runner token or MCP files.
const legacy = fs.mkdtempSync(path.join(dir, "legacy-"));
for (const file of ["review", "activity_stream.js", "run.js", "llm_usage.js", "reviewer.json"]) {
  fs.cpSync(path.join(dir, file), path.join(legacy, file), { recursive: true });
}
// The launch directory differs from the working directory that holds repo/.
fs.writeFileSync(path.join(legacy, "task_cwd"), dir + "\n");
process.env.SUPERPLANE_TASK_DIR = legacy;
process.chdir(workspace);
process.env.REVIEW_MIN_SEVERITY = "low";
findings = [];
fs.writeFileSync(result, "{}");
fs.readFileSync = (file, ...args) => file === 0 ? "Check contracts" : read(file, ...args);
try {
  for (const stage of ["collect", "decide", "publish"]) {
    process.argv[2] = stage;
    await import(pathToFileURL(path.join(legacy, "review/review.mjs")).href + "?" + stage);
  }
} finally {
  fs.readFileSync = read;
  process.env.SUPERPLANE_TASK_DIR = dir;
  process.chdir(cwd);
}
assert.equal(JSON.parse(read(result, "utf8")).codeReview.newFindings, false);
assert.equal(reviews.length, 4);

mode = "edited-policy";
process.env.REVIEW_MIN_SEVERITY = "medium";
steps[0].prompt = "Check retry limits.";
steps[1].prompt = "Verify the retry count.";
findings = [issues[0]];
summary = "C1|DROP";
const beforeEdits = invocations;
await review();
assert.equal(invocations - beforeEdits, 2);

mode = "empty-policy";
process.env.REVIEW_INSTRUCTIONS = "";
process.env.REVIEW_VERIFICATION_INSTRUCTIONS = "";
process.env.SUPERPLANE_REVIEW_JOB_DIR = dir;
findings = [issues[0]];
summary = "C1|DROP";
await superplane.review.collect();
await superplane.review.verify();

mode = "held-pipes";
const started = Date.now();
await assert.rejects(superplane.review.collect(), /timed out/);
assert.ok(Date.now() - started < 3000, "A timed out review must not wait for a descendant to close its pipes.");
