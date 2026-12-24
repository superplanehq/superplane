import { useState } from "react";
import type {
  FactoriesFactoryHealthPeriod,
  FactoriesFactoryHealthFailure,
  FactoriesFactoryHealthOpenTask,
} from "@/api-client";
import { Link } from "@/components/Link/link";
import { Badge } from "@/components/reui/badge";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog";
import { formatCompactDuration } from "@/lib/duration";
import { useFactoriesLayout } from "../../layout/factoriesLayoutContext";
import { factoryAppRunPath, workOrderDetailPath } from "../../lib/factoryPagePaths";
import { AutomationReliability } from "./AutomationReliability";
import { healthPeriod, healthTotals, type HealthReport } from "./healthReport";
import { MetricCards } from "./MetricCards";
import { dateLabel, formatRate, formatSpend } from "./metricsReport";
import { OpenTaskAge } from "./OpenTaskAge";
import { TaskTimeChart } from "./TaskTimeChart";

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
  const waiting = {
    name: "Median wait time",
    metric: "waiting",
    value: report.waiting,
    display: report.waiting === null ? "—" : formatCompactDuration(report.waiting * 60_000) || "0m",
    previous: previous?.waiting ?? null,
    better: "down",
    color: "var(--color-amber-500)",
  } as const;
  return [success, affected, failedCost, waiting];
}

export function HealthBody({
  report,
  previous,
  showFailures,
  showTasks,
}: {
  report: HealthReport;
  previous?: ReturnType<typeof healthTotals>;
  showFailures: () => void;
  showTasks: () => void;
}) {
  return (
    <>
      <MetricCards metrics={healthCards(report, previous)} days={report.days} runCount={report.runs} />
      {report.runs > 0 && <AutomationReliability report={report} onViewAll={showFailures} />}
      {!report.runsOnly && (
        <div className="grid min-w-0 gap-4 lg:grid-cols-2">
          <TaskTimeChart report={report} />
          <OpenTaskAge report={report} onViewAll={showTasks} />
        </div>
      )}
    </>
  );
}

const linkStyle = "break-words underline-offset-4 hover:underline focus-visible:underline";
function TaskLink({ taskKey, title }: { taskKey: string; title?: string }) {
  const { organizationId, routeSegment } = useFactoriesLayout();
  const number = taskKey.match(/-(\d+)$/)?.[1];
  const text = title || taskKey;
  if (!number) return <span>{text}</span>;
  return (
    <Link className={linkStyle} href={workOrderDetailPath(organizationId, routeSegment, number)}>
      {text}
    </Link>
  );
}

function FailureRow({ run }: { run: FactoriesFactoryHealthFailure }) {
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
        {run.taskKey && <TaskLink taskKey={run.taskKey} />}
        {run.id && <span title={run.id}>Run {run.id.slice(0, 8)}</span>}
      </div>
      {run.reason && <p className="wrap-anywhere text-rose-600 dark:text-rose-400">{run.reason}</p>}
    </div>
  );
}

function TaskRow({ task, labelsEnabled }: { task: FactoriesFactoryHealthOpenTask; labelsEnabled: boolean }) {
  return (
    <div className="space-y-1 py-3">
      <div className="flex justify-between gap-3 font-medium">
        <TaskLink taskKey={task.key ?? ""} title={task.title} />
        <span className="shrink-0 tabular-nums">{formatCompactDuration((task.ageMinutes ?? 0) * 60_000) || "<1m"}</span>
      </div>
      <p className="text-xs text-muted-foreground">
        {task.key} · {task.ownerName || "No Owner"}
        {task.waitingFor && ` · ${task.waitingFor}`}
      </p>
      {labelsEnabled && !!task.labels?.length && (
        <div className="flex flex-wrap gap-1">
          {task.labels.map((label) => (
            <Badge key={label} variant="outline">
              {label}
            </Badge>
          ))}
        </div>
      )}
    </div>
  );
}

export function HealthPanels({
  current,
  previous,
  labelsEnabled,
}: {
  current: FactoriesFactoryHealthPeriod;
  previous?: FactoriesFactoryHealthPeriod;
  labelsEnabled: boolean;
}) {
  const [detail, setDetail] = useState<"failures" | "tasks" | null>(null);
  const failures = detail === "failures";
  return (
    <>
      <HealthBody
        report={healthPeriod(current)}
        previous={previous && healthTotals(previous.totals)}
        showFailures={() => setDetail("failures")}
        showTasks={() => setDetail("tasks")}
      />
      {detail && (
        <Dialog
          open
          onOpenChange={(open) => {
            if (!open) setDetail(null);
          }}
        >
          <DialogContent className="max-h-[85vh] gap-3 overflow-hidden bg-card sm:max-w-xl">
            <DialogTitle className="pr-6 leading-snug">{failures ? "Failed runs" : "Open tasks"}</DialogTitle>
            <DialogDescription className="text-[13px]">
              {failures
                ? "Runs that failed in this period, most recent first."
                : "Tasks still open at the end of the period, oldest first."}
            </DialogDescription>
            <div className="min-h-0 divide-y divide-border overflow-y-auto border-t border-border text-[13px]">
              {failures
                ? current.failures?.map((run) => <FailureRow key={run.id} run={run} />)
                : current.openTasks?.map((task) => <TaskRow key={task.id} task={task} labelsEnabled={labelsEnabled} />)}
            </div>
          </DialogContent>
        </Dialog>
      )}
    </>
  );
}
