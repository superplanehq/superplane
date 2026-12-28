// Executed by the GitHub PR feedback runner, before and after the agent.
const fs = require("node:fs");
const path = require("node:path");
const { execFileSync } = require("node:child_process");
const { REPO, PR_NUMBER, PR_HEAD, REVIEW_ID, REVIEW_BATCH, REVIEW_SHA, SUPERPLANE_TASK_DIR } = process.env;
const pull = "repos/" + REPO + "/pulls/" + PR_NUMBER;
const endpoint = pull + "/reviews/" + REVIEW_ID;
const tag = "<!-- superplane-reviewer:v1 ";
const limit = 3;
const options = { encoding: "utf8", maxBuffer: 32 * 1024 * 1024 };
const git = (...args) => execFileSync("git", args, options).trimEnd();
const api = (...args) => JSON.parse(execFileSync("gh", ["api", ...args], options));
const finding = /^<!-- superplane-reviewer:v1 finding=(roborev-[a-f0-9]{24}) priority=P[012] head=([a-f0-9]{40}) -->$/m;

function pages(selection) {
  const [owner, name] = REPO.split("/");
  const query = `query($owner:String!, $name:String!, $number:Int!, $endCursor:String) {
    repository(owner:$owner, name:$name) {
      pullRequest(number:$number) { ${selection} }
    }
  }`;
  return api("graphql", "--paginate", "--slurp", "-f", "owner=" + owner, "-f", "name=" + name,
    "-F", "number=" + PR_NUMBER, "-f", "query=" + query).map(page => {
    if (page.errors) throw new Error("Cannot verify the pull request.");
    return page.data.repository.pullRequest;
  });
}

function currentPull() {
  const pr = api(pull);
  if (pr.state !== "open" || pr.draft !== false || pr.head.repo?.full_name !== pr.base.repo.full_name ||
      pr.head.sha !== REVIEW_SHA || pr.head.ref !== PR_HEAD || git("rev-parse", "HEAD") !== REVIEW_SHA) {
    throw new Error("The pull request no longer matches this review.");
  }
  return pr;
}

function reviewBudget() {
  const reviews = pages(`reviews(first:100, after:$endCursor) {
    pageInfo { hasNextPage endCursor }
    nodes { id viewerDidAuthor state body commit { oid } }
  }`).flatMap(pr => pr.reviews.nodes).filter(r => r.viewerDidAuthor && r.state !== "PENDING");
  const review = reviews.find(r => r.id === reviewID);
  if (!review || review.state !== "COMMENTED" || review.commit?.oid !== REVIEW_SHA ||
      review.body.split("\n")[0] !== tag + "batch=" + REVIEW_BATCH + " head=" + REVIEW_SHA + " -->") {
    throw new Error("Cannot verify the submitted SuperPlane review.");
  }
  const used = new Set();
  for (const r of reviews) {
    for (const [, key] of r.body.matchAll(/^<!-- superplane-reviewer:v1 fixed=([a-f0-9]{64}) -->$/gm)) used.add(key);
  }
  if (used.size >= limit || used.has(REVIEW_BATCH)) throw new Error("No automatic fix available for this review.");
  return { review, round: used.size + 1 };
}

function readThreads() {
  const results = pages(`
    closingIssuesReferences(first:5) { nodes { title body } }
    reviewThreads(first:100, after:$endCursor) {
      pageInfo { hasNextPage endCursor }
      nodes { isResolved isOutdated comments(first:1) {
        nodes { viewerDidAuthor body path line url pullRequestReview { id } }
      } }
    }`);
  const threads = [];
  for (const thread of results.flatMap(pr => pr.reviewThreads.nodes)) {
    const root = thread.comments.nodes[0];
    if (thread.isResolved || !root?.viewerDidAuthor) continue;
    const match = root.body.split("\n")[0].match(finding);
    if (match) threads.push({ ...root, id: match[1], head: match[2], outdated: thread.isOutdated });
  }
  return { threads, issues: results[0].closingIssuesReferences.nodes };
}

