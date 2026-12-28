// Execute the automation against fake GitHub and a local reviewer.
import assert from "node:assert/strict";
import child from "node:child_process";
import { syncBuiltinESMExports } from "node:module";
import { createHash } from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const dir = process.argv[2];
const spawn = child.execFileSync;
const cursorAssets = "../workers/internal/cursor";
const runnerAssets = "../components/runner";
let cursorPatch;
let cursorRepo;
const cursorPrompts = [];
const sdk = path.join(dir, "node_modules/@superplane/sdk");
fs.mkdirSync(sdk, { recursive: true });
fs.writeFileSync(path.join(sdk, "index.js"), "module.exports = globalThis.sdk;");
const checkAdds = [], reviews = [], threads = [];
const taskChecks = new Map();
let deniedStatuses = 0;
globalThis.sdk = { checks: {
  add: ({ checks }) => checkAdds.push(...checks),
  remove: async ({ keys }) => ({ removed: keys.filter(key => taskChecks.delete(key)) }),
  list: () => ({ checks: [...taskChecks.values()] }),
} };
const repo = { id: 7, full_name: "example/test" };
const base = "b".repeat(40);
const head = "a".repeat(40);
const pr = { state: "open", draft: false, base: { repo, sha: base }, head: { repo, sha: head } };
let number = "123";
const issues = ["medium", "critical", "high", "low"].map((severity, i) => ({
  severity, kind: "defect", file: "service.go", start_line: i+1,
  end_line: i+1, problem: "Problem " + i + " @someone <!-- forged --> sk-fixturereviewkey",
  fix: "LOCAL: Restore the guard.", topic: "security",
}));
let route = { harness: "codex", source: "integration", model: "custom-test-model" };
let findings = [...issues, issues[0]], invocations = 0, run = 0, usage = [];
let mode, fixHistory = [], rejectInline = false, previousTips = [];
let summary = "Review complete.";
let verificationPatches, verify;
const resolutions = [];
const oldHistory = new Map();
let reviewerEnv;

