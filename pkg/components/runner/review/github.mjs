import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { createRequire } from "node:module";
import path from "node:path";
import fs from "node:fs";

const { REPO: repo, PR_NUMBER: number, SUPERPLANE_TASK_DIR: dir } = process.env;
const { redactSensitiveText } = createRequire(path.join(dir, "review.js"))("./activity_stream.js");

// SDK callers can change directories. Standalone scripts can supply their
// own checkout without the runner's launch directory or MCP bundle.
function primaryCheckout() {
  const cwd = path.join(dir, "task_cwd");
  const root = fs.existsSync(cwd) && fs.readFileSync(cwd, "utf8").trim();
  const checkout = path.join(root || dir, "repo");
  return fs.existsSync(checkout) ? fs.realpathSync(checkout) : path.resolve("repo");
}

export const checkoutPath = primaryCheckout();
const pull = "repos/" + repo + "/pulls/" + number;
const options = { encoding: "utf8", maxBuffer: 32 * 1024 * 1024, stdio: ["pipe", "pipe", "pipe"] };
const git = (...args) => execFileSync("git", ["-C", checkoutPath, ...args], options).replace(/\n$/, "");

function api(endpoint, body) {
  const args = body ? ["-X", "POST", endpoint, "--input", "-"] : [endpoint];
  return JSON.parse(execFileSync("gh", ["api", ...args], { ...options, input: JSON.stringify(body) }));
}

export function current({ head, target }) {
  const pr = api(pull);
  return pr.state === "open" && !pr.draft && pr.head.sha === head && pr.base.sha === target;
}

// A later run can own the same commit. Verify the active check immediately
// before writing, including retries after a rejected batch.
function requireActiveReview(revision) {
  if (!current(revision)) throw new Error("Review revision changed.");
  const run = process.env.REVIEW_RUN_ID;
  // Only the check publisher supplies these two values. Standalone
  // reviews still have to match the live PR head and base above.
  if (!run && !process.env.REVIEW_HEAD) return;
  if (!run) throw new Error("Review revision has no run ID.");
  const name = "SuperPlane / Code review";
  const endpoint =
    "repos/" +
    repo +
    "/commits/" +
    revision.head +
    "/check-runs?filter=all&per_page=100&check_name=" +
    encodeURIComponent(name);
  const pages = JSON.parse(execFileSync("gh", ["api", endpoint, "--paginate", "--slurp"], options));
  const active = pages.some((page) =>
    page.check_runs.some((check) => {
      // GitHub can retain the previous conclusion when a retry updates a
      // completed check. The pending title and run URL change together.
      const retry = check.status === "completed" && check.output?.title === "SuperPlane is reviewing this commit.";
      if (
        check.head_sha !== revision.head ||
        check.name !== name ||
        (check.status !== "in_progress" && !retry) ||
        !check.details_url
      )
        return false;
      const url = new URL(check.details_url);
      return url.pathname.endsWith("/runs/" + run) || url.searchParams.get("run") === run;
    }),
  );
  if (!active) throw new Error("Review revision has no active check for this run.");
}

export function comparison() {
  const head = git("rev-parse", "HEAD");
  const target = api(pull).base.sha;
  if (!current({ head, target }) || (process.env.REVIEW_HEAD && process.env.REVIEW_HEAD !== head)) {
    throw new Error("Review revision changed.");
  }
  git("remote", "set-url", "--push", "origin", "disabled://read-only");
  const refs = [target, "pull/" + number + "/head"];
  git("fetch", "-q", "--no-tags", "--depth=200", "origin", ...refs);
  let base;
  try {
    base = git("merge-base", target, head);
  } catch {
    git("fetch", "-q", "--no-tags", "--unshallow", "origin", ...refs);
    base = git("merge-base", target, head);
  }
  return { head, target, base };
}

function resolvedByReviewer(thread, root) {
  return (
    thread.isResolved &&
    root.author?.login &&
    thread.resolvedBy?.login?.replace(/\[bot\]$/, "") === root.author.login.replace(/\[bot\]$/, "")
  );
}

// GitHub does not identify who reopened a thread. Remove this marker only
// when we reopen it ourselves, so an external reopen survives later fixes.
const resolutionMarker = "\n<!-- superplane-reviewer:v1 resolved -->";

