// The webhook selects the recipient and thread. The model supplies only the answer.
const fs = require("node:fs");
const path = require("node:path");
const { execFileSync } = require("node:child_process");
const { REPO, PR_NUMBER, REVIEW_MENTION, SUPERPLANE_TASK_DIR } = process.env;
const [comment, review, inline] = JSON.parse(Buffer.from(source, "base64").toString());

function reply() {
  const author = (comment ?? review)?.user;
  if (author?.type !== "User" || !/^[a-z0-9-]+$/i.test(author.login ?? "")) return;
  if (!/^@[a-z0-9-]+$/i.test(REVIEW_MENTION ?? "")) return;
  const mention = new RegExp("(^|[^a-z0-9_@-])" + REVIEW_MENTION + "(?![a-z0-9_-])", "i");
  const request =
    comment ??
    (mention.test(review?.body ?? "")
      ? review
      : (inline ?? []).find((c) => c.user?.login === author.login && mention.test(c.body)));
  if (!mention.test(request?.body ?? "")) return;

  let target = "issues/" + PR_NUMBER + "/comments";
  if (request !== review && (request.path || request.in_reply_to_id || review)) {
    const root = request.in_reply_to_id ?? request.id;
    if (!Number.isSafeInteger(root) || root < 1) return;
    target = "pulls/" + PR_NUMBER + "/comments/" + root + "/replies";
  }

  const file = path.join(SUPERPLANE_TASK_DIR, "feedback-reply.txt");
  const info = fs.lstatSync(file);
  if (!info.isFile() || info.size > 1200) return;
  const text = fs.readFileSync(file, "utf8").trim();
  if (!text || text.length > 280 || /[\r\n@]|^#|roborev-[a-f0-9]{24}/i.test(text)) return;
  const { redactSensitiveText } = require(path.join(SUPERPLANE_TASK_DIR, "activity_stream.js"));
  if (redactSensitiveText(text) !== text) return;
  execFileSync("gh", ["api", "repos/" + REPO + "/" + target, "-f", "body=@" + author.login + " " + text]);
}

reply();
