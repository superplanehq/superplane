import type { SplitRunFixture, SplitRunPhase, SplitRunPhaseStatus } from "../splitRunMocks";
import { consoleColumnIdForStage, isConsoleCreationStage, type ConsoleColumnId } from "./automationsViewModel";

export type ColumnTimingId = "intake" | ConsoleColumnId;

export type ColumnTiming = {
  enteredAt: string;
  /** Dwell in this column. Absent for Intake and Done. */
  durationMs?: number;
};

const DEFAULT_COLUMN_ORDER: ConsoleColumnId[] = ["backlog", "implement", "verify", "done"];

/** Arrival and dwell for each reached console column. */
export function timingsForConsoleColumns(
  fixture: SplitRunFixture,
  nowMs = Date.now(),
): Partial<Record<ColumnTimingId, ColumnTiming>> {
  const columnOrder = fixture.stageColumns?.map((column) => column.id) ?? DEFAULT_COLUMN_ORDER;
  const enteredMs = enteredMsByColumn(fixture, columnOrder);
  const intakeEntered = enteredMs.intake;
  const result: Partial<Record<ColumnTimingId, ColumnTiming>> = {};
  if (intakeEntered != null) {
    result.intake = { enteredAt: new Date(intakeEntered).toISOString() };
  }
  for (const [index, column] of columnOrder.entries()) {
    const entered = enteredMs[column];
    if (entered == null) {
      continue;
    }
    const timing: ColumnTiming = { enteredAt: new Date(entered).toISOString() };
    if (column !== "done") {
      const next = columnOrder.slice(index + 1).find((key) => enteredMs[key] != null);
      const nextEntered = next ? enteredMs[next] : undefined;
      const end = nextEntered ?? dwellEndMs(column, fixture, nowMs);
      const durationMs = Math.max(0, end - entered);
      if (durationMs > 0) {
        timing.durationMs = durationMs;
      }
    }
    result[column] = timing;
  }
  return result;
}

function enteredMsByColumn(
  fixture: SplitRunFixture,
  columnOrder: ConsoleColumnId[],
): Partial<Record<ColumnTimingId, number>> {
  const entered: Partial<Record<ColumnTimingId, number>> = {};
  const creation = fixture.phases.find((phase) => isConsoleCreationStage(phase) && phase.status !== "pending");
  const intakeEntered = parseTime(creation?.startedAt);
  if (intakeEntered != null) {
    entered.intake = intakeEntered;
    entered.backlog = intakeEntered;
  }
  for (const phase of fixture.phases) {
    const started = parseTime(phase.startedAt);
    if (started == null) {
      continue;
    }
    const column = timingColumnForPhase(phase);
    const current = entered[column];
    if (current == null || started < current) {
      entered[column] = started;
    }
  }
  inferVerifyArrival(entered, fixture, columnOrder);
  return entered;
}

/**
 * Review can start before a Verify automation runs. Use the preceding work
 * stage's finish to include that wait in Verify.
 */
function inferVerifyArrival(
  entered: Partial<Record<ColumnTimingId, number>>,
  fixture: SplitRunFixture,
  columnOrder: ConsoleColumnId[],
): void {
  const verifyIndex = columnOrder.indexOf("verify");
  if (entered.done != null || verifyIndex < 1) {
    return;
  }
  const currentPhases = fixture.phases.filter((phase) => !phase.historyRun);
  const reachedColumns = new Set(currentPhases.map(timingColumnForPhase));
  const previousColumn =
    columnOrder
      .slice(1, verifyIndex)
      .reverse()
      .find((column) => reachedColumns.has(column)) ?? "implement";
  const previousPhases = currentPhases.filter((phase) => timingColumnForPhase(phase) === previousColumn);
  const leftPrevious =
    previousColumn === "implement"
      ? fixture.currentStepIndex >= 1 || passedAndIdle(previousPhases)
      : fixture.lineStatus === "waiting" && passedAndIdle(previousPhases);
  const previousEnd = latestEndedMs(previousPhases);
  if (previousEnd != null) {
    if (entered.verify == null ? leftPrevious : previousEnd < entered.verify) {
      entered.verify = previousEnd;
    }
    return;
  }
  if (entered.verify == null && leftPrevious) {
    entered.verify = entered[previousColumn];
  }
}

function passedAndIdle(phases: SplitRunPhase[]): boolean {
  if (phases.some((phase) => phase.status === "running" || phase.status === "pending")) {
    return false;
  }
  return phases.some((phase) => phase.status === "passed");
}

function endedMsForColumn(phases: SplitRunPhase[], column: ConsoleColumnId): number | undefined {
  return latestEndedMs(phases.filter((phase) => timingColumnForPhase(phase) === column));
}

function dwellEndMs(column: ConsoleColumnId, fixture: SplitRunFixture, nowMs: number): number {
  if (isOpenLineStatus(fixture.lineStatus)) {
    return nowMs;
  }
  return endedMsForColumn(fixture.phases, column) ?? latestEndedMs(fixture.phases) ?? nowMs;
}

function isOpenLineStatus(status: SplitRunPhaseStatus): boolean {
  return status === "running" || status === "waiting" || status === "pending";
}

function latestEndedMs(phases: SplitRunPhase[]): number | undefined {
  const times = phases.map((phase) => parseTime(phase.endedAt)).filter((value): value is number => value != null);
  return times.length ? Math.max(...times) : undefined;
}

function timingColumnForPhase(phase: SplitRunPhase): ConsoleColumnId {
  if (isConsoleCreationStage(phase)) {
    return "backlog";
  }
  return consoleColumnIdForStage({
    id: phase.id,
    name: phase.name,
    columnKey: phase.columnKey,
    appId: phase.appId,
    componentName: phase.componentName,
    pullRequestActivity: phase.pullRequestActivity,
  });
}

function parseTime(value?: string): number | undefined {
  const ms = Date.parse(value ?? "");
  return Number.isFinite(ms) ? ms : undefined;
}
