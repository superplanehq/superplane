import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { createRequire } from "node:module";
import path from "node:path";

const { REPO: repo, PR_NUMBER: number, SUPERPLANE_TASK_DIR: dir } = process.env;
const { redactSensitiveText } = createRequire(path.join(dir, "review.js"))("./activity_stream.js");
const pull = "repos/" + repo + "/pulls/" + number;
const options = { encoding: "utf8", maxBuffer: 32 * 1024 * 1024, stdio: ["pipe", "pipe", "pipe"] };
const git = (...args) => execFileSync("git", ["-C", "repo", ...args], options).replace(/\n$/, "");

function api(endpoint, body) {
  const args = body ? ["-X", "POST", endpoint, "--input", "-"] : [endpoint];
  return JSON.parse(execFileSync("gh", ["api", ...args], { ...options, input: JSON.stringify(body) }));
}

export function current({ head, target }) {
  const pr = api(pull);
  return pr.state === "open" && !pr.draft && pr.head.sha === head && pr.base.sha === target;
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

// Track only roots written by this installation. Keep human dismissals across pushes.
export function threads() {
  const query =
    "query($owner:String!, $name:String!, $number:Int!, $endCursor:String) {" +
    "repository(owner:$owner,name:$name){pullRequest(number:$number){reviewThreads(first:100,after:$endCursor){" +
    "pageInfo{hasNextPage endCursor} nodes{id isResolved resolvedBy{login} comments(first:1){totalCount nodes{" +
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
      if (
        thread.isResolved &&
        root.author?.login &&
        thread.resolvedBy?.login?.replace(/\[bot\]$/, "") === root.author.login.replace(/\[bot\]$/, "")
      )
        continue;
      const match = root.body.match(
        /^<!-- superplane-reviewer:v1 finding=(roborev-[a-f0-9]{24}) priority=(P[012]) head=([a-f0-9]{40}) -->\r?\n/,
      );
      if (!match || root.originalCommit?.oid !== match[3]) continue;
      prior.push({
        id: match[1],
        priority: match[2],
        head: match[3],
        thread: thread.id,
        file: root.path,
        line: root.line ?? root.originalLine,
        body: root.body,
        resolved: thread.isResolved,
        eligible: thread.comments.totalCount === 1,
      });
    }
  }
  return prior;
}

function changes(from, to, file) {
  const diff = git(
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

export function additions(from, to, file) {
  return new Set(
    changes(from, to, file)
      .filter((c) => c.change === "added")
      .map((c) => c.line),
  );
}

// Use the cumulative diff to HEAD so a reverted intermediate fix cannot be cited.
export function evidence(prior, head) {
  const refs = [];
  const parents = new Set(prior.filter((p) => !p.resolved && p.head !== head).map((p) => p.head));
  for (const parent of parents) {
    try {
      const files = git("diff", "--name-only", "--no-renames", "-z", parent, head)
        .split("\0")
        .filter(Boolean);
      const near = new Set(prior.filter((p) => p.head === parent).map((p) => p.file));
      files.sort((a, b) => Number(near.has(b)) - Number(near.has(a)));
      let budget = 48000 / parents.size;
      for (const file of files.slice(0, 50)) {
        for (const { line, text, change } of changes(parent, head, file)) {
          if (!text.trim() || text.length > 500 || text.length + file.length + 120 > budget) continue;
          refs.push({ ref: "L" + (refs.length + 1), parent, file, line, text, change });
          budget -= text.length + file.length + 120;
        }
      }
    } catch {
      console.log("Previous changes unavailable. Keep unverified threads open.");
    }
  }
  return refs;
}

export function resolve(revision, item) {
  if (!current(revision)) throw new Error("Review revision changed.");
  const response = api("graphql", {
    query: "mutation($id:ID!){resolveReviewThread(input:{threadId:$id}){thread{id isResolved}}}",
    variables: { id: item.thread },
  });
  const thread = response.data?.resolveReviewThread?.thread;
  if (thread?.id !== item.thread || !thread.isResolved) throw new Error("Review thread resolution failed.");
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
    body: [marker, badge + " **" + safe(f.title) + "**", safe(f.problem)].join("\n\n"),
  };
}

export function identity({ file, line, problem }) {
  return (
    "roborev-" +
    createHash("sha256")
      .update(JSON.stringify([file, line, problem.trim().toLowerCase()]))
      .digest("hex")
      .slice(0, 24)
  );
}

export function submit(revision, findings) {
  if (!findings.length) return [];
  if (!current(revision)) throw new Error("Review revision changed.");
  const comments = findings.map((f) => comment(f, revision.head));
  try {
    api(pull + "/reviews", { commit_id: revision.head, event: "COMMENT", comments });
    return [];
  } catch (error) {
    // A lost response may hide an accepted submission. Never retry an unconfirmed write.
    const live = threads();
    const missing = findings.filter((f) => !live.some((t) => t.id === f.id));
    if (!missing.length) return [];
    if (!String(error.stderr).includes("HTTP 422")) throw error;
    if (missing.length === 1 && findings.length === 1) return missing;
    const mid = Math.ceil(missing.length / 2);
    return [...submit(revision, missing.slice(0, mid)), ...submit(revision, missing.slice(mid))];
  }
}
