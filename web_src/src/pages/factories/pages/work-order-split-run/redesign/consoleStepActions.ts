import type { FactoriesWorkOrderEvent } from "@/api-client";
import { describeTaskLabelChange } from "../../../lib/taskLabels";
import { formatCheckScore, workOrderCheckDisplayName } from "../../../lib/workOrderChecks";
import type { SplitRunPhase } from "../splitRunMocks";
import type { ConsoleAutomation } from "./automationsViewModel";

export interface StepActionRow {
  id: string;
  runId: string;
  timestamp?: string;
  title: string;
  detail?: string;
}

export interface StepActionRun {
  runId: string;
  title: string;
  ordinal: number;
  startedAt?: string;
  rows: StepActionRow[];
}

/** Join stage IDs to actual run IDs; preserve the Agent runs order. */
export function stepActionRuns(
  automation: ConsoleAutomation,
  phases: SplitRunPhase[],
  rows: StepActionRow[],
): StepActionRun[] {
  const phasesById = new Map(phases.map((phase) => [phase.id, phase]));
  const rowsByRun = new Map<string, StepActionRow[]>();
  for (const row of rows) {
    const runRows = rowsByRun.get(row.runId) ?? [];
    runRows.push(row);
    rowsByRun.set(row.runId, runRows);
  }
  return automation.runs.flatMap((run, index) => {
    const phase = phasesById.get(run.id);
    const runId = phase?.runId;
    const runRows = runId ? rowsByRun.get(runId) : undefined;
    if (!runId || !runRows?.length) {
      return [];
    }
    const firstActionTime = runRows
      .map((row) => validTimestamp(row.timestamp))
      .filter((timestamp): timestamp is string => Boolean(timestamp))
      .sort((left, right) => Date.parse(left) - Date.parse(right))[0];
    return [
      {
        runId,
        title: run.name.replace(/\[([^\]]*)\]\([^)]*\)/g, "$1").trim() || "Run",
        ordinal: index + 1,
        startedAt: validTimestamp(run.startedAt) ?? validTimestamp(phase?.startedAt) ?? firstActionTime,
        rows: runRows,
      },
    ];
  });
}

function validTimestamp(timestamp?: string): string | undefined {
  return timestamp && Number.isFinite(Date.parse(timestamp)) ? timestamp : undefined;
}

const OWNER_EVENT = "order.assignees.updated";
const LABELS_EVENT = "order.labels.updated";
const CHECK_EVENT = "order.check.reported";

/** One timeline row per owner, label, or check update on this card's runs. Oldest first. */
export function stepActionRows(
  events: FactoriesWorkOrderEvent[],
  runIds: ReadonlySet<string>,
  resolveName: (userId: string) => string | undefined,
): StepActionRow[] {
  return events
    .map((event, index) => ({ event, index }))
    .filter(({ event }) => {
      const runId = readRunId(event.event);
      return runId != null && runIds.has(runId);
    })
    .sort((left, right) => {
      const byTime = (left.event.timestamp ?? "").localeCompare(right.event.timestamp ?? "");
      if (byTime !== 0) {
        return byTime;
      }
      return right.index - left.index;
    })
    .flatMap(({ event, index }) => {
      const row = stepActionRow(event, index, resolveName);
      const runId = readRunId(event.event);
      return row && runId ? [{ ...row, runId, timestamp: event.timestamp }] : [];
    });
}

function stepActionRow(
  event: FactoriesWorkOrderEvent,
  index: number,
  resolveName: (userId: string) => string | undefined,
): Omit<StepActionRow, "runId" | "timestamp"> | undefined {
  const payload = record(event.event);
  if (!payload) {
    return undefined;
  }
  if (event.type === OWNER_EVENT) {
    return ownerRow(event, index, payload, resolveName);
  }
  if (event.type === LABELS_EVENT) {
    const title = describeTaskLabelChange(payload.added, payload.removed);
    if (!title) return undefined;
    return { id: actionId(event, index), title: title.charAt(0).toUpperCase() + title.slice(1) };
  }
  if (event.type === CHECK_EVENT) {
    return checkRow(event, index, payload);
  }
  return undefined;
}

function ownerRow(
  event: FactoriesWorkOrderEvent,
  index: number,
  payload: Record<string, unknown>,
  resolveName: (userId: string) => string | undefined,
): Omit<StepActionRow, "runId" | "timestamp"> {
  const assigned = Array.isArray(payload.assigned) ? payload.assigned : [];
  const userId = readId(assigned[0]);
  const name = (userId && resolveName(userId)) || "Unknown member";
  const reason = text(payload.reason);
  return {
    id: actionId(event, index),
    title: `Assigned ${name} as owner`,
    detail: reason || undefined,
  };
}

function checkRow(
  event: FactoriesWorkOrderEvent,
  index: number,
  payload: Record<string, unknown>,
): Omit<StepActionRow, "runId" | "timestamp"> | undefined {
  const check = record(payload.check);
  if (!check) {
    return undefined;
  }
  const key = text(check.key);
  const name = workOrderCheckDisplayName({ key, name: text(check.name) }) || key || "check";
  const score = checkScoreText(check);
  const summary = text(check.summary);
  return {
    id: actionId(event, index),
    title: score ? `Reported ${name} ${score}` : `Reported ${name}`,
    detail: summary || undefined,
  };
}

function actionId(event: FactoriesWorkOrderEvent, index: number): string {
  return `${event.type ?? "action"}-${event.timestamp ?? "none"}-${index}`;
}

function checkScoreText(check: Record<string, unknown>): string {
  if (typeof check.score !== "number") {
    return "";
  }
  if (check.format === "boolean") {
    return check.score > 0 ? "Pass" : "Fail";
  }
  if (check.format === "percent") {
    return `${check.score}%`;
  }
  if (typeof check.maxScore === "number" && check.maxScore > 0) {
    const { value, scale } = formatCheckScore({ key: text(check.key), score: check.score, maxScore: check.maxScore });
    return value + scale;
  }
  return String(check.score);
}

function readRunId(payload: FactoriesWorkOrderEvent["event"]): string | undefined {
  const run = record(record(payload)?.run);
  return text(run?.id) || undefined;
}

function readId(value: unknown): string | undefined {
  return text(record(value)?.id) || undefined;
}

function record(value: unknown): Record<string, unknown> | undefined {
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    return undefined;
  }
  return value as Record<string, unknown>;
}

function text(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}