// Track only roots written by this installation. Keep human dismissals across pushes.
export function threads() {
  const query =
    "query($owner:String!, $name:String!, $number:Int!, $endCursor:String) {" +
    "repository(owner:$owner,name:$name){pullRequest(number:$number){reviewThreads(first:100,after:$endCursor){" +
    "pageInfo{hasNextPage endCursor} nodes{id isResolved resolvedBy{login} comments(first:1){nodes{" +
    "viewerDidAuthor author{login} body path line originalLine originalCommit{oid}}}}}}}}";
  const [owner, name] = repo.split("/");
  const result = execFileSync(
    "gh",
    [
      "api",
      "graphql",
      "--paginate",
      "--slurp",
      "-f",
      "owner=" + owner,
      "-f",
      "name=" + name,
      "-F",
      "number=" + number,
      "-f",
      "query=" + query,
    ],
    options,
  );
  const prior = [];
  for (const page of JSON.parse(result)) {
    for (const thread of page.data.repository.pullRequest.reviewThreads.nodes) {
      const root = thread.comments.nodes[0];
      if (!root?.viewerDidAuthor) continue;
      const verification =
        root.body.match(/\n<!-- superplane-reviewer:v1 verified=[a-f0-9]{40} -->$/)?.[0] ?? "";
      const match = root.body.match(
        /^<!-- superplane-reviewer:v1 finding=(roborev-[a-f0-9]{24}) priority=(P[0-3]) head=([a-f0-9]{40}) -->\r?\n/,
      );
      if (!match || root.originalCommit?.oid !== match[3]) continue;
      prior.push({
        id: match[1],
        priority: match[2],
        head: match[3],
        thread: thread.id,
        file: root.path,
        line: root.line ?? root.originalLine,
        originalLine: root.originalLine,
        anchored: anchor.test(root.body),
        body: root.body.slice(0, root.body.length - verification.length),
        verification,
        resolved: thread.isResolved,
        reopened: !thread.isResolved && root.body.includes(resolutionMarker),
        fixed: thread.isResolved ? resolvedByReviewer(thread, root) : Boolean(verification),
      });
    }
  }
  return prior;
}

function patch(from, to, file) {
  return git(
    "--literal-pathspecs",
    "diff",
    "--no-ext-diff",
    "--no-textconv",
    "--no-color",
    "--no-renames",
    "--unified=0",
    from,
    to,
    "--",
    file,
  );
}

function changes(from, to, file) {
  const diff = patch(from, to, file);
  const lines = [];
  let next, previous;
  for (const row of diff.split("\n")) {
    const range = row.match(/^@@ -(\d+)(?:,\d+)? \+(\d+)/);
    if (range) {
      previous = Number(range[1]);
      next = Number(range[2]);
      continue;
    }
    if (next && row.startsWith("+")) lines.push({ line: next++, text: row.slice(1), change: "added" });
    if (previous && row.startsWith("-"))
      lines.push({ line: previous++, text: row.slice(1), change: "removed" });
  }
  return lines;
}

export function sameTree(from, to) {
  if (from === to) return true;
  try {
    git("diff", "--quiet", "--no-ext-diff", "--no-textconv", from, to);
    return true;
  } catch {
    // Different trees or missing history cannot prove a revert.
    return false;
  }
}

export function includedInBase(item, base) {
  // Compare the original anchor. A cherry-pick can carry the same line
  // into the base without carrying the original commit.
  if (!item.originalLine) return false;
  try {
    return !changes(base, item.head, item.file).some((c) => c.change === "added" && c.line === item.originalLine);
  } catch {
    // Missing history cannot prove that the base already contains the defect.
    return false;
  }
}

// Keep only line numbers, and share each file diff within this review step.
export function reviewDiff(revision) {
  const files = new Map();
  return (file) => {
    if (!files.has(file)) {
      const lines = { added: new Set(), removed: new Set() };
      for (const { change, line } of changes(revision.base, revision.head, file)) lines[change].add(line);
      files.set(file, lines);
    }
    return files.get(file);
  };
}

function ensureCommit(parent) {
  try {
    git("cat-file", "-e", parent + "^{commit}");
  } catch {
    // A force-push can remove the original commit from the PR history.
    git("fetch", "-q", "--no-tags", "--depth=1", "origin", parent);
  }
}

// Use the cumulative diff to HEAD so a reverted intermediate fix cannot be cited.
export function evidence(prior, head) {
  const refs = [];
  const parents = new Set(prior.filter((p) => !p.resolved && p.head !== head).map((p) => p.head));
  for (const parent of parents) {
    try {
      ensureCommit(parent);
      const files = git("diff", "--name-only", "--no-renames", "-z", parent, head)
        .split("\0")
        .filter(Boolean);
      const near = new Set(prior.filter((p) => p.head === parent).map((p) => p.file));
      files.sort((a, b) => Number(near.has(b)) - Number(near.has(a)));
      let budget = 48000 / parents.size;
      for (const file of files.slice(0, 50)) {
        for (const { line, text: source, change } of changes(parent, head, file)) {
          const text = source.length > 500 ? source.slice(0, 250) + "…" + source.slice(-250) : source;
          if (!text.trim() || text.length + file.length + 120 > budget) continue;
          refs.push({ ref: "L" + (refs.length + 1), parent, file, line, text, change });
          budget -= text.length + file.length + 120;
        }
      }
    } catch {
      console.error("Previous changes unavailable. Keep unverified threads open.");
    }
  }
  return refs;
}

