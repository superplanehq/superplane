import { runStage } from "./workflow.mjs";

const [, , stage, operation_id] = process.argv;
if (!["collect", "verify"].includes(stage)) throw new Error("Invalid review operation.");
await runStage(stage, { operation_id });