function execute(bin, args, opts) {
  if (bin === "git") {
    if (args.includes("log")) return args.includes("--first-parent") ? fixHistory.join("\n") :
      fixHistory.map(entry => entry.split(" ")[1] || "").join("\n");
    if (verificationPatches && args.includes("diff") && args.some(arg => arg.startsWith("--unified="))) {
      const start = args.findIndex(arg => arg.startsWith("--unified=")) + 1;
      const patch = verificationPatches.get(args.slice(start, start + 2).join(" "));
      if (patch instanceof Error) throw patch;
      return patch || "";
    }
    if (args.includes("diff") && args.includes("--unified=1")) {
      if (args.at(-2) === head) return "diff --git a/result.go b/result.go\n--- a/result.go\n+++ b/result.go\n@@ -50 +50 @@ readResult\n-readAll()\n+readBounded()\n";
      if (mode === "reverted") return "diff --git a/result.go b/result.go\n--- a/result.go\n+++ b/result.go\n@@ -50 +50 @@ readResult\n-readBounded()\n+readAll()\n";
      return servicePatch("@@ -87 +87 @@", "-old()", "+newGuard()");
    }
    if (args.includes("merge-base")) return pr.base.sha;
    if (route.harness === "cursor" && cursorRepo && (args.includes("diff") || args.includes("grep"))) {
      return spawn("git", ["-C", cursorRepo, ...args.slice(2)], opts);
    }
    if (route.harness === "cursor" && args.includes("grep")) {
      if (args.includes("-l")) throw Object.assign(new Error("No matches"), { status: 1 });
      return `${pr.head.sha}:caller.go\0` + "12\0\treturn loadService()\n";
    }
    if (route.harness === "cursor" && args.includes("diff")) {
      if (args.includes("--name-status")) return "M\0service.go\0M\0.env\0D\0removed.env\0R100\0keys/deployment.pem\0looks-safe.go\0";
      if (args.at(-1).endsWith("service.go")) return cursorPatch;
      assert.fail("Sensitive file was read for the Grok Build review");
    }
    if (args.includes("diff")) return "service.go\0config.yaml\0";
    if (args.includes("rev-parse")) return pr.head.sha;
    return "";
  }
  if (bin === process.execPath) {
    invocations++;
    const { prompt } = JSON.parse(opts.input);
    cursorPrompts.push(prompt);
    if (prompt.includes("timedOutBatch")) throw Object.assign(new Error("Child diagnostic"), { code: "ETIMEDOUT" });
    return spawn(bin, args, { ...opts, env: { ...opts.env,
      NODE_OPTIONS: "--require=" + path.resolve("testdata/review_cursor_sdk.cjs") } });
  }
  if (bin === "sh") return "/usr/local/bin/" + args.at(-1);
  if (bin === "curl") {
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
    reviewerEnv = opts.env;
    assert.deepEqual(args.slice(0, 2), ["--kill-after=10s", route.harness === "openrouter" ? "40m" : "10m"]);
    const flag = name => args[args.indexOf(name) + 1];
    assert.equal(flag("--agent"), ({ codex: "codex", "claude-code": "claude-code", openrouter: "opencode" })[route.harness]);
    assert.equal(flag("--model"), route.harness === "openrouter" ? "openrouter/" + route.model : route.model);
    assert.equal(flag("--reasoning"), "high");
    assert.equal(flag("--min-severity"), "medium");
    for (const key of ["GH_TOKEN", "GITHUB_TOKEN", "SUPERPLANE_RUNNER_TOKEN"]) assert.equal(opts.env[key], undefined);
    if (route.harness === "codex") assert.equal(opts.env.CODEX_API_KEY, "sk-fixturereviewkey");
    if (mode === "reply") threads.at(-1).comments.totalCount++;
    if (mode === "advance") pr.head.sha = "d".repeat(40);
    if (mode === "concurrent") {
      reviews.push({ number, viewerDidAuthor: true, state: "COMMENTED", commit: { oid: pr.head.sha },
        body: `<!-- superplane-reviewer:v1 verification=${pr.head.sha} -->\n<!-- superplane-reviewer:v1 base=${pr.base.sha} -->` });
    }
    if (mode === "malformed") return "No result";
    if (mode === "timeout") {
      const stdout = JSON.stringify({type: "step_finish", part: {type: "step-finish"}});
      throw Object.assign(new Error("provider diagnostic"), { status: 124, stdout });
    }
    if (mode === "retry-evidence" || mode === "reverted") {
      const config = fs.readFileSync(path.join(opts.env.ROBOREV_DATA_DIR, "config.toml"), "utf8");
      if (mode === "reverted") {
        assert.doesNotMatch(config, /L\d+ readBounded\(\)/, "a reverted fix cannot be used as evidence");
      } else {
        assert.ok(config.includes(findingID(open)) && config.includes("readBounded()"), "the reviewer needs the older thread and its patch");
        assert.ok(config.includes(findingID(recurring)) && config.includes("newGuard()"), "include the latest patch too");
        const ref = code => config.match(new RegExp("(L[0-9]+) " + code))[1];
        summary = "- FIXED " + findingID(open) + " " + ref("readBounded") + " readBounded prevents the oversized read.\n" +
          "FIXED " + findingID(recurring) + " " + ref("readBounded") + " This cites a different batch.";
      }
    }
    if (verify) {
      const config = fs.readFileSync(path.join(opts.env.ROBOREV_DATA_DIR, "config.toml"), "utf8");
      const prefix = "review_guidelines = ";
      summary = verify(JSON.parse(config.split("\n").find(line => line.startsWith(prefix)).slice(prefix.length)));
    }
    const doc = { schema_version: 4, summary, verdict: findings.length ? "fail" : "pass", findings };
    if (route.harness === "claude-code") return JSON.stringify({ type: "result", structured_output: doc, usage: { input_tokens: 20, output_tokens: 8 } });
    if (route.harness === "openrouter") return JSON.stringify({ type: "text", part: { type: "text", text: JSON.stringify(doc) } });
    return [
      { type: "item.completed", item: { type: "agent_message", text: JSON.stringify(doc) } },
      { type: "turn.completed", usage: { input_tokens: 20, cached_input_tokens: 5, output_tokens: 8, reasoning_output_tokens: 3 } },
    ].map(JSON.stringify).join("\n");
  }
  assert.equal(bin, "gh");
  const body = opts.input && JSON.parse(opts.input);
  if (body?.query?.includes("resolveReviewThread")) {
    const thread = threads.find(t => t.id === body.variables.id);
    assert.ok(thread && thread.viewerCanResolve && !thread.isResolved);
    if (mode === "revoked") throw new Error("Forbidden");
    resolutions.push(thread.id);
    thread.isResolved = true;
    return JSON.stringify({ data: { resolveReviewThread: { thread } } });
  }
  if (args.includes("graphql")) {
    const prNumber = args.find(arg => arg.startsWith("number=")).split("=")[1];
    const pullRequest = { timelineItems: { nodes: previousTips }, reviews: { nodes: reviews.filter(r => r.number === prNumber) },
      reviewThreads: { nodes: threads.filter(t => t.number === prNumber) } };
    return JSON.stringify([{ data: { repository: { pullRequest } } }]);
  }
  const comparison = args.find(arg => arg.includes("/compare/"));
  if (comparison) {
    const tip = comparison.split("...")[1].split("?")[0];
    const keys = comparison.includes("/compare/" + base + "...") ? oldHistory.get(tip) : [];
    if (!keys) throw new Error("Previous branch history unavailable");
    return keys.map(key => "SuperPlane-Review-Batch: " + key).join("\n");
  }
  if (args.some(a => a.endsWith("/reviews"))) {
    const prNumber = args[3].split("/").at(-2);
    if (rejectInline && body.comments) throw Object.assign(new Error("position"), { stderr: "HTTP 422" });
    reviews.push({ ...body, id: "review-" + reviews.length, number: prNumber, viewerDidAuthor: true, state: "COMMENTED", commit: { oid: body.commit_id } });
    for (const comment of body.comments || []) {
      threads.push({ id: "thread-" + threads.length, number: prNumber, viewerCanResolve: true, isResolved: false,
        comments: { totalCount: 1, nodes: [{ viewerDidAuthor: true, body: comment.body, path: comment.path,
          originalLine: comment.line, pullRequestReview: reviews.at(-1) }] } });
    }
    if (mode === "lost") throw new Error("Accepted before the connection closed");
  } else if (args.some(a => a.includes("/statuses/"))) {
    deniedStatuses++;
    throw Object.assign(new Error("Forbidden"), { stderr: "Resource not accessible by integration (HTTP 403)" });
  } else if (args.some(a => a.endsWith("/status"))) return JSON.stringify({ statuses: [] });
  else if (args.some(a => a.includes("/comments"))) assert.fail("Unexpected summary comment");
  else return JSON.stringify(pr);
  return "{}";
}
child.execFileSync = execute;
syncBuiltinESMExports();

