import type {
  FactoriesFactoryLine,
  FactoriesWorkOrder,
  FactoriesWorkOrderExecution,
  FactoriesWorkOrderLineDispatch,
  FactoryLineStage,
} from "@/api-client";
import { automationNameForLineStep, lineStepParallelism } from "./factoryLineFormShared";
import { factoryAppPath, factoryAppRunPath, factoryHomePath } from "./factoryPagePaths";
import { orderedLineBoardStages } from "./lineBoardStages";
import { getWorkOrderDisplayStatus } from "./workOrderProgress";
import { dispatchStepRows, isActiveWorkOrderExecution, type WorkOrderStepRow } from "./workOrderExecutions";
import { resolvePhaseRunStatus } from "./linePhaseRunStatus";

export { resolvePhaseRunStatus } from "./linePhaseRunStatus";
export type LinePhaseTick = "running" | "waiting" | "queued" | "failed" | null;

/** Phase status expressed with a distinct glyph shape, not colour alone. */
export type PhaseGlyphKind = "running" | "waiting" | "queued" | "failed" | "passed" | "pending" | "cancelled";

export type LinePhaseRunCard = {
  executionId: string;
  workOrderId: string;
  /** Raw task, so the board can build the shared task card model. */
  order: FactoriesWorkOrder;
  execution: WorkOrderStepRow;
};

export type LinePhaseColumn = {
  stageKey?: string;
  stepName: string;
  stepIndex: number;
  /** Factory app id for this runApp step, when present. */
  appId?: string;
  /** In-flight cap for this step. Defaults to 10 when the line omits it. */
  maxParallelism: number;
  runs: LinePhaseRunCard[];
  tick: LinePhaseTick;
};

/** Initial / step size for the scrollable phase-column run list. */
export const LINE_PHASE_RUNS_PAGE_SIZE = 3;

/**
 * When the column already showed every run, keep new runs in the window.
 * Overflowing columns stay at their current page until scroll loads more.
 */
export function growPhaseRunWindow(visibleCount: number, previousTotal: number, totalRuns: number): number {
  if (totalRuns <= previousTotal) {
    return visibleCount;
  }
  if (visibleCount < previousTotal) {
    return visibleCount;
  }
  return Math.max(visibleCount, totalRuns);
}

/**
 * Destination for a phase-board card: the split-run page for this phase.
 * Never the task page — that destination stays on the Tasks list.
 */
export function linePhaseRunHref(
  organizationId: string,
  factoryKey: string,
  lineId: string | undefined,
  run: LinePhaseRunCard,
  stepAppId?: string,
): string {
  const appId = run.execution.run?.appId || stepAppId;
  const runId = run.execution.run?.id;
  if (appId && runId) {
    return factoryAppRunPath(organizationId, factoryKey, appId, runId, {
      from: "lines",
      lineId,
      orderNumber: run.order.number,
    });
  }
  if (appId) {
    return factoryAppPath(organizationId, factoryKey, appId, { from: "lines", lineId });
  }
  return factoryHomePath(organizationId, factoryKey);
}

/**
 * Builds the Lines detail board: one column per line step. Each task
 * appears once, in the column for its current (furthest active, else furthest
 * finished) step on this line — newest cards first within a column. Work
 * orders that reached a terminal outcome move to the Done column instead.
 */
export function buildLinePhaseBoard(
  line: FactoriesFactoryLine,
  workOrders: FactoriesWorkOrder[],
  apps: Array<{ id?: string; name?: string }> = [],
): LinePhaseColumn[] {
  const lineId = line.id;
  const steps = line.steps ?? [];
  if (!lineId || steps.length === 0) {
    return [];
  }

  const columns: LinePhaseColumn[] = steps.map((step, stepIndex) => ({
    stageKey: line.stages?.find((stage) => stage.stepIndex === stepIndex)?.key,
    stepName: automationNameForLineStep(step, apps, stepIndex),
    stepIndex,
    appId: step.app?.app?.trim() || undefined,
    maxParallelism: lineStepParallelism(step),
    runs: [],
    tick: null,
  }));

  const runsByStep = collectCurrentRunsByStep(lineId, steps, line.stages ?? [], workOrders);
  for (const column of columns) {
    column.runs = runsByStep.get(column.stepIndex) ?? [];
    column.tick = resolvePhaseTick(column.runs);
  }

  return columns;
}

