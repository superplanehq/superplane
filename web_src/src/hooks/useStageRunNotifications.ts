import { useEffect, useRef, useState } from "react";
import { useQueries, useQueryClient } from "@tanstack/react-query";
import type { FactoriesFactoryStageRun, FactoriesFactoryStageRunTask } from "@/api-client";
import { toast } from "sonner";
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
}

export function useStageRunNotifications(organizationId: string, factoryId: string, actions: RunNotificationActions) {
  const key = stageRunTrackingKey(organizationId, factoryId);
  const [tracked, setTracked] = useState(() => readTrackedStageRuns(key));
  const announced = useRef(new Set<string>());
  const queryClient = useQueryClient();
  const observed = useQueries({
    queries: tracked.map(({ runId }) => ({ ...stageRunQuery(organizationId, factoryId, runId), retry: false })),
  });
  const { openRun, openTask, onStart } = actions;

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
    }
    if (!completed.size) return;
    const remaining = tracked.filter((item) => !completed.has(item.runId));
    writeTrackedStageRuns(key, remaining);
    setTracked(remaining);
  }, [observed, openTask, openRun, tracked, key]);
}

function notifyStageRun(
  run: FactoriesFactoryStageRun,
  id: string,
  openTask: RunNotificationActions["openTask"],
  openRun: RunNotificationActions["openRun"],
) {
  const tasks = run.createdTasks ?? [];
  const failure = run.status === "failed";
  const cancelled = run.status === "cancelled";
  const verb = failure ? "failed" : cancelled ? "cancelled" : "finished";
  let description = run.outcomeSummary;
  if (tasks.length) description = tasks.length === 1 ? "Created a task." : `Created ${tasks.length} tasks.`;
  if (failure) description = run.run?.errors?.[0];
  const action =
    tasks.length === 1
      ? { label: "Open task", onClick: () => openTask(tasks[0]) }
      : { label: tasks.length > 1 ? "View tasks" : "View run", onClick: () => openRun(id) };
  const notify = failure ? toast.error : cancelled ? toast.info : toast.success;
  notify(`${run.automationName || "Automation"} ${verb}`, { id: `stage-run-${id}`, description, action });
}