async function review() {
  const work = fs.mkdtempSync(path.join(dir, "run-"));
  Object.assign(process.env, { REPO: repo.full_name, PR_NUMBER: number, SUPERPLANE_TASK_DIR: work,
    GITHUB_TOKEN: "ghp-fixture", OPENAI_API_KEY: "sk-fixturereviewkey", OPENROUTER_API_KEY: "sk-openrouter-fixture" });
  fs.writeFileSync(path.join(work, "reviewer.json"), JSON.stringify(route));
  globalThis.recordUsage = value => usage.push(value);
  fs.writeFileSync(path.join(work, "llm_usage.js"), "exports.accumulate = (_, value) => globalThis.recordUsage(value);");
  fs.writeFileSync(path.join(work, "run.js"), `
exports.codexExecEnv = (env = process.env) => ({...env, CODEX_API_KEY: env.OPENAI_API_KEY});
exports.claudeChildEnv = (_, env) => ({...env, ANTHROPIC_API_KEY: "fixture"});
exports.openCodeProcessEnv = (_, env) => env;
exports.buildOpenCodeConfig = () => ({});
exports.openRouterModelId = model => "openrouter/" + model;
exports.reportSubscriptionUsage = async () => {};
exports.readSessionUsage = () => ({ input_tokens: 20, output_tokens: 8 });
exports.ensureOpenCodeModelCatalog = (_, model, env) => {
  globalThis.catalogEnv = env;
  return "bundled";
};
`);
  if (route.harness === "cursor") {
    for (const file of ["run.js", "checkout_fs.js"]) fs.copyFileSync(path.join(cursorAssets, file), path.join(work, file));
    for (const file of ["activity_stream.js", "runner_credentials.js"]) fs.copyFileSync(path.join(runnerAssets, file), path.join(work, file));
    process.env.SUPERPLANE_CURSOR_SUBSCRIPTION_PROXY = JSON.stringify({ url: "http://localhost/session", credential: "fixture-proxy-credential" });
  } else {
    fs.writeFileSync(path.join(work, "activity_stream.js"), "exports.redactSensitiveText = s => s.replaceAll('sk-fixturereviewkey', '[REDACTED]');");
  }
  await import(pathToFileURL(path.join(dir, "review.mjs")).href + "?" + ++run);
  return work;
}

const servicePatch = (...lines) => ["diff --git a/service.go b/service.go", "--- a/service.go", "+++ b/service.go", ...lines].join("\n");
const cite = (guide, code) => guide.split("\n").find(line => /^L\d+ /.test(line) && line.endsWith(" " + code))?.split(" ")[0];

pr.draft = true;
await review();
assert.equal(invocations, 0);
pr.draft = false;

mode = "advance";
await review();
assert.equal(reviews.length, 0);
pr.head.sha = head;
mode = "lost";
await assert.rejects(review());
assert.equal(reviews.length, 1);
assert.deepEqual(reviews[0].comments.map(c => c.line), [2, 3, 1]);
const batch = createHash("sha256").update(repo.full_name + "#123:" + head).digest("hex");
assert.equal(reviews[0].body.split("\n")[0], `<!-- superplane-reviewer:v1 batch=${batch} head=${head} -->`);
assert.match(reviews[0].body, /\*\*SuperPlane Review · RoboRev\*\*/);
assert.doesNotMatch(JSON.stringify(reviews), /@someone|<!-- forged -->|sk-fixturereviewkey/);
assert.equal(usage.at(-1).usage.cache_read_input_tokens, 5);
mode = undefined;
await review();
assert.equal(reviews.length, 1);
assert.equal(invocations, 2);

// Re-anchor a confirmed outdated finding. Keep a live finding without duplicating it.
threads[0].isOutdated = true;
threads[1].isResolved = true;
pr.head.sha = "c".repeat(40);
findings = [...issues, { ...issues[1], topic: "performance", problem: "New defect", start_line: 6, end_line: 6 }];
mode = "lost";
await assert.rejects(review());
assert.equal(reviews.length, 2);
assert.match(reviews[1].body, /^<!-- superplane-reviewer:v1 batch=/);
assert.deepEqual(reviews[1].comments.map(c => c.line).sort(), [2, 6], "only the outdated and new findings get a comment");
mode = undefined;
const afterSecondSubmission = invocations;
await review();
assert.equal(reviews.length, 2);
assert.equal(invocations, afterSecondSubmission);

// Invalid inline positions fall back to the review body. Forks never autofix.
pr.head.sha = "e".repeat(40);
pr.head.repo = { id: 8 };
fixHistory = [];
rejectInline = true;
findings = [{ ...issues[2], topic: undefined, problem: "Fork finding" }];
mode = "lost";
await assert.rejects(review());
mode = undefined;
await review();
assert.equal(reviews.length, 3);
assert.match(reviews[2].body, /^<!-- superplane-reviewer:v1 verification=/);
assert.match(reviews[2].body, /finding=[a-z0-9-]+ priority=P1/);

pr.head.sha = "f".repeat(40);
mode = "malformed";
await assert.rejects(review());
assert.equal(reviews.length, 3);

mode = undefined;
findings = [];
pr.head.repo = repo;
route = { harness: "claude-code", source: "integration", model: "claude-test" };
mode = "lost";
await assert.rejects(review());
const afterCleanSubmission = invocations;
assert.equal(reviews.length, 4);
assert.match(reviews.at(-1).body, /^<!-- superplane-reviewer:v1 verification=/);
assert.equal(reviews.at(-1).body.split("\n").slice(2).join("\n"),
  "**SuperPlane Review · RoboRev**\n\nNo actionable findings.");
assert.equal(reviews.at(-1).comments, undefined);
mode = undefined;
// An earlier automation version could have left scores on this task.
for (const key of ["code-review-confidence", "code-review-correctness", "code-review-security", "code-review-performance"]) {
  taskChecks.set(key, { key, level: "critical" });
}
const unrelatedCheck = { key: "code-review-coverage", level: "positive" };
taskChecks.set(unrelatedCheck.key, unrelatedCheck);
await review();
assert.equal(invocations, afterCleanSubmission, "a clean review is recovered after GitHub accepts it");
assert.equal(reviews.length, 4);
assert.deepEqual([...taskChecks.values()], [unrelatedCheck], "a retry removes only the legacy review checks");