/** Current task cards for a custom stage. Parallel runs still produce one card per task. */
export function collectCustomStageRuns(
  lineId: string,
  stageKey: string,
  workOrders: FactoriesWorkOrder[],
): LinePhaseRunCard[] {
  const runs: LinePhaseRunCard[] = [];
  for (const order of workOrders) {
    if (!order.id || order.state === "STATE_CLOSED" || order.state === "STATE_DRAFT") continue;
    const dispatch = latestLineDispatch(order, lineId);
    if (!dispatch) continue;
    const executions = dispatchStepRows(dispatch);
    const current = pickCurrentLineExecution(executions) ?? stoppedBeforeFirstRun(dispatch, stageKey);
    const currentStageKey = dispatch.currentStageKey?.trim();
    if (!current || (currentStageKey ? currentStageKey !== stageKey : current.stageKey !== stageKey)) continue;
    const stageExecutions = executions.filter((execution) => execution.stageKey === stageKey);
    const failed = stageExecutions.filter(
      (execution) =>
        execution.state === "STATE_FINISHED" &&
        execution.result !== "RESULT_PASSED" &&
        execution.result !== "RESULT_UNKNOWN",
    );
    const representative = pickCurrentLineExecution(failed) ?? current;
    runs.push({
      executionId: representative.id ?? `${order.id}-${stageKey}-${representative.createdAt ?? ""}`,
      workOrderId: order.id,
      order,
      execution: representative,
    });
  }
  return runs.sort(compareRunsNewestFirst);
}

/** A task can stop in an empty stage before its first run. It still needs a card there. */
function stoppedBeforeFirstRun(
  dispatch: FactoriesWorkOrderLineDispatch,
  stageKey: string,
): WorkOrderStepRow | undefined {
  if (dispatch.currentStageKey?.trim() !== stageKey) return undefined;
  return { stageKey, state: "STATE_FINISHED", result: "RESULT_PASSED", createdAt: dispatch.createdAt };
}

/** Dispatches from before stage tracking have no current stage. */
function latestDispatchHasCurrentStage(order: FactoriesWorkOrder, lineId: string | undefined): boolean {
  return Boolean(lineId && latestLineDispatch(order, lineId)?.currentStageKey?.trim());
}

/**
 * True when the last step is the line's own Done automation. Such a line keeps
 * finished tasks on that step; every other line hands them to the board
 * Done column, which no app backs.
 */
export function lineBoardEndsWithDoneStep(columns: LinePhaseColumn[]): boolean {
  const last = columns[columns.length - 1];
  return last ? isDoneLineColumn(last) : false;
}

/**
 * Draft tasks. A draft that already ran on a line still belongs here.
 * Order follows the caller's list (the backlog ListWorkOrders page).
 * Do not re-sort by updated_at here — assignee saves bump updated_at and
 * would jump cards on every render.
 */
export function collectLineBacklogOrders(workOrders: FactoriesWorkOrder[]): FactoriesWorkOrder[] {
  return workOrders.filter(isLineBacklogOrder);
}

/**
 * Completed, failed, and rejected work that belongs on this line, plus open work still on
 * a Done or PR-closure step. Order follows the caller's list.
 * Do not re-sort by updated_at — assignee saves bump updated_at and would
 * jump cards on every render. Archived tasks stay off this column.
 */
