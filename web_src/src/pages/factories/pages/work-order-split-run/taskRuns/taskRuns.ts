import type { FactoriesFactoryStageRun } from "@/api-client";
import { STAGE_RUN_STATUSES } from "../../../lib/stageRunPresentation";
import type { SplitRunPhase, SplitRunPhaseStatus } from "../splitRunMocks";

export type TaskRunVariant = "chat" | "timeline";

const BACKLOG_STAGE_KEY = "backlog";

/** The root event name tells deliveries apart, for example "Ticket 814". */
export function taskRunEventLabel(run: FactoriesFactoryStageRun) {
  return run.run?.rootEvent?.customName?.trim() || run.trigger || "Run";
}

export function taskRunStatusLabel(status: string | undefined, variant: TaskRunVariant) {
  if (status === "completed" && variant === "timeline") return "Passed";
  return STAGE_RUN_STATUSES[status as keyof typeof STAGE_RUN_STATUSES] ?? STAGE_RUN_STATUSES.unknown;
}

export function taskRunPhaseStatus(status?: string): SplitRunPhaseStatus | "queued" {
  if (status === "completed") return "passed";
  if (status === "running" || status === "cancelling") return "running";
  if (status === "queued") return "queued";
  if (status === "failed") return "failed";
  if (status === "cancelled") return "cancelled";
  return "pending";
}

/**
 * Attached runs and Backlog custom runs arrive as phases and as task runs.
 * The task run row replaces their phase. Other phases, such as PR feedback
 * and check runs, keep their agent card.
 */
export function isTaskRunPhase(phase: SplitRunPhase) {
  return Boolean(phase.attachedRun || phase.id.startsWith("backlog-custom-"));
}

export function taskRunRows(runs: FactoriesFactoryStageRun[], phases: SplitRunPhase[]) {
  const shownAsCard = new Set(phases.filter((phase) => !isTaskRunPhase(phase)).flatMap((phase) => phase.runId ?? []));
  return runs.filter((run) => run.run?.id && !shownAsCard.has(run.run.id));
}

export function phasesWithoutTaskRuns(phases: SplitRunPhase[], runs: FactoriesFactoryStageRun[]) {
  const runIds = new Set(runs.flatMap((run) => run.run?.id ?? []));
  return phases.filter((phase) => !isTaskRunPhase(phase) || !phase.runId || !runIds.has(phase.runId));
}

/** The first Backlog run that posted a comment on the GitHub issue. */
export function taskRunAcknowledgment(runs: FactoriesFactoryStageRun[]) {
  return runs.find((run) => run.stageKey === BACKLOG_STAGE_KEY && run.githubCommentUrl);
}

/**
 * Runs sit in the column with their stage key. Without line stages, the
 * console uses fixed column ids, so line phases fall back to Implement.
 */
export function taskRunsForColumn(runs: FactoriesFactoryStageRun[], columnId: string, columnIds: string[]) {
  return runs.filter((run) => taskRunColumnId(run.stageKey, columnIds) === columnId);
}

/** Runs that get a row in one of the columns. Other runs keep their phase card. */
export function placedTaskRuns(runs: FactoriesFactoryStageRun[], columnIds: string[]) {
  return runs.filter((run) => taskRunColumnId(run.stageKey, columnIds) !== undefined);
}

function taskRunColumnId(stageKey: string | undefined, columnIds: string[]) {
  if (!stageKey) return undefined;
  if (columnIds.includes(stageKey)) return stageKey;
  if (stageKey.startsWith("phase-") && columnIds.includes("implement")) return "implement";
  return undefined;
}

/** Planning happens in chat, so Backlog reads as one row once a later stage starts. */
export function backlogCollapsed(columnId: string, laterStageReached: boolean, itemCount: number) {
  return columnId === BACKLOG_STAGE_KEY && laterStageReached && itemCount > 1;
}

export type ChatRunPlacement = {
  beforeMessages: FactoriesFactoryStageRun[];
  afterMessage: Map<string, FactoriesFactoryStageRun[]>;
  trailing: FactoriesFactoryStageRun[];
};

/**
 * Each run follows the last message sent before it started, so an older run
 * never reads as a reply to a newer message. Messages without a time take no runs.
 */
export function chatRunPlacement(
  runs: FactoriesFactoryStageRun[],
  messages: { id: string; createdAtMs?: number }[],
): ChatRunPlacement {
  const timed = messages.filter((message) => message.createdAtMs != null);
  const lastId = timed.at(-1)?.id;
  const placement: ChatRunPlacement = { beforeMessages: [], afterMessage: new Map(), trailing: [] };
  for (const run of runs) {
    const startedAt = Date.parse(run.run?.createdAt ?? "");
    const anchor = Number.isNaN(startedAt) ? timed.at(-1) : lastSentBy(timed, startedAt);
    if (!anchor) {
      (Number.isNaN(startedAt) ? placement.trailing : placement.beforeMessages).push(run);
      continue;
    }
    if (anchor.id === lastId) {
      placement.trailing.push(run);
      continue;
    }
    placement.afterMessage.set(anchor.id, [...(placement.afterMessage.get(anchor.id) ?? []), run]);
  }
  return placement;
}

function lastSentBy<T extends { createdAtMs?: number }>(messages: T[], timeMs: number): T | undefined {
  for (let index = messages.length - 1; index >= 0; index--) {
    if ((messages[index].createdAtMs ?? 0) <= timeMs) return messages[index];
  }
  return undefined;
}

export function otherRunsLabel(count: number) {
  return count === 1 ? "1 other run" : `${count} other runs`;
}