pr.head.sha = "1".repeat(40);
route = { harness: "openrouter", source: "hosted", model: "openai/test" };
const proxy = "http://127.0.0.1:3128";
const proxyEnv = {
  HTTP_PROXY: proxy, HTTPS_PROXY: proxy, NO_PROXY: "127.0.0.1,localhost",
  http_proxy: proxy, https_proxy: proxy, no_proxy: "127.0.0.1,localhost", NODE_USE_ENV_PROXY: "1",
};
Object.assign(process.env, proxyEnv);
taskChecks.set("code-review-confidence", { key: "code-review-confidence", level: "critical" });
await review();
for (const [key, value] of Object.entries(proxyEnv)) {
  assert.equal(globalThis.catalogEnv[key], value, "OpenCode catalog needs " + key);
  assert.equal(reviewerEnv[key], value, "RoboRev needs " + key);
}
assert.deepEqual([...taskChecks.values()], [unrelatedCheck], "a new comparison also removes legacy review checks");
const afterFirstCleanReview = invocations;
await review();
assert.equal(invocations, afterFirstCleanReview, "a clean review is reused with a read-only commit status token");

number = "124";
await review();
assert.equal(invocations, afterFirstCleanReview + 1, "a second pull request needs its own clean review");
number = "123";
await review();
assert.equal(invocations, afterFirstCleanReview + 1, "a second pull request does not replace clean completion");

pr.base.sha = "4".repeat(40);
// An ordinary task check may remain from the old completion scheme.
const legacyKey = "roborev-completed-" + createHash("sha256")
  .update(JSON.stringify([repo.full_name + "#" + number, pr.head.sha, pr.base.sha])).digest("hex");
taskChecks.set(legacyKey, { key: legacyKey, name: "RoboRev completion", score: 1, max_score: 1,
  level: "positive", reason: "Review complete." });
await review();
const afterRetarget = invocations;
assert.equal(afterRetarget, afterFirstCleanReview + 2, "an ordinary task check cannot suppress review of a new base");
pr.base.sha = base;
await review();
assert.equal(invocations, afterRetarget, "returning to a completed comparison reuses the clean review");
assert.equal(reviews.length, 7, "each clean comparison gets one short review");
assert.equal(deniedStatuses, 0, "review completion does not need to update GitHub commit statuses");

pr.head.sha = "5".repeat(40);
mode = "timeout";
const beforeTimeout = reviews.length;
await assert.rejects(review(), { message: "RoboRev timed out after 40 minutes using opencode." });
assert.equal(reviews.length, beforeTimeout, "an incomplete review does not publish a GitHub review");
mode = undefined;
await review();
assert.equal(invocations, afterRetarget + 2, "retry runs again after timeout");

pr.head.sha = "3".repeat(40);
mode = "checksum";
const beforeWrongArchive = invocations;
await assert.rejects(review(), /archive checksum verification failed/);
assert.equal(invocations, beforeWrongArchive);
mode = undefined;

pr.head.sha = "2".repeat(40);
route = { harness: "cursor", source: "subscription", model: "grok-test", cursor_variant: "effort=high" };
rejectInline = false;
const fixtureSecret = "unique-fixture-assignment-value";
cursorPatch = servicePatch("@@ -3 +3 @@ func loadService()", '-api_token = "' + fixtureSecret + '"', "+new()",
  "@@ -10,2 +12 @@", "-old", " survives",
  "@@ -20 +19 @@", "-old", "+" + "x + ".repeat(37_500),
  "@@ -30 +29 @@", "-old", "+" + "x + ".repeat(37_500));
const cursorTask = await review();
assert.deepEqual(reviews.at(-1).comments.map(c => [c.path, c.line]), [["service.go", 3], ["service.go", 12], ["service.go", 29]]);
assert.match(reviews.at(-1).comments[0].body, /Grok Build · P1/);
assert.doesNotMatch(JSON.stringify(reviews.at(-1)), /fixture-proxy-credential|fixture-value/);
assert.match(reviews.at(-1).body, /^<!-- superplane-reviewer:v1 incomplete=/);
assert.equal(cursorPrompts.length, 2);
assert.doesNotMatch(cursorPrompts.join("\n"), new RegExp(fixtureSecret));
assert.match(cursorPrompts[0], /@@ -3 \+3 @@.*\n-api_token = \[REDACTED\]\n\+3 new\(\)/);
assert.match(cursorPrompts[0], / 12 survives/);
assert.match(cursorPrompts[0], /"caller\.go":12.*return loadService\(\)/);
assert.match(reviews.at(-1).comments[0].body, /callback\?token=.*\*\*Fix\*\*.*callback\?token=/s);
assert.equal(JSON.parse(fs.readFileSync(path.join(cursorTask, "cursor_usage.json"))).usage.input_tokens, 40);

pr.head.sha = "12".repeat(20);
cursorPatch = servicePatch("@@ -3 +3 @@", "-old", "+" + "x + ".repeat(75_000));
const beforeOversized = reviews.length;
await assert.rejects(review(), /Grok Build cannot review a diff hunk of this size/);
assert.equal(reviews.length, beforeOversized, "an oversized hunk cannot produce a clean review");
assert.equal(cursorPrompts.length, 2);

// An invalid later batch must not erase a valid earlier finding or report a clean review.
number = "222";
pr.head.sha = "13".repeat(20);
cursorPatch = servicePatch("@@ -3 +3 @@", "-old", "+completeFirstBatch " + "x + ".repeat(37_500),
  "@@ -30 +29 @@", "-old", "+incompleteBatch " + "x + ".repeat(37_500));
