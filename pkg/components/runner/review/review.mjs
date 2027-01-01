// Existing installed automations pass their policy on stdin.
import fs from "node:fs";
import { runStage } from "./workflow.mjs";

const stage = process.argv[2] === "decide" ? "verify" : process.argv[2];
const policy = stage === "publish" ? undefined : fs.readFileSync(0, "utf8");
const result = await runStage(stage, { policy });
if (result.codeReview) console.log("Code review", result.codeReview);
