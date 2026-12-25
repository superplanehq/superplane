import { describe, expect, it } from "bun:test";
import type {
  FactoriesFactoryLine,
  FactoriesLineRef,
  FactoriesWorkOrder,
  FactoriesWorkOrderExecution,
  FactoriesWorkOrderLineDispatch,
} from "@/api-client";
import {
  buildLinePhaseBoard,
  collectLineVerifyOrders,
  lineStageColumns,
  visibleLineStageColumns,
} from "./linePhaseRuns";

const APPS = [
  { id: "app-plan", name: "plan" },
  { id: "app-build", name: "build" },
  { id: "app-demo", name: "demo" },
];

const LINE: FactoriesFactoryLine = {
  id: "line-1",
  name: "poc",
  steps: [{ app: { app: "app-plan" } }, { app: { app: "app-build" } }, { app: { app: "app-demo" } }],
};

type TestExecution = FactoriesWorkOrderExecution & { line?: FactoriesLineRef };

function order(id: string, title: string, executions: TestExecution[]): FactoriesWorkOrder {
  const dispatchesByLineId = new Map<string, FactoriesWorkOrderLineDispatch>();
  for (const { line, ...execution } of executions) {
    const lineId = line?.id ?? "unknown";
    const dispatch = dispatchesByLineId.get(lineId);
    if (dispatch) {
      dispatch.stepExecutions = [...(dispatch.stepExecutions ?? []), execution];
      continue;
    }
    dispatchesByLineId.set(lineId, {
      id: `dispatch-${id}-${lineId}`,
      line,
      createdAt: execution.createdAt,
      state: "STATE_FINISHED",
      result: "RESULT_PASSED",
      stepExecutions: [execution],
    });
  }
  return { id, title, state: "STATE_OPEN", lineDispatches: [...dispatchesByLineId.values()] };
}