export function collectLineDoneOrders(
  workOrders: FactoriesWorkOrder[],
  line: FactoriesFactoryLine,
  board: LinePhaseColumn[] = [],
): FactoriesWorkOrder[] {
  const doneById = new Map<string, FactoriesWorkOrder>();

  for (const order of workOrders) {
    if (!order.id || order.result === "RESULT_ARCHIVED" || !belongsToLineBoard(order, line.id)) {
      continue;
    }
    const status = getWorkOrderDisplayStatus(order);
    if (["completed", "failed", "rejected", "closed"].includes(status)) {
      doneById.set(order.id, order);
    }
  }

  for (const column of board) {
    if (!isDoneLineColumn(column)) {
      continue;
    }
    for (const run of column.runs) {
      if (!run.order.id) {
        continue;
      }
      const status = getWorkOrderDisplayStatus(run.order);
      if (status === "completed" || status === "running" || status === "waiting") {
        doneById.set(run.order.id, run.order);
      }
    }
  }

  return ordersInSourceListOrder(workOrders, doneById);
}

/** The closed-task query excludes open work still on the Done step. */
export function doneColumnTotalCount(serverTotal: number | null | undefined, orders: FactoriesWorkOrder[]) {
  if (serverTotal == null) return serverTotal;
  return serverTotal + orders.filter((order) => order.state !== "STATE_CLOSED").length;
}

/**
 * Open work that waits for review after the last stage passed.
 * Order follows the board source list. Do not re-sort by updated_at —
 * assignee saves bump updated_at and would jump cards on every render.
 */
export function collectLineVerifyOrders(
  board: LinePhaseColumn[],
  sourceOrders: FactoriesWorkOrder[],
  line?: FactoriesFactoryLine,
): FactoriesWorkOrder[] {
  const verifyById = new Map<string, FactoriesWorkOrder>();
  if (line?.id) {
    for (const order of sourceOrders) {
      if (!order.id || order.state !== "STATE_OPEN" || getWorkOrderDisplayStatus(order) !== "waiting") continue;
      if (latestLineDispatch(order, line.id)?.currentStageKey === "verify") verifyById.set(order.id, order);
    }
  }
  for (const run of lastWorkStageRuns(board, sourceOrders, line)) {
    if (!run.order.id || !isWaitingAfterPassedStage(run) || latestDispatchHasCurrentStage(run.order, line?.id)) {
      continue;
    }
    verifyById.set(run.order.id, run.order);
  }

  return ordersInSourceListOrder(sourceOrders, verifyById);
}

/**
 * Runs on the last step column and on custom stages after the last step.
 * A custom stage without an automation has no runs, so its tasks finish on the step before it.
 */
function lastWorkStageRuns(
  board: LinePhaseColumn[],
  sourceOrders: FactoriesWorkOrder[],
  line: FactoriesFactoryLine | undefined,
): LinePhaseRunCard[] {
  const lastStepRuns = lineStageColumns(board).at(-1)?.runs ?? [];
  const lineId = line?.id;
  if (!line || !lineId) {
    return lastStepRuns;
  }
  const stages = orderedLineBoardStages(line);
  const lastPhaseIndex = stages.map((stage) => stage.stepIndex !== undefined).lastIndexOf(true);
  const trailingCustomRuns = stages
    .slice(lastPhaseIndex + 1)
    .filter((stage) => stage.kind === "STAGE_KIND_PHASE" && stage.stepIndex === undefined && stage.key !== "verify")
    .flatMap((stage) => collectCustomStageRuns(lineId, stage.key, sourceOrders));
  return [...lastStepRuns, ...trailingCustomRuns];
}

/**
 * Keeps column membership, but emits cards in the list the board already
 * shows. Members that are only on the phase board stay at the end.
 */
function ordersInSourceListOrder(
  sourceOrders: FactoriesWorkOrder[],
  membersById: Map<string, FactoriesWorkOrder>,
): FactoriesWorkOrder[] {
  const ordered: FactoriesWorkOrder[] = [];
  const seen = new Set<string>();
  for (const order of sourceOrders) {
    if (!order.id || seen.has(order.id) || !membersById.has(order.id)) {
      continue;
    }
    ordered.push(order);
    seen.add(order.id);
  }
  for (const [id, order] of membersById) {
    if (seen.has(id)) {
      continue;
    }
    ordered.push(order);
  }
  return ordered;
}

function isWaitingAfterPassedStage(run: LinePhaseRunCard): boolean {
  if (run.order.state === "STATE_CLOSED" || getWorkOrderDisplayStatus(run.order) !== "waiting") {
    return false;
  }
  return run.execution.state === "STATE_FINISHED" && run.execution.result === "RESULT_PASSED";
}

