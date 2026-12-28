import { AlertTriangle, Code, History, Square } from "lucide-react";
import { Link } from "react-router";
import { useEffect, useState } from "react";
import type { RunActivity } from "@/ui/AutomationRunHistory/types";
import { Button } from "@/components/ui/button";
import { useFactoryStageRun } from "@/hooks/useFactoryStageRuns";
import { useCanvas, useCanvasVersion } from "@/hooks/useCanvasData";
import { factoryAutomationRunHistoryPath } from "../../lib/factoryAutomationRunHistoryPath";
import { toRunActivities, taskPageNumber } from "../automationRunHistory/runHistoryData";
import type { StageRunsContextValue } from "./stageRunsContext";
import { StageRunIcon, StageRunStatus } from "./StageRunPresentation";
import { AutomationSparkle } from "./StageRunSymbols";
import {
  STAGE_RUN_STATUSES,
  stageRunDuration,
  stageRunStartLine,
  stageRunTime,
  stageRunSummaryText,
  stageRunStageName,
} from "../../lib/stageRunPresentation";
import type { FactoriesFactoryStageRun, SuperplaneComponentsNode } from "@/api-client";

export type StageRunSummaryContext = Pick<
  StageRunsContextValue,
  "organizationId" | "factoryId" | "factoryKey" | "lineId" | "stages" | "userId" | "openTask"
> &
  Partial<Pick<StageRunsContextValue, "now" | "openHistory">>;

export function StageRunSummary({
  runId,
  exactRun,
  context,
}: {
  runId: string;
  exactRun: boolean;
  context: StageRunSummaryContext;
}) {
  const query = useFactoryStageRun(context.organizationId, context.factoryId, runId, exactRun);
  const run = query.data;
  const version = useCanvasVersion(context.organizationId, run?.run?.canvasId ?? "", run?.run?.versionId ?? "");
  if (query.isPending)
    return (
      <p role="status" className="py-12 text-sm text-muted-foreground">
        Loading run…
      </p>
    );
  if (!run)
    return (
      <div role="alert" className="space-y-3 py-6 text-sm">
        <p>Run details could not be loaded.</p>
        <Button variant="outline" onClick={() => void query.refetch()}>
          Try again
        </Button>
      </div>
    );
  return (
    <LoadedStageRunSummary
      run={run}
      nodes={version.data?.spec?.nodes ?? []}
      versionFailed={version.isError}
      context={context}
    />
  );
}

