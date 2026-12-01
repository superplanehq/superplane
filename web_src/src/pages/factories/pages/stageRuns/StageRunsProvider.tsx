import { useCallback, useEffect, useState, type ReactNode } from "react";
import { useSearchParams } from "react-router";
import type { FactoriesFactoryStageRun, FactoriesWorkOrder, FactoriesFactoryStageRunTask } from "@/api-client";
import { useMe } from "@/hooks/useMe";
import { useFactoryStageRunSummaries } from "@/hooks/useFactoryStageRuns";
import { useStageRunNotifications } from "@/hooks/useStageRunNotifications";
import { useStageRunDesign } from "@/hooks/useStageRunDesign";
import { StageRunsContext } from "./stageRunsContext";
import { StageRunDialogs } from "./StageRunDialogs";
import "./stageRuns.css";

type StageRunsProviderProps = {
  children: ReactNode;
  organizationId: string;
  factoryId: string;
  factoryKey: string;
  lineId?: string;
  stages: Array<{ key?: string; name?: string }>;
  onOpenWorkOrder: (id: string, order?: FactoriesWorkOrder) => void;
};

/** Board consumers fall back to the previous design when this context is absent. */
export function StageRunsProvider(props: StageRunsProviderProps) {
  if (!useStageRunDesign(props.organizationId)) return props.children;
  return <EnabledStageRunsProvider {...props} />;
}

function EnabledStageRunsProvider({
  children,
  organizationId,
  factoryId,
  factoryKey,
  lineId,
  stages,
  onOpenWorkOrder,
}: StageRunsProviderProps) {
  const summaries = useFactoryStageRunSummaries(organizationId, factoryId, lineId);
  const { data: me } = useMe(false, organizationId);
  const [, setParams] = useSearchParams();
  const [now, setNow] = useState(Date.now);
  const [activeOpen, setActiveOpen] = useState<Record<string, boolean>>({});
  const openRun = useCallback(
    (id: string) =>
      setParams((current) => {
        const next = new URLSearchParams(current);
        next.set("stageRun", id);
        return next;
      }),
    [setParams],
  );
  const openHistory = (stage: string, active = false) =>
    setParams((current) => {
      const next = new URLSearchParams(current);
      next.set("stageHistory", stage);
      next.delete("stageRun");
      next.set("stageRunStatus", active ? "active" : "all");
      next.delete("stageRunAutomation");
      next.delete("stageRunSearch");
      return next;
    });
  const openTask = useCallback(
    (task: FactoriesFactoryStageRunTask) => {
      if (task.id) onOpenWorkOrder(task.id, { id: task.id, number: task.number, title: task.title });
    },
    [onOpenWorkOrder],
  );

  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);

  const onStart = useCallback((stage: string) => setActiveOpen((current) => ({ ...current, [stage]: true })), []);
  const [finishedRunTasks, setFinishedRunTasks] = useState<Record<string, string>>({});
  const onFinish = useCallback(
    (run: FactoriesFactoryStageRun) => setFinishedRunTasks((current) => ({ ...current, ...tasksCreatedBy(run) })),
    [],
  );
  useStageRunNotifications(organizationId, factoryId, { openRun, openTask, onStart, onFinish });
  const activeRuns = summaries.data?.stages?.flatMap((stage) => stage.runs ?? []) ?? [];
  const newTasks = Object.assign({}, ...activeRuns.map(tasksCreatedBy), finishedRunTasks);

  return (
    <StageRunsContext.Provider
      value={{
        organizationId,
        factoryId,
        factoryKey,
        lineId,
        stages,
        summaries: summaries.data?.stages ?? [],
        loading: summaries.isPending,
        error: summaries.isError,
        retry: () => void summaries.refetch(),
        now,
        userId: me?.id,
        activeOpen,
        setActiveOpen: (stage, open) => setActiveOpen((current) => ({ ...current, [stage]: open })),
        openHistory,
        openRun,
        openTask,
        newTasks,
      }}
    >
      {children}
      <StageRunDialogs />
    </StageRunsContext.Provider>
  );
}

function tasksCreatedBy(run: FactoriesFactoryStageRun): Record<string, string> {
  return Object.fromEntries(
    (run.createdTasks ?? []).flatMap((task) => (task.id ? [[task.id, run.automationName || "Automation"]] : [])),
  );
}