/** Stage columns only. Done is a fixed bookend, not a line step. */
export function lineStageColumns(columns: LinePhaseColumn[]): LinePhaseColumn[] {
  return columns.filter((column) => !isDoneLineColumn(column));
}

/** Stage columns with waiting review work already moved to Verify. */
export function visibleLineStageColumns(
  columns: LinePhaseColumn[],
  verifyOrders: FactoriesWorkOrder[],
  moveWaitingOrdersToVerify = true,
): LinePhaseColumn[] {
  if (!moveWaitingOrdersToVerify) {
    return lineStageColumns(columns);
  }
  const verifyIds = new Set(verifyOrders.flatMap((order) => (order.id ? [order.id] : [])));
  return lineStageColumns(columns).map((column) => {
    const runs = column.runs.filter((run) => !verifyIds.has(run.workOrderId));
    if (runs.length === column.runs.length) {
      return column;
    }
    return { ...column, runs, tick: resolvePhaseTick(runs) };
  });
}

const BACKLOG_TEMPLATE_ID = "backlog";

/** Factory-level intake automation. It is not a line step. */
export function findBacklogAutomationApp(
  apps: Array<{ id?: string; name?: string; templateId?: string }>,
): { id: string; name: string } | undefined {
  const saved = apps.find((app) => app.id && app.templateId === BACKLOG_TEMPLATE_ID);
  const match =
    saved ??
    apps.find((app) => app.id && (app.name === "Backlog" || app.name === "Ingest" || app.id === "app-refund-backlog"));
  if (!match?.id) {
    return undefined;
  }
  return { id: match.id, name: match.name ?? "Ingest" };
}

/** Factory-level PR Closure automation. It is not a line step. */
export function findClosureAutomationApp(
  apps: Array<{ id?: string; name?: string; columnKey?: string; templateId?: string }>,
): { id: string; name: string } | undefined {
  const match = apps.find(
    (app) =>
      Boolean(app.id) &&
      !app.columnKey?.trim() &&
      (app.templateId === "pr-closure" ||
        app.name === "PR Closure" ||
        app.id === "app-refund-done" ||
        (app.id ?? "").includes("pr-closure")),
  );
  if (!match?.id) {
    return undefined;
  }
  return { id: match.id, name: match.name ?? "PR Closure" };
}

/** Backlog and Done are not canvas-backed columns. */
export function isDoneLineColumn(column: Pick<LinePhaseColumn, "stepName" | "appId">): boolean {
  if (column.stepName.trim().toLowerCase() === "done") {
    return true;
  }
  if (!column.appId) {
    return false;
  }
  return column.appId === "app-refund-done" || column.appId.includes("pr-closure");
}

function isLineBacklogOrder(order: FactoriesWorkOrder): boolean {
  return Boolean(order.id) && order.state === "STATE_DRAFT";
}

// A finished task belongs on this board when it ran on this line, or
// when it closed before any line picked it up — the same rule the shared
// backlog follows.
export function belongsToLineBoard(order: FactoriesWorkOrder, lineId: string | undefined): boolean {
  const dispatches = order.lineDispatches ?? [];
  if (dispatches.length === 0) {
    return true;
  }
  return dispatches.some((dispatch) => dispatch.line?.id === lineId);
}

/** Board-level status for a phase column header. */
export function resolveColumnGlyph(column: LinePhaseColumn): PhaseGlyphKind {
  if (column.tick) {
    return column.tick;
  }
  return column.runs.length > 0 ? "passed" : "pending";
}

/** Row-level status for a single run card. */
export function resolveRunGlyph(run: LinePhaseRunCard): PhaseGlyphKind {
  const { kind, label } = resolvePhaseRunStatus(run.execution);
  if (kind === "idle") {
    return label === "Passed" ? "passed" : "pending";
  }
  return kind;
}

