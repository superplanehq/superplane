import type { FactoriesFactoryStageRun } from "@/api-client";
import { runDuration } from "../pages/automationRunHistory/runHistoryData";

export const STAGE_RUN_STATUSES = {
  queued: "Queued",
  running: "Running",
  cancelling: "Cancelling",
  completed: "Completed",
  failed: "Failed",
  cancelled: "Cancelled",
  unknown: "Unknown",
} as const;

export function stageRunActor(run: FactoriesFactoryStageRun, userId?: string) {
  const actor = run.initiatorId && run.initiatorId === userId ? "You" : run.initiatorName;
  return [actor, run.trigger || "Unknown trigger"].filter(Boolean).join(" · ");
}

export function stageRunStartLine(run: FactoriesFactoryStageRun, userId?: string) {
  const actor = run.initiatorId && run.initiatorId === userId ? "you" : run.initiatorName;
  const trigger = run.trigger || "Unknown trigger";
  const time = stageRunTime(run.run?.createdAt, true);
  return actor ? `Started by ${actor} · ${trigger} · ${time}` : `${trigger} · Started at ${time}`;
}

export function stageRunTime(value?: string, seconds = false) {
  if (!value || !Number.isFinite(Date.parse(value))) return "—";
  return new Intl.DateTimeFormat(undefined, {
    hour: "2-digit",
    minute: "2-digit",
    ...(seconds ? { second: "2-digit" } : {}),
    hour12: false,
  }).format(new Date(value));
}

export function stageRunDuration(run: FactoriesFactoryStageRun, now: number) {
  return run.run ? runDuration(run.run, now) : "—";
}

export function stageRunSummaryText(run: FactoriesFactoryStageRun) {
  if (run.run?.state !== "STATE_FINISHED")
    return {
      title: run.status === "queued" ? "Run queued" : "Run in progress",
      body: "Any task this run creates will be linked here.",
    };
  let title = "Task outcome unavailable";
  if (run.taskOutcome === "no-task") title = "No task created";
  if (run.status === "cancelled") title = "Run cancelled";
  return { title, body: run.outcomeSummary || "The recorded data does not establish a task outcome." };
}

export function stageRunStageName(stages: Array<{ key?: string; name?: string }>, key?: string, fallback = "") {
  return stages.find((stage) => stage.key === key)?.name || fallback || key || "Automation";
}