describe("collectLineVerifyOrders", () => {
  it("moves a waiting order that passed the last stage into Verify", () => {
    const waiting = order("wo-wait", "Waiting review", [
      {
        id: "e-last",
        line: { id: "line-1", name: "poc" },
        step: "demo",
        stepIndex: 2,
        state: "STATE_FINISHED",
        result: "RESULT_PASSED",
        createdAt: "2026-08-11T12:00:00.000Z",
        updatedAt: "2026-08-11T12:00:00.000Z",
      },
    ]);

    const board = buildLinePhaseBoard(LINE, [waiting], APPS);
    const verify = collectLineVerifyOrders([waiting], LINE);

    expect(verify.map((entry) => entry.id)).toEqual(["wo-wait"]);
    expect(visibleLineStageColumns(board, verify).flatMap((column) => column.runs)).toEqual([]);
    expect(
      visibleLineStageColumns(board, verify, false)
        .flatMap((column) => column.runs)
        .map((run) => run.workOrderId),
    ).toEqual(["wo-wait"]);
  });

  it("keeps a passed task on the last stage when that stage stops it", () => {
    const stopped = order("wo-stopped", "Stopped on demo", [
      {
        id: "e-last",
        line: { id: "line-1", name: "poc" },
        step: "demo",
        stepIndex: 2,
        stageKey: "phase-2",
        state: "STATE_FINISHED",
        result: "RESULT_PASSED",
        createdAt: "2026-08-11T12:00:00.000Z",
      },
    ]);
    stopped.lineDispatches![0]!.currentStageKey = "phase-2";
    stopped.lineDispatches![0]!.state = "STATE_FINISHED";

    const board = buildLinePhaseBoard(LINE, [stopped], APPS);

    expect(collectLineVerifyOrders([stopped], LINE)).toEqual([]);
    expect(board.flatMap((column) => column.runs).map((run) => run.workOrderId)).toEqual(["wo-stopped"]);
  });

  it("uses the dispatch current stage when an empty Verify stage owns the task", () => {
    const waiting = order("wo-current-verify", "Waiting review", [
      {
        id: "e-first",
        line: { id: "line-1", name: "poc" },
        step: "plan",
        stepIndex: 0,
        stageKey: "phase-0",
        state: "STATE_FINISHED",
        result: "RESULT_PASSED",
        createdAt: "2026-08-11T12:00:00.000Z",
      },
    ]);
    waiting.lineDispatches![0]!.currentStageKey = "verify";
    waiting.lineDispatches![0]!.state = "STATE_FINISHED";

    const board = buildLinePhaseBoard(LINE, [waiting], APPS);
    const verify = collectLineVerifyOrders([waiting], LINE);

    expect(verify.map((entry) => entry.id)).toEqual(["wo-current-verify"]);
    expect(board.flatMap((column) => column.runs)).toEqual([]);
  });

  it("leaves Verify when a retry on another line stops in an earlier stage", () => {
    const task: FactoriesWorkOrder = {
      id: "wo-retried",
      state: "STATE_OPEN",
      lineDispatches: [
        {
          line: { id: "older-line" },
          createdAt: "2026-08-11T12:00:00Z",
          updatedAt: "2026-08-11T14:00:00Z",
          state: "STATE_FINISHED",
          result: "RESULT_PASSED",
          currentStageKey: "phase-0",
        },
        {
          line: { id: LINE.id },
          createdAt: "2026-08-11T13:00:00Z",
          updatedAt: "2026-08-11T13:30:00Z",
          state: "STATE_FINISHED",
          result: "RESULT_PASSED",
          currentStageKey: "verify",
        },
      ],
    };
    expect(collectLineVerifyOrders([task], LINE)).toEqual([]);
  });

  it("keeps a failed last stage on the stage column", () => {
    const failed = order("wo-failed", "Failed implement", [
      {
        id: "e-fail",
        line: { id: "line-1", name: "poc" },
        step: "demo",
        stepIndex: 2,
        state: "STATE_FINISHED",
        result: "RESULT_FAILED",
        createdAt: "2026-08-11T12:00:00.000Z",
        updatedAt: "2026-08-11T12:00:00.000Z",
      },
    ]);

    const board = buildLinePhaseBoard(LINE, [failed], APPS);
    const verify = collectLineVerifyOrders([failed], LINE);

    expect(verify).toEqual([]);
    expect(lineStageColumns(board)[2]?.runs.map((run) => run.workOrderId)).toEqual(["wo-failed"]);
  });

  it("places a failed retry on its earlier stage instead of Verify", () => {
    const retried = order("wo-retry", "Retry failed", [
      {
        id: "passed-demo",
        line: { id: LINE.id },
        stepIndex: 2,
        state: "STATE_FINISHED",
        result: "RESULT_PASSED",
      },
      {
        id: "failed-retry",
        line: { id: LINE.id },
        stepIndex: 0,
        state: "STATE_FINISHED",
        result: "RESULT_FAILED",
      },
    ]);

    const board = buildLinePhaseBoard(LINE, [retried], APPS);
    expect(collectLineVerifyOrders([retried], LINE)).toEqual([]);
    expect(board[0].runs.map((run) => run.executionId)).toEqual(["failed-retry"]);
    expect(board[2].runs).toEqual([]);
  });

  it("leaves a closed order off Verify so Done can collect it", () => {
    const closed: FactoriesWorkOrder = {
      ...order("wo-closed", "Closed after last stage", [
        {
          id: "e-last",
          line: { id: "line-1", name: "poc" },
          step: "demo",
          stepIndex: 2,
          state: "STATE_FINISHED",
          result: "RESULT_PASSED",
          createdAt: "2026-08-11T12:00:00.000Z",
          updatedAt: "2026-08-11T12:00:00.000Z",
        },
      ]),
      state: "STATE_CLOSED",
    };

    expect(collectLineVerifyOrders([closed], LINE)).toEqual([]);
  });

  describe("when a custom stage is the last line stage", () => {
    const CUSTOM_KEY = "custom-docs";
    const CUSTOM_LAST_LINE: FactoriesFactoryLine = {
      id: "line-1",
      name: "poc",
      steps: [{ app: { app: "app-plan" } }, { app: { app: "app-docs" } }],
      stages: [
        { id: "backlog", key: "backlog", name: "Backlog", kind: "STAGE_KIND_BACKLOG" },
        { id: "phase-0", key: "phase-0", name: "Plan", kind: "STAGE_KIND_PHASE", stepIndex: 0 },
        { id: "docs", key: CUSTOM_KEY, name: "Update docs", kind: "STAGE_KIND_PHASE" },
        { id: "verify", key: "verify", name: "Verify", kind: "STAGE_KIND_PHASE", autoAdvance: false },
        { id: "done", key: "done", name: "Done", kind: "STAGE_KIND_DONE" },
      ],
    };

    function orderWithCustomStage(id: string, customStep: Partial<TestExecution>): FactoriesWorkOrder {
      return order(id, id, [
        {
          id: `${id}-plan`,
          line: { id: "line-1", name: "poc" },
          step: "plan",
          stepIndex: 0,
          stageKey: "phase-0",
          state: "STATE_FINISHED",
          result: "RESULT_PASSED",
          createdAt: "2026-08-11T12:00:00.000Z",
        },
        {
          id: `${id}-docs`,
          line: { id: "line-1", name: "poc" },
          step: "Update Docs",
          stepIndex: 1,
          stageKey: CUSTOM_KEY,
          createdAt: "2026-08-11T12:10:00.000Z",
          ...customStep,
        },
      ]);
    }

    it("moves a waiting order that passed the custom stage into Verify", () => {
      const waiting = orderWithCustomStage("wo-docs-passed", { state: "STATE_FINISHED", result: "RESULT_PASSED" });
      const verify = collectLineVerifyOrders([waiting], CUSTOM_LAST_LINE);

      expect(verify.map((entry) => entry.id)).toEqual(["wo-docs-passed"]);
    });

    it("moves a waiting order to Verify when the custom stage has no automation", () => {
      const waiting = order("wo-plan-passed", "wo-plan-passed", [
        {
          id: "wo-plan-passed-plan",
          line: { id: "line-1", name: "poc" },
          step: "plan",
          stepIndex: 0,
          stageKey: "phase-0",
          state: "STATE_FINISHED",
          result: "RESULT_PASSED",
          createdAt: "2026-08-11T12:00:00.000Z",
        },
      ]);
      const line = { ...CUSTOM_LAST_LINE, steps: [{ app: { app: "app-plan" } }] };
      const verify = collectLineVerifyOrders([waiting], line);

      expect(verify.map((entry) => entry.id)).toEqual(["wo-plan-passed"]);
    });

    it("keeps a running custom stage off Verify", () => {
      const running = orderWithCustomStage("wo-docs-running", { state: "STATE_STARTED" });
      expect(collectLineVerifyOrders([running], CUSTOM_LAST_LINE)).toEqual([]);
    });
  });

  it("keeps a task in its source-list place when updated_at changes", () => {
    const first = order("wo-first", "First review", [
      {
        id: "e-first",
        line: { id: "line-1", name: "poc" },
        step: "demo",
        stepIndex: 2,
        state: "STATE_FINISHED",
        result: "RESULT_PASSED",
        createdAt: "2026-08-11T12:00:00.000Z",
        updatedAt: "2026-08-11T12:00:00.000Z",
      },
    ]);
    const second = order("wo-second", "Second review", [
      {
        id: "e-second",
        line: { id: "line-1", name: "poc" },
        step: "demo",
        stepIndex: 2,
        state: "STATE_FINISHED",
        result: "RESULT_PASSED",
        createdAt: "2026-08-11T12:00:00.000Z",
        updatedAt: "2026-08-11T12:00:00.000Z",
      },
    ]);
    first.updatedAt = "2026-01-01T00:00:00.000Z";
    second.updatedAt = "2026-02-01T00:00:00.000Z";
    const bumpedSecond = { ...second, updatedAt: "2026-03-01T00:00:00.000Z" };
    expect(collectLineVerifyOrders([first, bumpedSecond], LINE).map((entry) => entry.id)).toEqual([
      "wo-first",
      "wo-second",
    ]);
  });
});