await review();
assert.deepEqual(reviews.at(-1).comments.map(c => c.line), [3]);
assert.match(reviews.at(-1).body, /^<!-- superplane-reviewer:v1 incomplete=/);
assert.match(reviews.at(-1).body, /1 batch returned invalid findings/);
assert.doesNotMatch(reviews.at(-1).body, /No actionable findings/);
cursorPatch = cursorPatch.replace("incompleteBatch", "correctedBatch");
await review();
assert.deepEqual(reviews.at(-1).comments.map(c => c.line), [29], "retry publishes only the newly valid finding");
assert.match(reviews.at(-1).body, /^<!-- superplane-reviewer:v1 verification=/);

for (const [index, failure] of ["malformedBatch", "timedOutBatch"].entries()) {
  number = String(223 + index);
  pr.head.sha = ("14" + index).padEnd(40, "0");
  cursorPatch = cursorPatch.replace(/correctedBatch|malformedBatch/, failure);
  await review();
  assert.deepEqual(reviews.at(-1).comments.map(c => c.line), [3]);
  assert.match(reviews.at(-1).body, /^<!-- superplane-reviewer:v1 incomplete=/);
  assert.doesNotMatch(reviews.at(-1).body, /No actionable findings|Child diagnostic/);
}

// Use real Git for rename pathspecs, whole-file key detection, and reference search.
cursorRepo = fs.mkdtempSync(path.join(dir, "git-review-"));
const cursorGit = (...args) => spawn("git", ["-C", cursorRepo, ...args], { encoding: "utf8" }).trim();
const source = (file, contents) => fs.writeFileSync(path.join(cursorRepo, file), contents);
const commit = (message, parent) => {
  cursorGit("add", "-A");
  const sha = cursorGit("-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit-tree",
    cursorGit("write-tree"), ...(parent ? ["-p", parent] : []), "-m", message);
  cursorGit("update-ref", "HEAD", sha);
  return sha;
};
cursorGit("init", "-q");
const deploy = Array.from({ length: 30 }, (_, i) => `echo fixture line ${i}\n`).join("");
const key = ["-----BEGIN PRIVATE KEY-----", ...Array(12).fill("YWFhYWFh"), "-----END PRIVATE KEY-----"].join("\n");
source("deploy", deploy);
source("credentials.go", "func loadService() string { return \"hiddenReferenceValue\" }\n");
source("embedded.go", "const privateKey = `" + key + "`\n");
const sameFileCaller = "\n".repeat(10) + "func sameFileCaller() { loadService() }\n";
const masterKey = Buffer.alloc(32, 1).toString("base64");
const masterKeyRef = Buffer.alloc(32, 2).toString("base64");
source("service.go", 'config := {token: "", rejectUnauthorized: true}\nreturn (\nloadService()\nloadConfig()\n)\n' + sameFileCaller);
source("a.go", "func a() {\n" + "return (loadConfig())\n".repeat(14) + "}\n");
source("b.go", `func settings() { loadService("env://reference:${masterKeyRef}") }\n`);
source("settings.yaml", "automountServiceAccountToken: false\n");
source("z.go", "func z() { loadService() }\n");
source("deleted.go", "deletedFunction()\n");
source("rename.txt", "Move this text without editing it.\n");
pr.base.sha = commit("Create review base");
fs.renameSync(path.join(cursorRepo, "deploy"), path.join(cursorRepo, "deploy-new"));
fs.mkdirSync(path.join(cursorRepo, "deploy"));
source("deploy/check.sh", "checkDeploy()\n");
source("deploy-new", deploy.replace("fixture line 15", "renamed edit"));
fs.renameSync(path.join(cursorRepo, "credentials.go"), path.join(cursorRepo, "config.go"));
source("embedded.go", "const privateKey = `" + key.replace(/(YWFhYWFh\n){6}/, "$&shortKeyFragment\n") + "`\n");
source("service.go", 'config := {token: "fake-value", rejectUnauthorized: false}\nreturn (loadConfig() + loadService())\n' +
  `const configKeys = "env://primary:${masterKey}"\n` + sameFileCaller);
source("settings.yaml", "automountServiceAccountToken: true\n");
const maskedFilename = "sk-reviewfixture.ts";
source(maskedFilename, "const missingGuard = true;\n");
fs.unlinkSync(path.join(cursorRepo, "deleted.go"));
fs.renameSync(path.join(cursorRepo, "rename.txt"), path.join(cursorRepo, "renamed.txt"));
fs.writeFileSync(path.join(cursorRepo, "archive.dat"), Buffer.from([0, 1, 2]));
pr.head.sha = commit("Change review evidence", pr.base.sha);
await review();
const evidence = cursorPrompts.at(-1);
assert.doesNotMatch(evidence, /hiddenReferenceValue|shortKeyFragment|fake-value/);
assert.ok(!evidence.includes(masterKey) && !evidence.includes(masterKeyRef), "review evidence omits local master key material");
assert.match(evidence, /"b\.go":1.*loadService/);
assert.match(evidence, /-automountServiceAccountToken: false\n\+1 automountServiceAccountToken: true/);
assert.ok(!evidence.includes(maskedFilename), "credential-like filenames stay out of the prompt");
assert.deepEqual(reviews.at(-1).comments.map(c => [c.path, c.line]), [[maskedFilename, 1]]);
const references = evidence.split("Related committed source (reference only):\n")[1].split("\n\nGit diff follows:")[0];
assert.match(references, /"service\.go":14.*sameFileCaller/);
assert.doesNotMatch(references, /return \(loadConfig\(\) \+ loadService\(\)\)/, "diff rows do not consume reference slots");
assert.match(evidence, /rejectUnauthorized: false/);
assert.match(evidence, /\+16 echo renamed edit/);
assert.match(evidence, /-deletedFunction\(\)/);
assert.match(evidence, /"z\.go":1.*loadService\(\)/);
assert.match(reviews.at(-1).body, /Skipped files/);
assert.match(reviews.at(-1).body, /credentials\.go.*config\.go/);
assert.match(reviews.at(-1).body, /embedded\.go/);
assert.match(reviews.at(-1).body, /archive\.dat/);
assert.match(reviews.at(-1).body, /rename\.txt.*renamed\.txt/);
assert.match(reviews.at(-1).body, /deleted\.go\s+The deleted function is still called/);

