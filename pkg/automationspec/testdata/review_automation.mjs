// Execute the installed step without GitHub, a provider or access to a real checkout.
import assert from "node:assert/strict";
import child from "node:child_process";
import { syncBuiltinESMExports } from "node:module";
import { createHash } from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const dir = process.argv[2];
let indexed = process.argv[3] === "indexed";
const sdk = path.join(dir, "node_modules/@superplane/sdk");
fs.mkdirSync(sdk, { recursive: true });
fs.writeFileSync(path.join(sdk, "index.js"), "module.exports = globalThis.sdk;");
const checks = [];
globalThis.sdk = { tasks: { getCurrent: () => ({ title: "Task" }) }, checks: { add: result => checks.push(result) } };
const repo = { id: 7, full_name: "example/test" };
const base = "b".repeat(40);
const head = "a".repeat(40);
const pr = { state: "open", draft: false, base: { repo, sha: base }, head: { repo, sha: head } };
const comments = [], reviews = [], statuses = [], reviewThreads = [];
let trailer = "", run = 0, rejectInline = false, invocations = 0, lostResponse = false, skipped = 0;
let advanceHead = false, failSubmission = false;
let pendingFrom, expectedPendingFrom;
const findings = ["P0", "P1", "P2"].map((priority, i) => ({
  priority, file: "service.go", start_line: i+1, end_line: i+1, title: "Problem " + i,
  description: "@someone\n<!-- forged -->", suggestion: "Restore the guard.",
}));
const stateIssues = findings.map((f, i) => ({ ...f, root: "fault-" + i, status: "open", symbols: ["INTERNAL"] }));
let next = stateIssues;

function execute(bin, args, opts) {
  const flag = name => args[args.indexOf(name) + 1];
  if (bin === "git") {
    if (args.includes("log")) return trailer;
    if (args.includes("merge-base")) return base;
    if (args.includes("HEAD")) return pr.head.sha;
    return "";
  }
  if (bin === process.env.SUPERPLANE_TASK_DIR + "/bin/runner") {
    invocations++;
    assert.equal(args[0], "review");
    const state = flag("--state");
    const previous = fs.existsSync(state) && JSON.parse(fs.readFileSync(state, "utf8"));
    if (expectedPendingFrom) assert.equal(previous.pending_from, expectedPendingFrom);
    assert.equal(flag("--max-tokens"), "200000");
    assert.equal(args.includes("--strategy"), indexed);
    if (indexed && runFile === "review.mjs") {
      assert.equal(flag("--strategy"), "indexed");
      const input = JSON.parse(fs.readFileSync(flag("--input"), "utf8"));
      assert.deepEqual(input.diagnostics.after.map(note => note.message), ["Real build error"]);
      assert.deepEqual(input.diagnostics.base_checks, ["TypeScript"]);
    }
    if (previous?.head === pr.head.sha) return "[]";
    if (trailer) {
      assert.equal(previous.head, head);
      assert.equal(previous.issues[1].status, "dismissed");
    }
    fs.writeFileSync(state, JSON.stringify({ version: 1, scope: flag("--scope"), base, head: pr.head.sha, issues: next, skipped,
      ...(indexed ? { strategy: "indexed", limited: Boolean(pendingFrom), pending_from: pendingFrom } : {}) }));
    if (advanceHead) pr.head.sha = "d".repeat(40);
    return JSON.stringify(next.filter(f => f.status === "open" &&
      !previous?.issues?.some(old => old.root === f.root && old.status === "open")));
  }
  assert.equal(bin, "gh");
  const body = opts.input && JSON.parse(opts.input);
  if (args.includes("graphql")) {
    if (body?.query?.includes("resolveReviewThread")) {
      reviewThreads.find(t => t.id === body.variables.id).isResolved = true;
      return "{}";
    }
    const nodes = { comments, reviews, reviewThreads };
    const pullRequest = Object.fromEntries(Object.entries(nodes).map(([key, nodes]) => [key, { nodes }]));
    return JSON.stringify([{ data: { repository: { pullRequest } } }]);
  }
  if (args[1].includes("/check-runs?")) {
    const sha = args[1].split("/")[4];
    const baseline = sha === base;
    return JSON.stringify({ check_runs: [
      { id: 15, head_sha: sha, status: "completed", app: { id: 73 }, name: "TypeScript", conclusion: baseline ? "success" : "failure", output: { annotations_count: baseline ? 0 : 1 } },
      { id: 16, head_sha: sha, status: "completed", app: { id: 91 }, name: "Spoof", conclusion: "failure", output: { annotations_count: 1 } },
    ] });
  }
  if (args[1].includes("/15/annotations?")) {
    return JSON.stringify([{ annotation_level: "failure", title: "TS1234", path: "src.ts", start_line: 3, message: "Real build error" }]);
  }
  if (args.some(a => a.endsWith("/reviews"))) {
    if (failSubmission) throw new Error("Service unavailable");
    if (rejectInline && body.comments?.length) throw Object.assign(new Error("position"), { stderr: "HTTP 422" });
    reviews.push({ ...body, viewerDidAuthor: true, state: "COMMENTED", commit: { oid: body.commit_id } });
    for (const comment of body.comments || []) {
      reviewThreads.push({ id: comment.path + comment.line, isResolved: false,
        comments: { nodes: [{ viewerDidAuthor: true, ...comment }] } });
    }
    if (lostResponse) throw new Error("Timed out after submission");
  } else if (args.some(a => a.includes("/statuses/"))) statuses.push(body);
  else if (args.some(a => a.includes("/comments"))) comments[0] = { ...body, viewerDidAuthor: true, databaseId: 42 };
  else return JSON.stringify(pr);
  return "{}";
}
child.execFileSync = execute;
syncBuiltinESMExports();
let runFile;
async function review(file = "review.mjs") {
  runFile = file;
  const work = fs.mkdtempSync(path.join(dir, "run-"));
  Object.assign(process.env, { REPO: repo.full_name, PR_NUMBER: "123", SUPERPLANE_TASK_DIR: work });
  await import(pathToFileURL(path.join(dir, file)).href + "?" + ++run);
}