function collectCurrentRunsByStep(
  lineId: string,
  steps: NonNullable<FactoriesFactoryLine["steps"]>,
  stages: FactoryLineStage[],
  workOrders: FactoriesWorkOrder[],
): Map<number, LinePhaseRunCard[]> {
  const runsByStep = new Map<number, LinePhaseRunCard[]>();
  for (const order of workOrders) {
    appendCurrentRunForOrder(order, lineId, steps, stages, runsByStep);
  }
  for (const runs of runsByStep.values()) {
    runs.sort(compareRunsNewestFirst);
  }
  return runsByStep;
}

function executionStepIndex(execution: FactoriesWorkOrderExecution): number | undefined {
  if (execution.stepIndex == null || execution.stepIndex < 0) {
    return undefined;
  }
  return execution.stepIndex;
}

function isValidSavedStageIndex(
  index: number | null | undefined,
  stepCount: number,
  runsExecutionApp: (index: number) => boolean,
): index is number {
  return index != null && index >= 0 && index < stepCount && runsExecutionApp(index);
}

function liveColumnIndexForExecution(
  steps: NonNullable<FactoriesFactoryLine["steps"]>,
  stages: FactoryLineStage[],
  execution: FactoriesWorkOrderExecution,
): number | undefined {
  const stepIndex = executionStepIndex(execution);
  if (stepIndex == null) {
    return undefined;
  }

  const executionAppId = execution.run?.appId?.trim();
  const runsExecutionApp = (index: number) => !executionAppId || steps[index]?.app?.app?.trim() === executionAppId;

  // Dispatch step indexes count custom automations, so the saved stage key
  // decides the phase lane. Custom stage lanes come from collectCustomStageRuns.
  // Phase keys follow step positions, so a step reorder can give the key to
  // another app; the app check below handles that case.
  const stageKey = execution.stageKey?.trim();
  if (stageKey) {
    const stage = stages.find((candidate) => candidate.key === stageKey);
    if ((stage?.kind === "STAGE_KIND_PHASE" && stage.stepIndex == null) || stageKey.startsWith("custom-")) {
      return undefined;
    }
    const savedStageIndex = stage?.stepIndex;
    if (isValidSavedStageIndex(savedStageIndex, steps.length, runsExecutionApp)) {
      return savedStageIndex;
    }
  }

  // Dispatch stepIndex is a snapshot. A later line edit can move that
  // index onto a different automation. Keep the snapshot index when the
  // app still matches; otherwise place the card on the live column with
  // the same app.
  if (stepIndex < steps.length && runsExecutionApp(stepIndex)) {
    return stepIndex;
  }

  if (!executionAppId) {
    return undefined;
  }

  return closestAppColumnIndex(steps, executionAppId, stepIndex);
}

function closestAppColumnIndex(
  steps: NonNullable<FactoriesFactoryLine["steps"]>,
  executionAppId: string,
  stepIndex: number,
): number | undefined {
  const matches: number[] = [];
  for (let index = 0; index < steps.length; index++) {
    if (steps[index]?.app?.app?.trim() === executionAppId) {
      matches.push(index);
    }
  }
  if (matches.length === 0) {
    return undefined;
  }
  if (matches.length === 1) {
    return matches[0];
  }
  return matches.reduce((best, index) => (Math.abs(index - stepIndex) < Math.abs(best - stepIndex) ? index : best));
}

function appendCurrentRunForOrder(
  order: FactoriesWorkOrder,
  lineId: string,
  steps: NonNullable<FactoriesFactoryLine["steps"]>,
  stages: FactoryLineStage[],
  runsByStep: Map<number, LinePhaseRunCard[]>,
): void {
  if (!order.id || order.state === "STATE_CLOSED" || order.state === "STATE_DRAFT") {
    return;
  }

  // A line can have more than one dispatch (traversal) for this order; the
  // board is a compact status summary, so it shows the most recent one —
  // the full history of every dispatch lives in WorkOrderExecutionsList.
  const currentDispatch = latestLineDispatch(order, lineId);
  if (!currentDispatch) {
    return;
  }

  const lineExecutions = dispatchStepRows(currentDispatch);
  if (lineExecutions.length === 0) {
    return;
  }

  const currentStageKey = currentDispatch.currentStageKey?.trim();
  const currentExecutions = currentStageKey
    ? lineExecutions.filter((execution) => execution.stageKey === currentStageKey)
    : lineExecutions;
  const currentExecution = pickCurrentLineExecution(currentExecutions);
  const stepIndex = currentExecution ? liveColumnIndexForExecution(steps, stages, currentExecution) : undefined;
  if (!currentExecution || stepIndex == null) {
    return;
  }

  const card: LinePhaseRunCard = {
    executionId: currentExecution.id ?? `${order.id}-${stepIndex}-${currentExecution.createdAt ?? ""}`,
    workOrderId: order.id,
    order,
    execution: currentExecution,
  };
  const existing = runsByStep.get(stepIndex);
  if (existing) {
    existing.push(card);
    return;
  }
  runsByStep.set(stepIndex, [card]);
}

