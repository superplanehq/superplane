import { useCallback, useMemo, type ReactNode } from "react";
import { useSearchParams } from "react-router";
import type { FactoriesFactoryStageRun } from "@/api-client";
import { usePermissions } from "@/contexts/usePermissions";
import { useTaskRuns } from "@/hooks/useFactoryStageRuns";
import { factoryAutomationRunHistoryPath } from "../../../lib/factoryAutomationRunHistoryPath";
import type { SplitRunPhase } from "../splitRunMocks";
import { taskRunAcknowledgment, taskRunRows } from "./taskRuns";
import { TaskRunsContext, type TaskRunsValue } from "./taskRunsContext";

const NO_RUNS: FactoriesFactoryStageRun[] = [];

type TaskRunsProviderProps = {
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
  const { canAct } = usePermissions();
  const canReadRuns = canAct("canvases", "read");
  const query = useTaskRuns(organizationId, factoryId, orderId, canReadRuns);
  const [, setParams] = useSearchParams();
  const allRuns = (canReadRuns ? query.data : undefined) ?? NO_RUNS;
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
  const value = useMemo<TaskRunsValue | null>(() => {
    if (!canReadRuns) return null;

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
    canReadRuns,
    openRun,
    refetch,
  ]);
  return <TaskRunsContext.Provider value={value}>{children(allRuns)}</TaskRunsContext.Provider>;
}