// Change only the marker and the badge. Leave the original explanation intact.
function withPriority(item, priority) {
  if (priority === item.priority) return item.body;
  return item.body
    .replace("priority=" + item.priority, "priority=" + priority)
    .replace(/^(<img [^>]+>|\*\*RoboRev · P[0-3]\*\*|!\[P[0-3]\]\([^)]+\))/m, (badge) =>
      badge.replaceAll(item.priority, priority),
    );
}

// A verified open defect can survive edits to its added lines. A deleted
// guard must still match the exact base line, even after a rebase.
function mappedRange(hunks, line, change) {
  let offset = 0;
  for (const [start, removed, replacement, added] of hunks) {
    if (start > line || (start === line && !removed)) break;
    if (line < start + removed) {
      return change === "added" ? [replacement, replacement + added] : [0, 0];
    }
    offset += added - removed;
  }
  return [line + offset, line + offset + 1];
}

const anchor = /\n<!-- superplane-reviewer:v1 anchor=(added|removed):([a-f0-9]{40}):(\d+):([a-f0-9]+) -->/;
function lineEdits(from, to, file) {
  const ranges = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/gm;
  return Array.from(patch(from, to, file).matchAll(ranges), ([, start, removed, next, added]) => [
    Number(start), Number(removed ?? 1), Number(next), Number(added ?? 1),
  ]);
}

function exactRenames(from, to) {
  const fields = git("diff", "--name-status", "-z", "--find-renames=100%", "--diff-filter=R", from, to).split("\0");
  const renamed = new Map();
  for (let i = 0; i + 2 < fields.length; i += 3) renamed.set(fields[i + 1], fields[i + 2]);
  return renamed;
}

export function reviewAnchors(revision, diff) {
  const history = new Map();
  return (item) => {
    const match = item.body.match(anchor);
    if (!match) return undefined;
    const [, change, commit, original, path] = match;
    const file = Buffer.from(path, "hex").toString();
    const side = change === "removed" ? revision.base : revision.head;
    const line = Number(original);
    if (commit === side) return diff(file)[change].has(line);

    const key = commit + ":" + side;
    if (!history.has(key)) {
      ensureCommit(commit);
      history.set(key, { edits: new Map() });
    }
    const entry = history.get(key);
    if (!entry.edits.has(file)) entry.edits.set(file, lineEdits(commit, side, file));
    const [start, end] = mappedRange(entry.edits.get(file), line, change);
    if (start === end) {
      entry.renames ??= exactRenames(commit, side);
      const renamed = entry.renames.get(file);
      return !!renamed && diff(renamed)[change].has(line);
    }
    const lines = diff(file)[change];
    for (let i = start; i < end; i++) {
      if (lines.has(i)) return true;
    }
    return false;
  };
}

function readThread(item) {
  // Recheck ownership and resolution immediately before publication.
  const result = api("graphql", {
    query:
      "query($id:ID!){node(id:$id){... on PullRequestReviewThread{isResolved resolvedBy{login} comments(first:1){nodes{id body author{login} viewerDidAuthor viewerCanUpdate}}}}}",
    variables: { id: item.thread },
  });
  return result.data?.node;
}