function eligibleFindings(review, threads) {
  const allowed = new Map();
  for (const [, id, file] of review.body.matchAll(/^<!-- superplane-reviewer:v1 auto=(roborev-[a-f0-9]{24}) path=([a-zA-Z0-9_-]+) -->$/gm)) {
    const decoded = Buffer.from(file, "base64url").toString();
    if (!protectedPath(decoded)) allowed.set(id, decoded);
  }
  const findings = threads.filter(t => t.pullRequestReview?.id === review.id && t.head === REVIEW_SHA &&
    !t.outdated && allowed.get(t.id) === t.path).map(({ path, line, body }) => ({ path, line, body }));
  // GitHub can reject inline positions. Only pass eligible sections of the fallback body.
  for (const body of review.body.split(/\n(?=<!-- superplane-reviewer:v1 finding=)/).slice(1)) {
    const match = body.match(finding);
    if (match && match[2] === REVIEW_SHA && allowed.has(match[1])) findings.push({ path: allowed.get(match[1]), body });
  }
  return findings;
}

function protectedPath(file) {
  return /(^|\/)(db|migrations|protos|\.superplane|\.github)\//i.test(file) ||
    /\.(proto|sql|graphql|ya?ml|json|toml|lock|mod|sum)$/i.test(file) ||
    /feature[_-]?flags?|experimental_features/i.test(file);
}

