import fs from "node:fs";
import path from "node:path";
import { randomUUID } from "node:crypto";
import { comparison, current } from "./github.mjs";
import { collect, decide, publish } from "./decisions.mjs";

const dir = process.env.SUPERPLANE_TASK_DIR;
const state = path.join(dir, "review-state.json");
const status = path.join(dir, "review-status.json");

function save(file, value) {
  const tmp = file + "." + randomUUID();
  fs.writeFileSync(tmp, JSON.stringify(value), { mode: 0o600 });
  fs.renameSync(tmp, file);
}

function instructions(stage, policy) {
  const text =
    policy ??
    (stage === "collect"
      ? process.env.REVIEW_INSTRUCTIONS ??
        "Report only proven defects introduced on changed lines. Omit suggestions."
      : process.env.REVIEW_VERIFICATION_INSTRUCTIONS ??
        "Keep only proven regressions. Verify previous fixes and explain each defect briefly.");
  return text.trim();
}

async function execute(stage, policy, cleanup) {
  if (stage === "collect") {
    fs.rmSync(state, { force: true });
    // Leave five minutes of the 50-minute automation for setup and publication.
    const deadline = Date.now() + 45 * 60_000;
    const revision = { ...comparison(), deadline };
    const candidates = await collect(revision, instructions(stage, policy));
    save(state, { revision, candidates });
    return { head: revision.head, candidates: candidates.length };
  }
  const input = fs.existsSync(state) && JSON.parse(fs.readFileSync(state, "utf8"));
  if (stage === "verify" && !input?.candidates)
    throw new Error("Review must collect findings before verification.");
  if (stage === "publish" && !input?.plan) throw new Error("Review must verify findings before publication.");
  if (!current(input.revision)) throw new Error("Review revision changed.");
  const { revision } = input;
  if (stage === "verify") {
    const plan = await decide(input, instructions(stage, policy));
    save(state, { revision, plan });
    return { head: revision.head, new_findings: plan.publish.length, fixes: plan.fixed.length };
  }
  if (stage !== "publish") throw new Error("Unknown review stage.");
  await cleanup?.();
  const codeReview = publish(revision, input.plan, (attempted) => {
    save(state, { revision, plan: { ...input.plan, attempted } });
  });
  const file = process.env.SUPERPLANE_RESULT_FILE;
  const previous = fs.existsSync(file) ? fs.readFileSync(file, "utf8").trim() : "";
  fs.writeFileSync(file, JSON.stringify({ ...JSON.parse(previous || "{}"), codeReview }));
  return { head: revision.head, codeReview };
}

export async function runStage(stage, { policy, cleanup, operation_id = randomUUID() } = {}) {
  // A failed or interrupted pass can leave a plan from an earlier pass.
  // Preserve its status on rejection. Only publication itself can retry.
  if (stage === "publish") {
    const last = fs.existsSync(status) && JSON.parse(fs.readFileSync(status, "utf8"));
    if (last?.stage !== "publish" && !(last?.stage === "verify" && last.state === "completed")) {
      throw new Error("Review must verify findings before publication.");
    }
  }
  const operation = { stage, operation_id };
  save(status, { ...operation, state: "running" });
  try {
    const result = await execute(stage, policy, cleanup);
    const completed = { ...operation, state: "completed", ...result };
    save(status, completed);
    return completed;
  } catch (error) {
    // Child process diagnostics may include credentials or repository contents.
    const safe =
      /^(RoboRev |Review revision |Review must |Configure a Factory |Factory did not |The configured Factory agent |Repository RoboRev )/;
    const message = safe.test(error.message)
      ? error.message
      : "Review incomplete. Check the run and GitHub permissions.";
    save(status, { ...operation, state: "failed", error: message });
    throw new Error(message);
  }
}