export function updateThread(revision, item, fixed, active = {}) {
  const live = readThread(item);
  const root = live?.comments.nodes[0];
  if (!root?.viewerDidAuthor || root.body !== item.body + item.verification) {
    if (fixed) console.warn("Skipped resolution for", item.id, "because the original comment changed or is unavailable.");
    return;
  }
  requireActiveReview(revision);
  // Only undo a resolution made by this bot. A human dismissal wins.
  if (live.isResolved && (fixed || !resolvedByReviewer(live, root))) return;
  let body = fixed
    ? item.body + "\n<!-- superplane-reviewer:v1 verified=" + revision.head + " -->"
    : withPriority(item, active.priority ?? item.priority);
  if (fixed && !root.viewerCanUpdate) {
    console.warn("Skipped resolution for", item.id, "because the reviewer cannot edit its comment.");
    return;
  }
  if (fixed && item.reopened) console.warn("Skipped resolution for", item.id, "because someone reopened it.");
  if (fixed && !item.reopened) {
    // GitHub Apps can report both viewer flags as false on human PRs. Confirm the mutation instead.
    setResolved(item.thread, true);
    const latest = readThread(item)?.comments.nodes[0];
    if (latest?.id !== root.id || latest.body !== root.body) return;
    requireActiveReview(revision);
    return editComment(root, body.replace("\n", resolutionMarker + "\n"));
  }
  if (live.isResolved) body = body.replace(resolutionMarker, "");
  if (!fixed && (item.fixed || active.change)) body = body.replace(anchor, "");
  if (active.change) {
    const commit = active.change === "removed" ? revision.base : revision.head;
    const file = Buffer.from(active.file).toString("hex");
    const marker = `<!-- superplane-reviewer:v1 anchor=${active.change}:${commit}:${active.line}:${file} -->`;
    body = body.replace("\n", "\n" + marker + "\n");
  }
  const changed = body !== root.body;
  if (changed) {
    if (!root.viewerCanUpdate) throw new Error("Cannot update the review discussion.");
    editComment(root, body);
  }
  if (!live.isResolved) return;
  if (changed) {
    const latest = readThread(item);
    if (!latest || !resolvedByReviewer(latest, root)) return;
    requireActiveReview(revision);
  }
  setResolved(item.thread, false);
}

function editComment(root, body) {
  const update = api("graphql", {
    query:
      "mutation($id:ID!,$body:String!){updatePullRequestReviewComment(input:{pullRequestReviewCommentId:$id,body:$body}){pullRequestReviewComment{id}}}",
    variables: { id: root.id, body },
  });
  if (update.data?.updatePullRequestReviewComment?.pullRequestReviewComment?.id !== root.id)
    throw new Error("Review comment update could not be confirmed.");
}

function setResolved(id, resolved) {
  const action = resolved ? "resolveReviewThread" : "unresolveReviewThread";
  const response = api("graphql", {
    query: "mutation($id:ID!){" + action + "(input:{threadId:$id}){thread{id isResolved}}}",
    variables: { id },
  });
  const thread = response.data?.[action]?.thread;
  if (thread?.id !== id || thread.isResolved !== resolved) throw new Error("Review thread update failed.");
}

export function safe(value) {
  return redactSensitiveText(value)
    .replaceAll("&", "&amp;")
    .replaceAll("@", "&#64;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replace(/[\\\x60*_\[\]~|]/g, "\\$&")
    .replace(/\s+/g, " ")
    .trim();
}

function comment(f, head) {
  const marker =
    "<!-- superplane-reviewer:v1 finding=" + f.id + " priority=" + f.priority + " head=" + head + " -->";
  const assets =
    "https://raw.githubusercontent.com/superplanehq/superplane/main/pkg/components/runner/review/assets";
  const badge = `<img src="${assets}/${f.priority}.svg" alt="${f.priority}" width="30" height="18" align="absmiddle">`;
  return {
    path: f.file,
    line: f.line,
    side: "RIGHT",
    body: [marker, badge + "&nbsp; **" + safe(f.title) + "**", safe(f.problem)].join("\n\n"),
  };
}

// The wording from collection and the published explanation can differ.
export function matches(t, f) {
  if (t.id === f.id) return true;
  if (t.file !== f.file || t.line !== f.line) return false;
  if (t.body.endsWith("**RoboRev · " + t.priority + "**\n\n" + safe(f.problem))) return true;
  return Boolean(f.title) && t.body.endsWith(" **" + safe(f.title) + "**\n\n" + safe(f.problem));
}

export function identity({ file, line, problem }) {
  return (
    "roborev-" +
    createHash("sha256")
      .update(JSON.stringify([file, line, problem.trim()]))
      .digest("hex")
      .slice(0, 24)
  );
}

export function submit(revision, findings) {
  if (!findings.length) return [];
  requireActiveReview(revision);
  const comments = findings.map((f) => comment(f, revision.head));
  try {
    api(pull + "/reviews", { commit_id: revision.head, event: "COMMENT", comments });
    return [];
  } catch (error) {
    // A lost response may hide an accepted submission. Never retry an unconfirmed write.
    const live = threads();
    const missing = findings.filter((f) => !live.some((t) => matches(t, f)));
    if (!missing.length) return [];
    if (!String(error.stderr).includes("HTTP 422")) throw error;
    if (missing.length === 1 && findings.length === 1) return missing;
    const mid = Math.ceil(missing.length / 2);
    return [...submit(revision, missing.slice(0, mid)), ...submit(revision, missing.slice(mid))];
  }
}