function changesContract(patch, test, file) {
  // A changed call can use a flag set declared outside the diff.
  const flagSets = new Set();
  if (!test && /^[+-].*\.\w+\s*\(/m.test(patch)) {
    const staged = git("cat-file", "blob", ":" + file);
    for (const [, name] of staged.matchAll(/\b(\w+)\s*:?=\s*[\w.]+\.(?:PersistentFlags|Flags)\(\)/g)) flagSets.add(name);
  }
  return patch.split("\n").some(line =>
    /^(Binary files |new file mode (?!100644))/.test(line) ||
    (!test && /^[+-]/.test(line) && (
      /\b(?:PersistentFlags|Flags)\(\)|\b(?:pflag|flag)\./.test(line) ||
      [...line.matchAll(/\b(\w+)\.\w+\s*\(/g)].some(([, name]) => flagSets.has(name)) ||
      /\b(?:feature_?flag|experimental_?feature)|\b(?:ALTER|CREATE|DROP) TABLE/i.test(line) ||
      /^[+-](?:func (?:\([^)]+\) )?[A-Z]|type [A-Z]|export (?:type|interface|function|class) )/.test(line)
    )));
}

function checkPatch(findings) {
  const files = new Set(findings.map(f => f.path));
  const directories = new Set([...files].map(file => path.dirname(file)));
  const diff = (...args) => git("diff", "--cached", "--no-renames", "--no-ext-diff", "--no-textconv", ...args);
  if (diff("--diff-filter=a", "--summary")) {
    throw new Error("File removals or mode changes need author review.");
  }
  const changed = diff("--name-only", "-z").split("\0").filter(Boolean);
  if (!changed.some(file => files.has(file))) throw new Error("No eligible finding was changed.");
  for (const file of changed) {
    const test = /(_test\.go|\.(test|spec)\.[jt]sx?)$/.test(file) && directories.has(path.dirname(file));
    if ((!files.has(file) && !test) || protectedPath(file)) {
      throw new Error("Automatic fix outside the permitted scope: " + file);
    }
    const patch = diff("--unified=0", "--", ":(literal)" + file);
    if (changesContract(patch, test, file)) throw new Error("A public contract, storage or feature change needs author review.");
  }
}

function updateReview(body) {
  execFileSync("gh", ["api", "-X", "PUT", endpoint, "--input", "-"], { ...options, input: JSON.stringify({ body }) });
}

// The feedback activity holds exclusive access to this PR. Reserve the batch before
// pushing, so a subsequent review can recover a lost response from the commit trailer.
function pushFix(review, round) {
  const tree = git("write-tree");
  git("commit", "-s", "-m", "fix: Address SuperPlane review findings", "-m", "SuperPlane-Review-Batch: " + REVIEW_BATCH);
  const sha = git("rev-parse", "HEAD");
  if (git("rev-list", "--parents", "-n", "1", sha) !== sha + " " + REVIEW_SHA || git("rev-parse", "HEAD^{tree}") !== tree) {
    throw new Error("The committed fix does not match the checked patch.");
  }
  const branch = "refs/heads/" + PR_HEAD;
  const body = review.body.replace(/\n<!-- superplane-reviewer:v1 pending=[a-f0-9]{64} commit=[a-f0-9]{40} -->$/, "");
  updateReview(body + "\n" + tag + "pending=" + REVIEW_BATCH + " commit=" + sha + " -->");
  try {
    git("push", "--force-with-lease=" + branch + ":" + REVIEW_SHA, "origin", "HEAD:" + branch);
  } catch (error) {
    const remote = api(pull).head.sha;
    if (remote !== sha) {
      if (remote === REVIEW_SHA) updateReview(body);
      throw error;
    }
  }
  updateReview(body + "\n" + tag + "fixed=" + REVIEW_BATCH + " -->");
  return round === limit;
}

function publish(review, findings) {
  const file = path.join(SUPERPLANE_TASK_DIR, "review-completion.md");
  if (!fs.lstatSync(file).isFile()) throw new Error("Missing fix summary.");
  const summary = fs.readFileSync(file, "utf8").trim();
  git("add", "-A");
  const parts = [summary];
  if (git("diff", "--cached", "--name-only", "-z")) {
    if (!summary) throw new Error("Empty fix summary.");
    checkPatch(findings);
    currentPull();
    const latest = reviewBudget();
    if (pushFix(latest.review, latest.round)) {
      const mention = process.env.REVIEW_MENTION;
      const guidance = /^@[a-zA-Z0-9-]+$/.test(mention)
        ? "Mention `" + mention + "` to address specific findings."
        : "Use the workspace review trigger to request a fix for specific findings.";
      parts.push("**Automatic fix limit reached**\n\nSuperPlane has completed 3 automatic fix rounds. Reviews will continue, but further changes require a request.\n\n" + guidance);
    }
  }
  if (!summary) return;
  try {
    const ids = new Set([...review.body.matchAll(/^<!-- superplane-reviewer:v1 result=(roborev-[a-f0-9]{24}) /gm)].map(m => m[1]));
    const links = readThreads().threads.filter(t => ids.has(t.id)).map(t => "- [" + t.id + "](" + t.url + ")");
    if (links.length) parts.push("### Open inline findings at publication\n\n" + links.join("\n"));
  } catch {
    parts.push("SuperPlane could not list the open inline findings. Check the original review.");
  }
  execFileSync("gh", ["pr", "comment", PR_NUMBER, "--repo", REPO, "--body-file", "-"], { ...options, input: parts.join("\n\n") });
}

if (!/^\d+$/.test(REVIEW_ID) || !/^[0-9a-f]{40}$/.test(REVIEW_SHA) || !/^[0-9a-f]{64}$/.test(REVIEW_BATCH)) {
  throw new Error("Invalid SuperPlane review identity.");
}
const pr = currentPull();
const reviewID = api(endpoint).node_id;
const { review } = reviewBudget();
const { threads, issues } = readThreads();
const findings = eligibleFindings(review, threads);
if (process.argv[2] === "prepare") {
  const [task, plan] = reviewContext ? JSON.parse(Buffer.from(reviewContext, "base64").toString()) : [];
  fs.writeFileSync(path.join(SUPERPLANE_TASK_DIR, "review-findings"), JSON.stringify({
    description: pr.body, task, plan, issues, findings,
  }));
} else if (process.argv[2] === "publish") {
  publish(review, findings);
}
