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
const cursorPatch = "diff --git a/service.go b/service.go\n@@ -3 +3 @@\n-old\n+new\n";
const sdk = path.join(dir, "node_modules/@superplane/sdk");
fs.mkdirSync(sdk, { recursive: true });
fs.writeFileSync(path.join(sdk, "index.js"), "module.exports = globalThis.sdk;");
const checks = [], reviews = [], threads = [];
const taskChecks = new Map();
let deniedStatuses = 0;
globalThis.sdk = { checks: {
  add: result => {
    checks.push(result);
    for (const check of result.checks) taskChecks.set(check.key, check);
  },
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
  fix: "Restore the guard.", topic: "security",
}));
let route = { harness: "codex", source: "integration", model: "custom-test-model" };
let findings = [...issues, issues[0]], invocations = 0, run = 0, usage = [];
let mode, trailer = "", rejectInline = false;

function execute(bin, args, opts) {
  if (bin === "git") {
    if (args.includes("log")) return trailer;
    if (args.includes("merge-base")) return pr.base.sha;
    if (args.includes("diff")) return args.includes("--name-only") ? "service.go\0" : cursorPatch;
    if (args.includes("rev-parse")) return pr.head.sha;
    return "";
  }
  if (bin === process.execPath) {
    invocations++;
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
    assert.deepEqual(args.slice(0, 2), ["--kill-after=10s", route.harness === "openrouter" ? "20m" : "10m"]);
    const flag = name => args[args.indexOf(name) + 1];
    assert.equal(flag("--agent"), ({ codex: "codex", "claude-code": "claude-code", openrouter: "opencode" })[route.harness]);
    assert.equal(flag("--model"), route.harness === "openrouter" ? "openrouter/" + route.model : route.model);
    assert.equal(flag("--reasoning"), "high");
    assert.equal(flag("--min-severity"), "medium");
    for (const key of ["GH_TOKEN", "GITHUB_TOKEN", "SUPERPLANE_RUNNER_TOKEN"]) assert.equal(opts.env[key], undefined);
    if (route.harness === "codex") assert.equal(opts.env.CODEX_API_KEY, "sk-fixturereviewkey");
    if (mode === "advance") pr.head.sha = "d".repeat(40);
    if (mode === "malformed") return "No result";
    if (mode === "timeout") {
      const stdout = JSON.stringify({type: "step_finish", part: {type: "step-finish"}});
      throw Object.assign(new Error("provider diagnostic"), { status: 124, stdout });
    }
    const doc = { schema_version: 4, verdict: findings.length ? "fail" : "pass", findings };
    if (route.harness === "claude-code") return JSON.stringify({ type: "result", structured_output: doc, usage: { input_tokens: 20, output_tokens: 8 } });
    if (route.harness === "openrouter") return JSON.stringify({ type: "text", part: { type: "text", text: JSON.stringify(doc) } });
    return [
      { type: "item.completed", item: { type: "agent_message", text: JSON.stringify(doc) } },
      { type: "turn.completed", usage: { input_tokens: 20, cached_input_tokens: 5, output_tokens: 8, reasoning_output_tokens: 3 } },
    ].map(JSON.stringify).join("\n");
  }
  assert.equal(bin, "gh");
  const body = opts.input && JSON.parse(opts.input);
  if (args.includes("graphql")) {
    const prNumber = args.find(arg => arg.startsWith("number=")).split("=")[1];
    const pullRequest = { reviews: { nodes: reviews.filter(r => r.number === prNumber) },
      reviewThreads: { nodes: threads.filter(t => t.number === prNumber) } };
    return JSON.stringify([{ data: { repository: { pullRequest } } }]);
  }
  if (args.some(a => a.endsWith("/reviews"))) {
    const prNumber = args[3].split("/").at(-2);
    if (rejectInline && body.comments) throw Object.assign(new Error("position"), { stderr: "HTTP 422" });
    reviews.push({ ...body, number: prNumber, viewerDidAuthor: true, state: "COMMENTED", commit: { oid: body.commit_id } });
    for (const comment of body.comments || []) {
      threads.push({ number: prNumber, comments: { nodes: [{ viewerDidAuthor: true, body: comment.body }] } });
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
exports.ensureOpenCodeModelCatalog = () => "bundled";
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

function openFindings() {
  return Object.fromEntries([...taskChecks.values()].flatMap(check => {
    const match = check.reason.match(/Open findings: (\d+)\./);
    return match ? [[check.key, Number(match[1])]] : [];
  }));
}

pr.draft = true;
await review();
assert.equal(invocations, 0);
pr.draft = false;

mode = "advance";
await review();
assert.equal(reviews.length + checks.length, 0);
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
assert.deepEqual(openFindings(), {
  "code-review-confidence": 3, "code-review-correctness": 0, "code-review-security": 3, "code-review-performance": 0,
}, "a retry preserves finding categories");

// Re-anchor a confirmed outdated finding. Keep a live finding without duplicating it.
threads[0].isOutdated = true;
threads[1].isResolved = true;
pr.head.sha = "c".repeat(40);
trailer = "SuperPlane-Review-Batch: " + batch;
findings = [...issues, { ...issues[1], topic: "performance", problem: "New defect", start_line: 6, end_line: 6 }];
mode = "lost";
await assert.rejects(review());
assert.equal(reviews.length, 2);
assert.match(reviews[1].body, /^<!-- superplane-reviewer:v1 verification=/);
assert.deepEqual(reviews[1].comments.map(c => c.line).sort(), [2, 6], "only the outdated and new findings get a comment");
mode = undefined;
await review();
assert.equal(reviews.length, 2);
assert.deepEqual(openFindings(), {
  "code-review-confidence": 3, "code-review-correctness": 0, "code-review-security": 2, "code-review-performance": 1,
}, "a retry includes the retained live finding and excludes the resolved finding");

// Invalid inline positions fall back to the review body. Forks never autofix.
pr.head.sha = "e".repeat(40);
pr.head.repo = { id: 8 };
trailer = "";
rejectInline = true;
findings = [{ ...issues[2], topic: undefined, problem: "Fork finding" }];
mode = "lost";
await assert.rejects(review());
mode = undefined;
await review();
assert.equal(reviews.length, 3);
assert.match(reviews[2].body, /^<!-- superplane-reviewer:v1 verification=/);
assert.match(reviews[2].body, /finding=[a-z0-9-]+ priority=P1/);
assert.deepEqual(openFindings(), {
  "code-review-confidence": 1, "code-review-correctness": 1, "code-review-security": 0, "code-review-performance": 0,
}, "a retry also recovers findings published in the review body");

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
await review();
assert.equal(invocations, afterCleanSubmission, "a clean review is recovered after GitHub accepts it");
assert.equal(reviews.length, 4);

pr.head.sha = "1".repeat(40);
route = { harness: "openrouter", source: "hosted", model: "openai/test" };
await review();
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
const beforeTimeout = checks.length;
await assert.rejects(review(), /RoboRev timed out after 20 minutes using opencode/);
assert.equal(checks.length, beforeTimeout, "an incomplete review does not record a completed check");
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
const cursorTask = await review();
assert.deepEqual(reviews.at(-1).comments.map(c => [c.path, c.line]), [["service.go", 3]]);
assert.match(reviews.at(-1).comments[0].body, /Grok Build · P1/);
assert.doesNotMatch(JSON.stringify(reviews.at(-1)), /fixture-proxy-credential/);
assert.equal(openFindings()["code-review-confidence"], 1);
assert.equal(JSON.parse(fs.readFileSync(path.join(cursorTask, "cursor_usage.json"))).usage.input_tokens, 20);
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
assert.equal(openFindings()["code-review-confidence"], 1, "recovery excludes findings from the old comparison");

// A second pull request can share both revisions and still needs its own result.
number = "124";
await review();
assert.equal(reviews.length, beforeRetargetedFindings + 2);
assert.equal(reviews.at(-1).number, "124");
assert.match(taskChecks.get("code-review-confidence").reason, /PR #124 /);
await review();
number = "123";
await review();
assert.equal(invocations, before + 2, "a completed comparison for this pull request is reused");

// A comparison with only existing threads must still restore its scores after a clean review.
const reusedBase = "6".repeat(40);
pr.base.sha = reusedBase;
const beforeExistingThreads = threads.length;
await review();
assert.equal(threads.length, beforeExistingThreads, "existing threads are not duplicated");
assert.equal(taskChecks.get("code-review-security").score, 1);
pr.base.sha = "7".repeat(40);
findings = [];
await review();
assert.equal(taskChecks.get("code-review-security").score, 5);

pr.base.sha = reusedBase;
const beforeReuse = { invocations, reviews: reviews.length };
await review();
assert.equal(invocations, beforeReuse.invocations, "returning to a completed comparison skips the model");
assert.equal(reviews.length, beforeReuse.reviews, "returning to a completed comparison skips publication");
assert.equal(taskChecks.get("code-review-security").score, 1, "the reused comparison restores its score");
assert.equal(openFindings()["code-review-confidence"], 1);
