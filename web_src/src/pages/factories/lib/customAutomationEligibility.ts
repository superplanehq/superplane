import type { ManualCustomAutomation } from "./customAutomation";
import type { SplitRunFixture } from "../pages/work-order-split-run/splitRunMocks";
import { isClosedWorkOrderDisplayStatus } from "../pages/work-order-split-run/splitRunFooter";
import type { FactoriesWorkOrder, FactoriesWorkOrderExecution, FactoriesWorkOrderLineDispatch } from "@/api-client";
import { currentLineDispatch } from "./currentLineDispatch";

export type ManualAutomationTask = Pick<FactoriesWorkOrder, "state" | "result" | "lineDispatches" | "pullRequests">;

export function eligibleTaskAutomations(automations: readonly ManualCustomAutomation[], task: ManualAutomationTask) {
  const dispatch = currentLineDispatch(task.lineDispatches);
  const inVerify = task.state === "STATE_OPEN" && dispatchIsInVerify(dispatch);
  return automations.filter((automation) => {
    const column = automation.columnKey ?? "verify";
    if (column === "backlog") return task.state === "STATE_DRAFT";
    if (column === "done") return task.state === "STATE_CLOSED" && task.result !== "RESULT_ARCHIVED";
    if (task.state !== "STATE_OPEN" || !dispatch) return false;
    if (column.startsWith("custom-")) {
      return canStartRequiredAutomation(dispatch, automation.id, column);
    }
    if (column === "implement") return canStartImplementAutomation(dispatch, inVerify);
    return inVerify && Boolean(task.pullRequests?.some((pullRequest) => pullRequest.state === "STATE_OPEN"));
  });
}

function canStartRequiredAutomation(dispatch: FactoriesWorkOrderLineDispatch, appId: string, stageKey: string) {
  if (dispatch.currentStageKey !== stageKey) return false;
  const stepIndex =
    dispatch.steps?.findIndex((step) => step.appId === appId && step.stageKey === stageKey && step.manualStart) ?? -1;
  if (stepIndex < 0 || (dispatch.queueItem && (dispatch.queueItem.stepIndex ?? 0) === stepIndex)) return false;
  // Only required executions in this dispatch control duplicate starts. Attached runs are log history.
  const latest = (dispatch.stepExecutions ?? [])
    .filter((execution) => (execution.stepIndex ?? 0) === stepIndex)
    .sort(
      (left, right) =>
        (right.createdAt ?? "").localeCompare(left.createdAt ?? "") || (right.id ?? "").localeCompare(left.id ?? ""),
    )[0];
  return (
    !latest ||
    (latest.state === "STATE_FINISHED" && (latest.result === "RESULT_FAILED" || latest.result === "RESULT_CANCELLED"))
  );
}

function canStartImplementAutomation(dispatch: FactoriesWorkOrderLineDispatch, inVerify: boolean) {
  const executions = dispatch.stepExecutions ?? [];
  const current = dispatch.queueItem ?? executions.filter(executionIsActive).at(-1) ?? furthestExecution(executions);
  return !inVerify && Boolean(current && (current.stepIndex ?? 0) === 0);
}

function executionIsActive(execution: FactoriesWorkOrderExecution) {
  return execution.state === "STATE_PENDING" || execution.state === "STATE_STARTED";
}

function furthestExecution(executions: FactoriesWorkOrderExecution[]) {
  return [...executions].sort(
    (left, right) =>
      (right.stepIndex ?? 0) - (left.stepIndex ?? 0) || (right.updatedAt ?? "").localeCompare(left.updatedAt ?? ""),
  )[0];
}

function dispatchIsInVerify(dispatch?: FactoriesWorkOrderLineDispatch) {
  if (!dispatch || (dispatch.currentStageKey && dispatch.currentStageKey !== "verify") || dispatch.queueItem)
    return false;
  const executions = dispatch.stepExecutions ?? [];
  if (executions.length === 0)
    return (
      dispatch.currentStageKey === "verify" &&
      dispatch.state === "STATE_FINISHED" &&
      dispatch.result === "RESULT_PASSED"
    );
  if (executions.some(executionIsActive)) return false;
  if (!dispatch.currentStageKey) {
    return legacyDispatchReachedVerify(dispatch, executions);
  }
  const furthest = furthestExecution(executions);
  return furthest?.state === "STATE_FINISHED" && furthest.result === "RESULT_PASSED";
}

function legacyDispatchReachedVerify(
  dispatch: FactoriesWorkOrderLineDispatch,
  executions: FactoriesWorkOrderExecution[],
) {
  // The API returns attempts in order. A retry can return to an earlier step.
  const latestAttempt = executions.at(-1);
  return (
    dispatch.state === "STATE_FINISHED" &&
    dispatch.result === "RESULT_PASSED" &&
    latestAttempt?.state === "STATE_FINISHED" &&
    latestAttempt.result === "RESULT_PASSED"
  );
}

export function eligibleColumnAutomations(
  automations: readonly ManualCustomAutomation[],
  columnId: string,
  fixture: SplitRunFixture,
) {
  if (fixture.manualAutomationTask) {
    return eligibleTaskAutomations(automations, fixture.manualAutomationTask).filter(
      (automation) => (automation.columnKey ?? "verify") === columnId,
    );
  }
  return automations.filter((automation) => {
    const savedColumn = automation.columnKey ?? "verify";
    if (savedColumn !== columnId) return false;
    if (savedColumn.startsWith("custom-")) {
      if (
        fixture.currentStageKey !== savedColumn ||
        !fixture.manualStageAppIds?.includes(automation.id) ||
        fixture.queuedStageAppId === automation.id
      )
        return false;
      const latest = [...fixture.phases]
        .reverse()
        .find((phase) => !phase.historyRun && phase.appId === automation.id && phase.columnKey === savedColumn);
      return !latest || latest.status === "failed" || latest.status === "cancelled";
    }
    if (savedColumn === "backlog") return fixture.footer.kind === "draft";
    if (savedColumn === "implement") {
      return (
        fixture.currentStepIndex === 0 &&
        !fixture.canRunVerifyCustomAutomation &&
        (fixture.lineStatus === "running" || fixture.lineStatus === "waiting")
      );
    }
    if (savedColumn === "done") return isClosedWorkOrderDisplayStatus(fixture.footer.status);
    return Boolean(fixture.canRunVerifyCustomAutomation);
  });
}
