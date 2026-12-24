import { useState } from "react";
import type { FactoriesFactoryHealthPeriod, FactoriesFactoryHealthFailure } from "@/api-client";
import { Link } from "@/components/Link/link";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog";
import { useFactoriesLayout } from "../../layout/factoriesLayoutContext";
import { factoryAppRunPath, workOrderDetailPath } from "../../lib/factoryPagePaths";
import { AutomationReliability } from "./AutomationReliability";
import { healthPeriod, healthTotals, type HealthReport } from "./healthReport";
import { MetricCards } from "./MetricCards";
import { dateLabel, formatRate, formatSpend } from "./metricsReport";
import { RecurringFailures, TaskOutliers } from "./HealthActivity";

function healthCards(report: HealthReport, previous?: ReturnType<typeof healthTotals>) {
  const success = {
    name: "Run success rate",
    metric: "successRate",
    value: report.successRate,
    display: report.successRate === null ? "—" : formatRate(report.successRate),
    previous: previous?.successRate ?? null,
    better: "up",
    color: "var(--color-emerald-500)",
  } as const;
  const failedCost = {
    name: "Spend on failed runs",
    metric: "failedSpend",
    value: report.failedSpend,
    display: formatSpend(report.failedSpend),
    previous: previous?.failedSpend ?? null,
    better: "down",
    color: "var(--color-indigo-400)",
  } as const;
  if (report.runsOnly)
    return [
      success,
      {
        name: "Failed runs",
        metric: "failed",
        value: report.failed,
        previous: previous?.failed ?? null,
        better: "down",
        color: "var(--color-rose-400)",
      } as const,
      failedCost,
    ];
  const affected = {
    name: "Tasks with failed runs",
    metric: "affectedTasks",
    value: report.affectedTasks,
    previous: previous?.affectedTasks ?? null,
    better: "down",
    color: "var(--color-rose-400)",
  } as const;
  const repeated = {
    name: "Tasks with repeated failures",
    metric: "repeatedFailureTasks",
    value: report.repeatedFailureTasks,
    previous: previous?.repeatedFailureTasks ?? null,
    better: "down",
    color: "var(--color-amber-500)",
  } as const;
  return [success, affected, failedCost, repeated];
}

const linkStyle = "break-words underline-offset-4 hover:underline focus-visible:underline";
function TaskLink({ taskKey }: { taskKey: string }) {
  const { organizationId, routeSegment } = useFactoriesLayout();
  const number = taskKey.match(/-(\d+)$/)?.[1];
  if (!number) return <span>{taskKey}</span>;
  return (
    <Link className={linkStyle} href={workOrderDetailPath(organizationId, routeSegment, number)}>
      {taskKey}
    </Link>
  );
}

function FailureRow({ run, tasks }: { run: FactoriesFactoryHealthFailure; tasks: HealthReport["tasks"] }) {
  const { organizationId, routeSegment } = useFactoriesLayout();
  const name = run.automationName || "Unknown automation";
  const href =
    run.automationId && run.id && !name.endsWith(" (deleted)")
      ? factoryAppRunPath(organizationId, routeSegment, run.automationId, run.id)
      : undefined;
  return (
    <div className="space-y-1 py-3">
      <div className="flex justify-between gap-3 font-medium">
        {href ? (
          <Link className={linkStyle} href={href}>
            {name}
          </Link>
        ) : (
          <span>{name}</span>
        )}
        <span>{formatSpend(Number(run.costMicros ?? 0) / 10_000)}</span>
      </div>
      <div className="flex flex-wrap gap-x-2 text-xs text-muted-foreground">
        {run.finishedAt && (
          <time dateTime={run.finishedAt}>
            {dateLabel(run.finishedAt)} · {run.finishedAt.slice(11, 16)} UTC
          </time>
        )}
        {run.taskKey &&
          (tasks.get(run.taskKey)?.archived ? <span>{run.taskKey}</span> : <TaskLink taskKey={run.taskKey} />)}
        {run.id && <span title={run.id}>Run {run.id.slice(0, 8)}</span>}
      </div>
      {run.reason && <p className="wrap-anywhere text-rose-600 dark:text-rose-400">{run.reason}</p>}
    </div>
  );
}

export function HealthPanels({
  current,
  previous,
}: {
  current: FactoriesFactoryHealthPeriod;
  previous?: FactoriesFactoryHealthPeriod;
}) {
  const [showFailures, setShowFailures] = useState(false);
  const report = healthPeriod(current);
  const comparable = previous && !current.runHistoryIncomplete && !previous.runHistoryIncomplete;
  const cards = healthCards(report, comparable ? healthTotals(previous.totals) : undefined);
  return (
    <>
      <MetricCards metrics={cards} days={report.days} runCount={report.runs} />
      <div className={report.runsOnly ? "min-w-0" : "grid min-w-0 items-start gap-4 lg:grid-cols-2"}>
        {!current.runDetailsHidden && <RecurringFailures report={report} />}
        {!report.runsOnly && <TaskOutliers report={report} />}
      </div>
      {report.runs > 0 && (
        <AutomationReliability
          report={report}
          onViewAll={current.runDetailsHidden ? undefined : () => setShowFailures(true)}
        />
      )}
      <Dialog open={showFailures} onOpenChange={setShowFailures}>
        <DialogContent className="max-h-[85vh] gap-3 overflow-hidden bg-card sm:max-w-xl">
          <DialogTitle className="pr-6 leading-snug">Failed runs</DialogTitle>
          <DialogDescription className="text-[13px]">
            Runs that failed in this period, most recent first.
          </DialogDescription>
          <div className="min-h-0 divide-y divide-border overflow-y-auto border-t border-border text-[13px]">
            {report.failures.map((run) => (
              <FailureRow key={run.id} run={run} tasks={report.tasks} />
            ))}
          </div>
        </DialogContent>
      </Dialog>
    </>
  );
}