function latestLineDispatch(order: FactoriesWorkOrder, lineId: string): FactoriesWorkOrderLineDispatch | undefined {
  const dispatches = (order.lineDispatches ?? []).filter((dispatch) => dispatch.line?.id === lineId);
  return dispatches.length > 0 ? pickMostRecentDispatch(dispatches) : undefined;
}

function pickMostRecentDispatch(dispatches: FactoriesWorkOrderLineDispatch[]): FactoriesWorkOrderLineDispatch {
  return dispatches.reduce((latest, candidate) => {
    const latestAt = Date.parse(latest.createdAt ?? "") || 0;
    const candidateAt = Date.parse(candidate.createdAt ?? "") || 0;
    return candidateAt >= latestAt ? candidate : latest;
  });
}

function executionTimestamp(execution: WorkOrderStepRow): number {
  return Date.parse(execution.updatedAt ?? execution.createdAt ?? "") || 0;
}

function isPreferableCurrentExecution(candidate: WorkOrderStepRow, incumbent: WorkOrderStepRow): boolean {
  const candidateStep = executionStepIndex(candidate) ?? -1;
  const incumbentStep = executionStepIndex(incumbent) ?? -1;
  if (candidateStep !== incumbentStep) {
    return candidateStep > incumbentStep;
  }
  const candidateTime = executionTimestamp(candidate);
  const incumbentTime = executionTimestamp(incumbent);
  if (candidateTime !== incumbentTime) {
    return candidateTime > incumbentTime;
  }
  return (candidate.id ?? "") > (incumbent.id ?? "");
}

function pickCurrentLineExecution(executions: WorkOrderStepRow[]): WorkOrderStepRow | null {
  const active = executions.filter(isActiveWorkOrderExecution);
  const candidates = active.length > 0 ? active : executions;
  let best: WorkOrderStepRow | null = null;

  for (const execution of candidates) {
    if (executionStepIndex(execution) == null) {
      continue;
    }
    if (!best || isPreferableCurrentExecution(execution, best)) {
      best = execution;
    }
  }

  return best;
}

function compareRunsNewestFirst(left: LinePhaseRunCard, right: LinePhaseRunCard): number {
  const leftTime = Date.parse(left.execution.updatedAt ?? left.execution.createdAt ?? "") || 0;
  const rightTime = Date.parse(right.execution.updatedAt ?? right.execution.createdAt ?? "") || 0;
  if (leftTime !== rightTime) {
    return rightTime - leftTime;
  }
  return (right.executionId ?? "").localeCompare(left.executionId ?? "");
}

function resolvePhaseTick(runs: LinePhaseRunCard[]): LinePhaseTick {
  let hasRunning = false;
  let hasWaiting = false;
  let hasQueued = false;

  for (const run of runs) {
    const { kind } = resolvePhaseRunStatus(run.execution);
    // Finished failed runs are row-level only — do not drive the phase aggregate.
    if (kind === "running") hasRunning = true;
    else if (kind === "waiting") hasWaiting = true;
    else if (kind === "queued") hasQueued = true;
    else if (isActiveWorkOrderExecution(run.execution)) hasQueued = true;
  }

  if (hasWaiting) return "waiting";
  if (hasRunning) return "running";
  if (hasQueued) return "queued";
  return null;
}
