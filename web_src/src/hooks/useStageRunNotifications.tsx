import { useEffect, useRef, useState } from "react";
import { useQueries, useQueryClient } from "@tanstack/react-query";
import type { FactoriesFactoryStageRun, FactoriesFactoryStageRunTask } from "@/api-client";
import { toast } from "sonner";
import { StageRunToast, type StageRunToastTone } from "@/pages/factories/pages/stageRuns/StageRunToast";
import { factoryStageRunsKey, stageRunQuery } from "./useFactoryStageRuns";
import {
  readTrackedStageRuns,
  stageRunTrackingKey,
  STAGE_RUN_STARTED_EVENT,
  writeTrackedStageRuns,
  type TrackedStageRun,
} from "@/pages/factories/lib/stageRunTracking";

interface RunNotificationActions {
  openRun: (id: string) => void;
  openTask: (task: FactoriesFactoryStageRunTask) => void;
  onStart: (stage: string) => void;
  onFinish?: (run: FactoriesFactoryStageRun) => void;
}

export function useStageRunNotifications(organizationId: string, factoryId: string, actions: RunNotificationActions) {
  const key = stageRunTrackingKey(organizationId, factoryId);
  const [tracked, setTracked] = useState(() => readTrackedStageRuns(key));
  const announced = useRef(new Set<string>());
  const queryClient = useQueryClient();
  const observed = useQueries({
    queries: tracked.map(({ runId }) => ({ ...stageRunQuery(organizationId, factoryId, runId), retry: false })),
  });
  const { openRun, openTask, onStart, onFinish } = actions;

  useEffect(() => {
    const onRunStarted = (event: Event) => {
      const detail = (event as CustomEvent<{ key: string; run: TrackedStageRun }>).detail;
      if (detail.key !== key) return;
      setTracked((current) => [...current.filter((item) => item.runId !== detail.run.runId), detail.run]);
      onStart(detail.run.stageKey);
      void queryClient.invalidateQueries({ queryKey: factoryStageRunsKey(organizationId, factoryId) });
    };
    window.addEventListener(STAGE_RUN_STARTED_EVENT, onRunStarted);
    return () => window.removeEventListener(STAGE_RUN_STARTED_EVENT, onRunStarted);
  }, [key, organizationId, factoryId, queryClient, onStart]);

  useEffect(() => {
    const completed = new Set<string>();
    for (const query of observed) {
      const run = query.data;
      const id = run?.run?.id;
      if (!run || !id || run.run?.state !== "STATE_FINISHED" || announced.current.has(id)) continue;
      announced.current.add(id);
      completed.add(id);
      notifyStageRun(run, id, openTask, openRun);
      onFinish?.(run);
    }
    if (!completed.size) return;
    const remaining = tracked.filter((item) => !completed.has(item.runId));
    writeTrackedStageRuns(key, remaining);
    setTracked(remaining);
  }, [observed, openTask, openRun, onFinish, tracked, key]);
}

function notifyStageRun(
  run: FactoriesFactoryStageRun,
  id: string,
  openTask: RunNotificationActions["openTask"],
  openRun: RunNotificationActions["openRun"],
) {
  const tasks = run.createdTasks ?? [];
  const tone: StageRunToastTone =
    run.status === "failed" ? "failure" : run.status === "cancelled" ? "cancelled" : "success";
  const verb = { success: "finished", failure: "failed", cancelled: "cancelled" }[tone];
  const action =
    tasks.length === 1
      ? { label: "Open task", onClick: () => openTask(tasks[0]) }
      : { label: tasks.length > 1 ? "View tasks" : "View run", onClick: () => openRun(id) };
  toast.custom(
    (toastId) => (
      <StageRunToast
        tone={tone}
        title={`${run.automationName || "Automation"} ${verb}`}
        description={stageRunToastDescription(run, tone)}
        action={action}
        onDismiss={() => toast.dismiss(toastId)}
      />
    ),
    { id: `stage-run-${id}`, position: "bottom-right", duration: 8000 },
  );
}

function stageRunToastDescription(run: FactoriesFactoryStageRun, tone: StageRunToastTone) {
  if (tone === "failure") return run.run?.errors?.[0] || run.outcomeSummary;
  const count = run.createdTasks?.length ?? 0;
  if (!count) return run.outcomeSummary;
  const created = count === 1 ? "Created a task" : `Created ${count} tasks`;
  return run.stageName ? `${created} in ${run.stageName}` : created;
}