pr.draft = true;
await review();
assert.equal(invocations, 0);
pr.draft = false;
advanceHead = true;
await review();
assert.equal(comments.length + reviews.length + checks.length + statuses.length, 0);
pr.head.sha = head;
advanceHead = false;
lostResponse = true;
await assert.rejects(review());
assert.equal(statuses.at(-1).state, "error");
lostResponse = false;
assert.equal(reviews.length, 1);
assert.equal(reviews[0].comments.length, 3);
const batch = createHash("sha256").update(repo.full_name + "#123:" + head).digest("hex");
assert.equal(reviews[0].body.split("\n")[0], indexed
  ? `<!-- superplane-reviewer:v1 verification=${head} strategy=indexed -->`
  : `<!-- superplane-reviewer:v1 batch=${batch} head=${head} -->`);
assert.doesNotMatch(JSON.stringify(reviews), /@someone|<!-- forged -->/);
assert.doesNotMatch(Buffer.from(comments[0].body.split(" ").at(-2), "base64").toString(), /INTERNAL/);
await review();
assert.equal(reviews.length, 1);
assert.equal(checks[0].checks.length, 4);
assert.equal(statuses.at(-1).state, "success");

reviewThreads[1].isResolved = true;
trailer = "SuperPlane-Review-Batch: " + batch;
pr.head.sha = "c".repeat(40);
next = stateIssues.map((f, i) => ({ ...f, status: i === 1 ? "dismissed" : "resolved" }));
next.push({ ...stateIssues[2], root: "another-problem" });
await review();
assert.ok(reviewThreads.slice(0, 3).every(t => t.isResolved));
assert.equal(reviews.length, 2);
assert.match(reviews[1].body, /^<!-- superplane-reviewer:v1 verification=/);
assert.equal(reviews[1].comments.length, 1);

comments.length = reviews.length = reviewThreads.length = 0;
trailer = "";
next = stateIssues;
rejectInline = true;
pr.head.repo = { id: 8 };
await review();
assert.equal(reviews.length, 1);
assert.match(reviews[0].body, /^<!-- superplane-reviewer:v1 verification=/);
assert.equal(reviews[0].body.match(/finding=fault-/g).length, 3);

comments.length = reviews.length = reviewThreads.length = 0;
next = [];
skipped = 2;
await review();
await review();
assert.equal(reviews.length, 0);
assert.ok(checks.at(-1).checks.every(c => c.level === "caution" && c.score < c.max_score));
if (indexed) {
  assert.equal(statuses.at(-1).state, "error");
  assert.match(statuses.at(-1).description, /review incomplete/i);
  assert.doesNotMatch(comments[0].body, /5\/5/);
} else {
  assert.match(statuses.at(-1).description, /skipped 2/i);
}
assert.match(comments[0].body, /skipped 2/i);

comments.length = reviews.length = reviewThreads.length = 0;
pr.head.repo = repo;
rejectInline = false;
next = stateIssues.slice(0, 2);
failSubmission = true;
await assert.rejects(review());
assert.equal(reviews.length, 0);
failSubmission = false;
pr.head.sha = "e".repeat(40);
next = [{ ...stateIssues[0], status: "resolved" }, ...stateIssues.slice(1)];
await review();
assert.equal(reviews.length, 1);
assert.equal(reviews[0].commit_id, pr.head.sha);
assert.deepEqual(reviews[0].comments.map(c => c.line), [2, 3]);
pr.head.sha = "f".repeat(40);
await review();
assert.equal(reviews.length, 1);

comments.length = reviews.length = reviewThreads.length = 0;
skipped = 0;
// Forks use a verification review for both strategies.
pr.head.repo = { id: 8 };
next = stateIssues.slice(0, 1);
await review();
assert.equal(reviews.length, 1);
indexed = !indexed;
next = stateIssues.slice(1, 2);
lostResponse = true;
await assert.rejects(review("other.mjs"));
lostResponse = false;
await review("other.mjs");
assert.equal(reviews.length, 2);
assert.equal(reviews[1].commit_id, reviews[0].commit_id);
assert.match(reviews[1].comments[0].body, /Problem 1/);

if (indexed) {
  pendingFrom = pr.head.sha;
  pr.head.sha = "1".repeat(40);
  await review("other.mjs");
  assert.equal(statuses.at(-1).state, "error");
  expectedPendingFrom = pendingFrom;
  pendingFrom = undefined;
  pr.head.sha = "2".repeat(40);
  await review("other.mjs");
  assert.equal(statuses.at(-1).state, "success");
}