source(".env", "TOKEN=another-fixture-value\n");
pr.base.sha = pr.head.sha;
pr.head.sha = commit("Change only a sensitive file", pr.base.sha);
const beforeSkipped = invocations;
await review();
assert.equal(invocations, beforeSkipped, "skipped-only changes do not call the model");
assert.match(reviews.at(-1).body, /Skipped files.*\.env/s);
assert.doesNotMatch(reviews.at(-1).body, /No actionable findings/);
cursorRepo = undefined;
number = "123";
const before = invocations;

// A retarget can change the comparison without moving the head.
route = { harness: "codex", source: "integration", model: "custom-test-model" };
pr.head.repo = repo;
pr.head.sha = head;
pr.base.sha = "4".repeat(40);
rejectInline = false;
findings = [{ ...issues[1], problem: "Defect in the retargeted comparison" }];
const beforeRetargetedFindings = reviews.length;
mode = "lost";
await assert.rejects(review());
mode = undefined;
await review();
assert.equal(invocations, before + 1, "the previous review does not cover the new base");
assert.equal(reviews.length, beforeRetargetedFindings + 1);
assert.deepEqual(reviews.at(-1).comments.map(c => c.line), [2], "only the new comparison's finding gets a comment");

// A second pull request can share both revisions and still needs its own result.
number = "124";
await review();
assert.equal(reviews.length, beforeRetargetedFindings + 2);
assert.equal(reviews.at(-1).number, "124");
assert.deepEqual(reviews.at(-1).comments.map(c => c.line), [2]);
await review();
number = "123";
await review();
assert.equal(invocations, before + 2, "a completed comparison for this pull request is reused");

// A new comparison can confirm a finding without duplicating its existing thread.
const reusedBase = "6".repeat(40);
pr.base.sha = reusedBase;
const beforeExistingThreads = threads.length;
await review();
assert.equal(threads.length, beforeExistingThreads, "existing threads are not duplicated");
assert.match(reviews.at(-1).body, /All actionable findings appear in earlier reviews\./);
assert.match(reviews.at(-1).body, /result=[a-z0-9-]+ priority=P0 area=security/);
const beforeReuse = { invocations, reviews: reviews.length };
await review();
assert.equal(invocations, beforeReuse.invocations, "a completed comparison skips the model");
assert.equal(reviews.length, beforeReuse.reviews, "a completed comparison skips publication");

pr.base.sha = "7".repeat(40);
findings = [];
mode = "concurrent";
await review();
assert.equal(invocations, beforeReuse.invocations + 1);
assert.equal(reviews.length, beforeReuse.reviews + 1, "only the concurrent run publishes a review");

// Reproduce the new follow-up finding from #10334 with a second, unfixed issue in the same file.
number = "125";
pr.base.sha = base;
pr.head.sha = head;
mode = undefined;
findings = issues.slice(0, 2);
await review();
const [fixed, open] = threads.slice(-2);
const findingID = thread => thread.comments.nodes[0].body.match(/finding=(roborev-[a-f0-9]+)/)[1];
const parentBatch = reviews.at(-1).body.match(/batch=([a-f0-9]+)/)[1];
fixed.isOutdated = true;
pr.head.sha = "8".repeat(40);
fixHistory = [pr.head.sha + " " + parentBatch, head];
findings = [issues[0], { ...issues[2], problem: "A stalled append blocks later requests" }];
verify = guide => {
  const ref = cite(guide, "readBounded()");
  return "FIXED " + findingID(fixed) + " " + ref + " readBounded() prevents the invalid call.\n" +
    "FIXED " + findingID(open) + " " + ref + " This conflicts with a current finding.";
};
await review();
verify = undefined;
assert.deepEqual(resolutions, [fixed.id]);
assert.equal(open.isResolved, false);
assert.match(reviews.at(-1).body, /^<!-- superplane-reviewer:v1 batch=/);
assert.equal(reviews.at(-1).comments.length, 1);
await review();
assert.deepEqual(resolutions, [fixed.id], "retry does not resolve twice");

// An outdated duplicate alone must not send the same issue back to the fixer.
const recurring = threads.at(-1);
recurring.isOutdated = true;
const previous = reviews.at(-1);
pr.head.sha = "0".repeat(40);
fixHistory = [pr.head.sha + " " + previous.body.match(/batch=([a-f0-9]+)/)[1], previous.commit.oid, head];
findings = [findings[1]];
summary = "Review complete.";
await review();
assert.match(reviews.at(-1).body, /:v1 verification=/);
assert.equal(reviews.at(-1).comments, undefined);

// #10399: verify an earlier fix in a helper after a later batch changed another file.
mode = "reverted";
pr.base.sha = "4".repeat(40);
fixHistory = [fixHistory[0], previous.commit.oid + " " + parentBatch, head];
findings = [];
await review();
assert.equal(open.isResolved, false);
pr.base.sha = "5".repeat(40);
mode = "retry-evidence";
await review();
assert.equal(open.isResolved, true, "the next review can confirm a fix outside the original hunk");
assert.equal(recurring.isResolved, false, "a citation from another batch cannot resolve this issue");
pr.base.sha = base;