function LoadedStageRunSummary({
  run,
  nodes,
  versionFailed,
  context,
}: {
  run: FactoriesFactoryStageRun;
  nodes: SuperplaneComponentsNode[];
  versionFailed: boolean;
  context: StageRunSummaryContext;
}) {
  const stageName = stageRunStageName(context.stages, run.stageKey, run.stageName);
  const activities = run.run ? toRunActivities(run.run, [], nodes) : [];
  const finished = run.run?.state === "STATE_FINISHED";
  const [now, setNow] = useState(Date.now);
  const needsClock = context.now === undefined && !finished;
  useEffect(() => {
    if (!needsClock) return;
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [needsClock]);
  const duration = stageRunDuration(run, context.now ?? now);

  return (
    <>
      <p className="flex items-center gap-[7px] text-sm leading-[19px] text-muted-foreground">
        <AutomationSparkle className="size-3.5" aria-hidden />
        {stageName} / Automation run
      </p>
      <div className="mt-[15px] mb-1 flex items-center justify-between gap-4">
        <h2 className="text-[26px] leading-[35px] font-semibold tracking-[-0.035em]">{run.automationName}</h2>
        <StageRunStatus status={run.status} badge />
      </div>
      <p className="text-sm leading-[19px] text-muted-foreground">
        {stageRunStartLine(run, context.userId)} · {finished ? `Finished in ${duration}` : `${duration} elapsed`}
      </p>
      <StageRunResults run={run} context={context} />
      <StageRunActivity run={run} activities={activities} versionFailed={versionFailed} />
      <StageRunSummaryFooter run={run} stageName={stageName} context={context} />
    </>
  );
}

export function StageRunResults({
  run,
  context: { stages, openTask },
}: {
  run: FactoriesFactoryStageRun;
  context: Pick<StageRunSummaryContext, "stages" | "openTask">;
}) {
  const tasks = run.createdTasks ?? [];
  const error = run.run?.errors?.filter(Boolean).join("\n");
  const active = run.run?.state !== "STATE_FINISHED";
  const message = stageRunSummaryText(run);
  return (
    <div className="stage-run-results mt-[17px] space-y-4">
      <RelatedStageRunTask run={run} openTask={openTask} />
      {run.status === "failed" && (
        <div role="alert" className="rounded-md border border-red-500/25 bg-red-500/10 p-4 text-sm">
          <p className="mb-2 flex items-center gap-2 text-base font-semibold">
            <AlertTriangle className="size-4 shrink-0 text-red-600 dark:text-red-300" aria-hidden />
            Run failed
          </p>
          <p className="whitespace-pre-wrap break-words text-muted-foreground">
            {error || "No failure details are available in this summary."}
          </p>
        </div>
      )}
      {tasks.length ? (
        <section aria-label="Created tasks">
          <h3 className="mb-1.5 flex items-center gap-2 text-base font-semibold leading-[22px]">
            <Square className="size-3 text-emerald-600 dark:text-emerald-300" aria-hidden />
            Created tasks ({tasks.length})
          </h3>
          {tasks.map((task) => (
            <div
              key={task.id}
              className="stage-created-task flex items-center justify-between gap-3 border-b border-border bg-emerald-500/5 px-2 py-2.5"
            >
              <div className="min-w-0">
                <p className="text-sm font-medium">{task.title}</p>
                <p className="mt-0.5 text-xs text-muted-foreground">
                  {stageRunStageName(stages, task.stageKey, "Task")} · Created at {stageRunTime(task.createdAt, true)}
                </p>
              </div>
              <Button variant="outline" size="sm" className="shrink-0 rounded-md" onClick={() => openTask(task)}>
                Open task →
              </Button>
            </div>
          ))}
        </section>
      ) : (
        run.status !== "failed" && (
          <div
            className={`rounded-md border p-4 text-sm ${active ? "border-blue-500/25 bg-blue-500/10" : run.taskOutcome === "no-task" ? "border-emerald-300/20 bg-emerald-300/5" : "border-border bg-muted/30"}`}
          >
            <p className="mb-2 flex items-center gap-2 text-base font-semibold">
              <StageRunIcon status={run.status} />
              {message.title}
            </p>
            <p className="text-muted-foreground">{message.body}</p>
          </div>
        )
      )}
    </div>
  );
}

function StageRunActivity({
  run,
  activities,
  versionFailed,
}: {
  run: FactoriesFactoryStageRun;
  activities: RunActivity[];
  versionFailed: boolean;
}) {
  const finished = run.run?.state === "STATE_FINISHED";
  return (
    <section aria-label="Run activity" className="mt-4 min-h-0 flex-1 pb-4">
      <h3 className="mb-1 text-sm font-semibold">Activity</h3>
      {versionFailed && (
        <p className="mb-2 text-xs text-muted-foreground">Step names could not be loaded. Step IDs are shown.</p>
      )}
      {activities.length ? (
        activities.map((activity) => {
          const status = (
            {
              Passed: "completed",
              Failed: "failed",
              Running: "running",
              Pending: "queued",
              Cancelled: "cancelled",
              Cancelling: "cancelling",
              Unknown: "unknown",
            } as const
          )[activity.status];
          const label =
            activity.name === "Source event" && run.trigger === "Manual"
              ? "Run requested"
              : activity.name === "Source event" && run.trigger === "Scheduled"
                ? "Scheduled run started"
                : activity.name;
          return (
            <div
              key={activity.id}
              className="flex min-h-[33px] items-center gap-[7px] border-b border-border py-1.5 text-sm"
            >
              <StageRunIcon status={status} />
              <span className="min-w-0 flex-1 truncate">{label}</span>
              {activity.name === "Source event" ? (
                <span className="text-xs tabular-nums text-muted-foreground">
                  {stageRunTime(activity.recordedAt, true)}
                </span>
              ) : (
                <span className="text-xs text-muted-foreground">{STAGE_RUN_STATUSES[status]}</span>
              )}
            </div>
          );
        })
      ) : (
        <p className="text-sm text-muted-foreground">
          {finished ? "No activity was recorded for this run." : "Waiting for the automation to start."}
        </p>
      )}
    </section>
  );
}

function StageRunSummaryFooter({
  run,
  stageName,
  context,
}: {
  run: FactoriesFactoryStageRun;
  stageName?: string;
  context: StageRunSummaryContext;
}) {
  const canvasId = run.run?.canvasId;
  const runId = run.run?.id;
  return (
    <footer className="stage-run-footer mt-auto flex flex-wrap items-center justify-between gap-3 border-t border-border pt-3">
      {run.stageKey && context.openHistory && (
        <Button
          variant="ghost"
          size="sm"
          className="gap-2 px-0 text-muted-foreground"
          onClick={() => context.openHistory?.(run.stageKey!)}
        >
          <History className="size-3.5" aria-hidden />
          {stageName} run history
        </Button>
      )}
      {canvasId && runId && <StageRunLogsLink canvasId={canvasId} runId={runId} context={context} />}
    </footer>
  );
}

function StageRunLogsLink({
  canvasId,
  runId,
  context,
}: {
  canvasId: string;
  runId: string;
  context: StageRunSummaryContext;
}) {
  const canvas = useCanvas(context.organizationId, canvasId);
  if (canvas.isPending || canvas.isFetching) return null;
  if (!canvas.isSuccess || canvas.data?.metadata?.factoryId !== context.factoryId) {
    return <p className="text-sm text-muted-foreground">Logs and outputs are unavailable.</p>;
  }

  const href = factoryAutomationRunHistoryPath(context.organizationId, context.factoryKey, canvasId, runId, {
    from: "lines",
    lineId: context.lineId,
  });
  return (
    <Button asChild variant="link" size="sm" className="gap-2 px-0">
      <Link to={href}>
        <Code className="size-3.5" aria-hidden />
        View logs and outputs
      </Link>
    </Button>
  );
}

function RelatedStageRunTask({
  run,
  openTask,
}: {
  run: FactoriesFactoryStageRun;
  openTask: StageRunSummaryContext["openTask"];
}) {
  const relatedTask = run.run?.task;
  if (!relatedTask || run.createdTasks?.some((task) => task.id === relatedTask.id)) return null;
  return (
    <div className="flex items-center justify-between gap-3 border-b border-border py-2 text-sm">
      <span>Related task · {relatedTask.title}</span>
      <Button
        variant="outline"
        size="sm"
        onClick={() => openTask({ ...relatedTask, number: taskPageNumber(relatedTask.key) })}
      >
        Open task →
      </Button>
    </div>
  );
}
