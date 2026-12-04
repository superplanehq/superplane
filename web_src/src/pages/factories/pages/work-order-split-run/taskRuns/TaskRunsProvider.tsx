import { useCallback, useMemo, type ReactNode } from "react";
import { useSearchParams } from "react-router";
import type { FactoriesFactoryStageRun } from "@/api-client";
import { useTaskRuns } from "@/hooks/useFactoryStageRuns";
import { factoryAutomationRunHistoryPath } from "../../../lib/factoryAutomationRunHistoryPath";
import type { SplitRunPhase } from "../splitRunMocks";
import { taskRunAcknowledgment, taskRunRows } from "./taskRuns";
import { TaskRunsContext, type TaskRunsValue } from "./taskRunsContext";

const NO_RUNS: FactoriesFactoryStageRun[] = [];

type TaskRunsProviderProps = {
  enabled: boolean;
  organizationId?: string;
  factoryId?: string;
  factoryKey?: string;
  orderId?: string;
  orderNumber?: string;
  lineId?: string;
  phases: SplitRunPhase[];
  canRetry: boolean;
  children: (runs: FactoriesFactoryStageRun[]) => ReactNode;
};

/** Loads the task's automation runs once for the chat and the timeline. */
export function TaskRunsProvider({
  enabled,
  organizationId = "",
  factoryId = "",
  factoryKey = "",
  orderId = "",
  orderNumber,
  lineId,
  phases,
  canRetry,
  children,
}: TaskRunsProviderProps) {
  const query = useTaskRuns(organizationId, factoryId, orderId, enabled);
  const [, setParams] = useSearchParams();
  const allRuns = query.data ?? NO_RUNS;
  const openRun = useCallback(
    (runId: string) =>
      setParams((current) => {
        const next = new URLSearchParams(current);
        next.set("stageRun", runId);
        return next;
      }),
    [setParams],
  );
  const refetch = query.refetch;
  const loadFailed = query.isError;
  const refreshing = query.isFetching;
  const value = useMemo<TaskRunsValue>(() => {
    const acknowledgment = taskRunAcknowledgment(allRuns);
    return {
      organizationId,
      factoryId,
      runs: taskRunRows(allRuns, phases),
      acknowledgment,
      loadFailed,
      refreshing,
      canRetry,
      openRun,
      runDetailsHref: (run) =>
        run.run?.canvasId && run.run.id && factoryKey
          ? factoryAutomationRunHistoryPath(organizationId, factoryKey, run.run.canvasId, run.run.id, {
              from: "lines",
              lineId,
              orderNumber,
            })
          : undefined,
      refresh: async () => {
        await refetch();
      },
    };
  }, [
    allRuns,
    phases,
    organizationId,
    factoryId,
    factoryKey,
    lineId,
    orderNumber,
    loadFailed,
    refreshing,
    canRetry,
    openRun,
    refetch,
  ]);
  if (!enabled) return children(NO_RUNS);
  return <TaskRunsContext.Provider value={value}>{children(allRuns)}</TaskRunsContext.Provider>;
}