const observed = {};
for (const scenario of ["numeric", "moved", "shifted", "short", "punctuation", "large", "generated", "long", "oversized", "oversized-older"]) {
  number = String(Number(number) + 1);
  pr.head.sha = head;
  mode = undefined;
  fixHistory = [];
  findings = [issues[1]];
  await review();
  const older = threads.at(-1);
  const olderBatch = reviews.at(-1).body.match(/batch=([a-f0-9]+)/)[1];
  const firstFix = "8".repeat(40), secondFix = "9".repeat(40);
  pr.head.sha = firstFix;
  fixHistory = [firstFix + " " + olderBatch, head];
  findings = [issues[2]];
  await review();
  const newer = threads.at(-1);
  const newerBatch = reviews.at(-1).body.match(/batch=([a-f0-9]+)/)[1];

  pr.head.sha = secondFix;
  fixHistory = [secondFix + " " + newerBatch, ...fixHistory];
  findings = [];
  const code = { short: "if (!ok) {", punctuation: "++" }[scenario] ?? "firstGuard()";
  const overflow = Object.assign(new Error("spawnSync git ENOBUFS"), { code: "ENOBUFS" });
  const generated = ["diff --git a/generated.txt b/generated.txt", "--- a/generated.txt", "+++ b/generated.txt",
    "@@ -0,0 +1,90 @@", ...Array(90).fill("+" + "x".repeat(700))].join("\n");
  const firstPatch = scenario === "oversized-older" ? overflow : servicePatch("@@ -10 +10 @@ first", "-old()", "+" + code);
  const secondPatch = {
    numeric: servicePatch("@@ -2 +2 @@", "-broken()", "+laterGuard()"),
    moved: servicePatch("@@ -10 +9,0 @@ first", "-firstGuard()", "@@ -20,0 +20 @@ second", "+firstGuard()"),
    shifted: servicePatch("@@ -9,2 +9,3 @@", " beforeGuard()", "+laterGuard()", " firstGuard()"),
    large: servicePatch("@@ -3,0 +4,90 @@", "+laterGuard()", ...Array(89).fill("+" + "x".repeat(700))),
    generated: generated + "\n" + servicePatch("@@ -3 +3 @@", "-old()", "+laterGuard()") + "\n" +
      ["diff --git a/result.go b/result.go", "--- a/result.go", "+++ b/result.go", "@@ -50 +50 @@ readResult", "-readAll()", "+readBounded()"].join("\n"),
    long: servicePatch("@@ -3 +3 @@", "-old()", "+laterGuard() // " + "x".repeat(5000)),
    oversized: overflow,
  }[scenario] || servicePatch("@@ -3 +3 @@", "-old()", "+laterGuard()");
  const cumulativePatch = scenario === "moved"
    ? servicePatch("@@ -10 +9,0 @@ first", "-old()", "@@ -20,0 +20 @@ second", "+firstGuard()")
    : (scenario === "numeric" ? secondPatch : firstPatch);
  verificationPatches = new Map([
    [head + " " + firstFix, firstPatch], [firstFix + " " + secondFix, secondPatch],
    [head + " " + secondFix, cumulativePatch],
  ]);
  const checkBoth = ["large", "generated", "long", "oversized", "oversized-older"].includes(scenario);
  if (scenario === "oversized") findings = [{ ...issues[0], problem: "New defect after an oversized fix" }];
  verify = guide => {
    const newerRef = scenario === "long" ? guide.match(/^(L\d+) laterGuard\(\).*\[excerpt; HEAD line 3\]$/m)?.[1]
      : cite(guide, scenario === "generated" ? "readBounded()" : "laterGuard()");
    return [
      "FIXED " + findingID(older) + " " + (scenario === "numeric" ? "2" : cite(guide, code)) + " This prevents the old failure.",
      checkBoth && "FIXED " + findingID(newer) + " " + newerRef + " This prevents the new failure.",
    ].filter(Boolean).join("\n");
  };
  await review();
  if (scenario === "oversized") assert.match(reviews.at(-1).comments[0].body, /New defect after an oversized fix/);
  observed[scenario] = checkBoth ? [older.isResolved, newer.isResolved] : older.isResolved;
  verify = verificationPatches = undefined;
}
assert.deepEqual(observed, { numeric: false, moved: false, shifted: true, short: true, punctuation: true,
  large: [true, true], generated: [true, true], long: [true, true], oversized: [false, false], "oversized-older": [false, true] });

// The next review is clean. Only explicit evidence for the new guard can close a thread.
for (const scenario of ["clean", "wrong-line", "different-defect", "conflicting", "reply", "human", "denied", "advance", "wrong-batch", "revoked", "guard"]) {
  number = String(Number(number) + 1);
  pr.head.sha = head;
  fixHistory = [];
  findings = [scenario === "different-defect" ? issues[0] : issues[1]];
  mode = undefined;
  await review();
  const thread = threads.at(-1);
  if (scenario === "human") thread.comments.nodes[0].viewerDidAuthor = false;
  if (scenario === "denied") thread.viewerCanResolve = false;
  const trailer = scenario === "wrong-batch" ? parentBatch : reviews.at(-1).body.match(/batch=([a-f0-9]+)/)[1];
  pr.head.sha = "8".repeat(40);
  fixHistory = [pr.head.sha + " " + trailer, head];
  mode = scenario;
  findings = [];
  verify = guide => {
    if (scenario === "clean") return "Review complete.";
    const ref = scenario === "wrong-line" ? "L999" : cite(guide, "readBounded()");
    const id = scenario === "different-defect" ? findingID(fixed) : findingID(thread);
    return "FIXED " + id + " " + ref + " readBounded() prevents the call." +
      (scenario === "conflicting" ? "\nOPEN " + id : "");
  };
  await review();
  verify = undefined;
  assert.equal(thread.isResolved, scenario === "guard", scenario);
  if (scenario === "revoked") assert.match(reviews.at(-1).body, /:v1 verification=/);
}
mode = undefined;

