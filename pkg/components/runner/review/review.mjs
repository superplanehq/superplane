import fs from "node:fs";
import path from "node:path";
import { comparison, current } from "./github.mjs";
import { collect, decide, publish } from "./decisions.mjs";

const dir = process.env.SUPERPLANE_TASK_DIR;
const state = path.join(dir, "review-state.json");
const save = (value) => fs.writeFileSync(state, JSON.stringify(value), { mode: 0o600 });

async function run(stage) {
  if (stage === "collect") {
    // Share the 50-minute run across all passes. Reserve five minutes for
    // runner setup and GitHub publication, even if verification retries.
    const deadline = Date.now() + 45 * 60_000;
    const revision = { ...comparison(), deadline };
    const candidates = await collect(revision, fs.readFileSync(0, "utf8"));
    save({ revision, candidates });
    return;
  }
  const input = JSON.parse(fs.readFileSync(state, "utf8"));
  if (!current(input.revision)) throw new Error("Review revision changed.");
  if (stage === "decide") {
    const plan = await decide(input, fs.readFileSync(0, "utf8"));
    save({ revision: input.revision, plan });
    return;
  }
  if (stage !== "publish") throw new Error("Unknown review stage.");
  const codeReview = publish(input.revision, input.plan);
  const file = process.env.SUPERPLANE_RESULT_FILE;
  const previous = fs.existsSync(file) ? fs.readFileSync(file, "utf8").trim() : "";
  fs.writeFileSync(file, JSON.stringify({ ...JSON.parse(previous || "{}"), codeReview }));
  console.log("Code review", codeReview);
}

try {
  await run(process.argv[2]);
} catch (error) {
  // Child process diagnostics may include credentials or repository contents.
  const safe =
    /^(RoboRev |Review revision |Configure a Factory |Factory did not |The configured Factory agent |Repository RoboRev )/;
  throw new Error(
    safe.test(error.message) ? error.message : "Review incomplete. Check the run and GitHub permissions.",
  );
}