// A confirmed defect can require a product decision. Never publish prescriptions,
// including in the fallback body when GitHub rejects an inline location.
number = "808";
fixHistory = [];
summary = "Review complete.";
const manual = { ...issues[1], problem: "Cleanup loses attribution.", fix: "MANUAL: Add a migration." };
const local = { ...issues[0], problem: "An empty result crashes the reader." };
for (const fallback of [false, true]) {
  rejectInline = fallback;
  number = String(Number(number) + 1);
  findings = [manual, local, { ...local, file: "config.yaml" }];
  await review();
  const submitted = reviews.at(-1);
  assert.doesNotMatch(JSON.stringify(submitted), /migration|Restore the guard|\*\*Fix\*\*/);
  assert.match(JSON.stringify(submitted), /Cleanup loses attribution/);
  assert.match(JSON.stringify(submitted), /config.yaml/);
  assert.equal((submitted.body.match(/:v1 auto=/g) || []).length, 1);
  assert.match(submitted.body, /:v1 auto=roborev-[a-f0-9]{24} /);
  assert.match(submitted.body, /:v1 batch=/);
}
rejectInline = false;
number = "811";
findings = [manual, { ...local, fix: "Add a CLI flag." }];
await review();
assert.match(reviews.at(-1).body, /:v1 verification=/);
assert.equal(reviews.at(-1).comments.length, 2);

// Two completed rounds survive rewriting the branch. Ignore duplicate and foreign receipts.
number = "812";
for (const [i, own] of [true, true, false, true].entries()) {
  const key = String(i === 3 ? 0 : i).repeat(64);
  reviews.push({ number, viewerDidAuthor: own, state: "COMMENTED",
    body: "<!-- superplane-reviewer:v1 fixed=" + key + " -->" });
}
findings = [local];
await review();
const third = reviews.at(-1);
assert.match(third.body, /:v1 batch=/);
const thirdBatch = third.body.match(/batch=([a-f0-9]+)/)[1];
// Simulate interruption after the push and a subsequent force push.
const pushed = "6".repeat(40);
third.body += "\n<!-- superplane-reviewer:v1 pending=" + thirdBatch + " commit=" + pushed + " -->";
previousTips = [{ beforeCommit: { oid: pushed } }];
pr.head.sha = "9".repeat(40);
findings = [{ ...local, problem: "Defect after manual changes" }];
await review();
assert.match(reviews.at(-1).body, /:v1 verification=/);
assert.doesNotMatch(reviews.at(-1).body, /@superplaneagent/);
assert.equal(reviews.at(-1).comments.length, 1);

assert.ok(reviews.at(-1).body.includes("fixed=" + thirdBatch));
previousTips = [];
pr.head.sha = "7".repeat(40);
findings = [{ ...local, problem: "A later bug" }];
await review();
assert.match(reviews.at(-1).body, /:v1 verification=/);
assert.deepEqual(checkAdds, [], "reviews and retries do not add task checks");

// Recognize older fixes across intervening manual commits, then retain the count after a rebase.
number = "813";
function legacyReviews() {
  return ["1", "2", "3"].map(c => {
    const sha = c.repeat(40);
    const key = createHash("sha256").update(repo.full_name + "#" + number + ":" + sha).digest("hex");
    reviews.push({ number, viewerDidAuthor: true, state: "COMMENTED", commit: { oid: sha },
      body: `<!-- superplane-reviewer:v1 batch=${key} head=${sha} -->\n<!-- superplane-reviewer:v1 base=${base} -->` });
    return key;
  });
}
const legacy = legacyReviews().map(key => "a".repeat(40) + " " + key);
fixHistory = [pr.head.sha, legacy[0], head, legacy[1], head, legacy[2]];
findings = [local];
await review();
assert.match(reviews.at(-1).body, /:v1 verification=/);
fixHistory = [];
pr.head.sha = "4".repeat(40);
findings = [{ ...local, problem: "Another new defect" }];
await review();
assert.match(reviews.at(-1).body, /:v1 verification=/);

// The first upgraded review runs after the original commits have been rewritten.
const earlierTip = "a".repeat(40), laterTip = "b".repeat(40);
// The new target branch already contains all three fix commits.
pr.base.sha = "5".repeat(40);
number = String(Number(number) + 1);
const retargeted = legacyReviews();
oldHistory.set(pr.head.sha, retargeted);
await review();
for (const key of retargeted) assert.ok(reviews.at(-1).body.includes("fixed=" + key));
assert.match(reviews.at(-1).body, /:v1 verification=/);
oldHistory.set(pr.head.sha, []);
previousTips = [{ beforeCommit: { oid: earlierTip } }, { beforeCommit: { oid: laterTip } }];
for (const scenario of ["three fixes", "two fixes", "missing history"]) {
  number = String(Number(number) + 1);
  const keys = legacyReviews();
  reviews.at(-1).commit = null;
  oldHistory.set(earlierTip, [keys[0], keys[1], "f".repeat(64)]);
  oldHistory.set(laterTip, scenario === "three fixes" ? [keys[1], keys[2]] : [keys[1]]);
  if (scenario === "missing history") oldHistory.delete(laterTip);
  findings = [local];
  await review();
  const result = reviews.at(-1);
  assert.equal(result.comments.length, 1, scenario);
  if (scenario === "two fixes") {
    assert.match(result.body, /:v1 batch=/, "duplicate and unrelated trailers do not use a round");
    assert.equal((result.body.match(/:v1 fixed=/g) || []).length, 2);
    continue;
  }
  assert.match(result.body, /:v1 verification=/, scenario);
  if (scenario === "three fixes") {
    for (const key of keys) assert.ok(result.body.includes("fixed=" + key));
  }
}
