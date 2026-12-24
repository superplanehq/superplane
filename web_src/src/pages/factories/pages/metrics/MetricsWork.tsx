import { useState } from "react";
import { Bot, CheckCircle2, ChevronRight, CircleAlert, Clock3, FileCheck2, GitMerge } from "lucide-react";
import { Badge } from "@/components/reui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog";
import { formatCompactDuration } from "@/lib/duration";
import { cn } from "@/lib/utils";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import {
  dateLabel,
  elapsedMinutes,
  formatCount,
  formatSpend,
  offsetDay,
  spendOf,
  type MetricsReport,
  type MetricsRun,
  type MetricsTask,
} from "./metricsReport";

import type { MetricView } from "./useMetricsNavigation";
import { ActivityChart, SpendChart } from "./MetricsCharts";
import { AutomationReliability } from "./AutomationReliability";
import { OpenTaskAge } from "./OpenTaskAge";
import { TaskTimeChart } from "./TaskTimeChart";
import { VelocityBreakdown } from "./VelocityBreakdown";
import { VelocityDelivery } from "./VelocityDelivery";
import { VelocityCharts } from "./VelocityCharts";
import { SpendBody } from "./SpendPanels";
import { modelRanks, taskRanks } from "./spendRanks";
import { reportTotals, spendBreakdown, type SpendGroup } from "./spendBreakdown";

export interface Inspection {
  title: string;
  description: string;
  tasks?: MetricsTask[];
  runs?: MetricsRun[];
}
type WorkProps = { report: MetricsReport; inspect: (value: Inspection) => void };
const rowStyle = "flex w-full min-w-0 items-center gap-3 px-5 py-3 text-left text-[13px]";
const headingStyle = "px-5 pt-4 pb-2 text-sm font-semibold";

function RecentResults({ report, inspect }: WorkProps) {
  const scans = report.runs.filter((run) => !run.taskId && !run.failure && run.summary);
  const results = [
    ...report.completed.map((task) => ({
      id: task.id,
      title: task.title,
      date: task.completedAt!,
      evidence: task.evidence ?? "Task marked complete",
      isTask: true,
    })),
    ...scans.map((run) => ({
      id: run.id,
      title: run.automation,
      date: run.finishedAt,
      evidence: run.summary!,
      isTask: false,
    })),
  ].sort((a, b) => b.date.localeCompare(a.date));
  const recent = report.runsOnly
    ? results.filter((row, index) => results.findIndex((other) => other.title === row.title) === index).slice(0, 5)
    : results.slice(0, 5);
  return (
    <section className={cn(factoryCardClassName, "min-w-0 pb-1")}>
      <div className="flex items-center justify-between gap-2 px-5 pt-4 pb-2">
        <h2 className="text-sm font-semibold">{report.runsOnly ? "Latest results by automation" : "Recent results"}</h2>
        {results.length > recent.length && (
          <Button
            variant="link"
            size="xs"
            className="h-5 px-0 text-muted-foreground"
            onClick={() =>
              inspect({
                title: "All results",
                description: "Completed tasks and summaries from runs without a task.",
                tasks: report.completed,
                runs: scans,
              })
            }
          >
            View all {formatCount(results.length)}
            <ChevronRight className="size-3" />
          </Button>
        )}
      </div>
      <div className="divide-y divide-border/70">
        {recent.map((row) => {
          const Icon = !row.isTask ? Bot : row.evidence.startsWith("PR #") ? GitMerge : FileCheck2;
          return (
            <div key={row.id} className={rowStyle}>
              <span className="flex size-8 shrink-0 items-center justify-center rounded-full bg-emerald-500/10 text-emerald-700 dark:text-emerald-400">
                <Icon className="size-4" />
              </span>
              <span className="min-w-0 flex-1">
                <span className="block truncate font-medium">{row.title}</span>
                <span className="mt-0.5 block truncate text-xs text-muted-foreground">
                  {row.isTask && <>{row.id} · </>}
                  {row.evidence}
                </span>
              </span>
              <span className="shrink-0 text-xs tabular-nums text-muted-foreground">
                {dateLabel(row.date)}
                <span className="hidden sm:inline"> · {row.date.slice(11, 16)}</span>
              </span>
            </div>
          );
        })}
      </div>
      {!results.length && (
        <p className="px-5 py-6 text-sm text-muted-foreground">No completed tasks or run summaries in this period.</p>
      )}
    </section>
  );
}

function Attention({ report, inspect }: WorkProps) {
  const sources = report.automations
    .filter((group) => group.failed.length)
    .sort((a, b) => b.failed.length - a.failed.length);
  const open = report.open;
  const cutoff = offsetDay(report.end, 1);
  return (
    <section className={cn(factoryCardClassName, "min-w-0 pb-2")}>
      <h2 className={headingStyle}>Needs attention</h2>
      {!sources.length && !open.length && (
        <div className="flex items-center gap-2 px-5 py-6 text-sm text-muted-foreground">
          <CheckCircle2 className="size-4 text-emerald-500" />
          No failures or unfinished tasks.
        </div>
      )}
      {sources.slice(0, 2).map(({ name, failed }) => (
        <div key={name} className={rowStyle}>
          <CircleAlert className="size-4 text-rose-500" />
          <span className="min-w-0 flex-1">
            <span className="block truncate font-medium">{name}</span>
            <span className="mt-0.5 block truncate text-xs text-muted-foreground">{failed[0].failure}</span>
          </span>
          <Badge variant="destructive-light" className="text-rose-700 dark:text-rose-300">
            {formatCount(failed.length)} failed
          </Badge>
        </div>
      ))}
      {open.length > 0 && (
        <>
          <div
            className={cn(
              "mx-5 flex items-center justify-between pb-1 pt-3",
              sources.length > 0 && "mt-1 border-t border-border",
            )}
          >
            <h3 className="text-[13px] font-medium">Oldest open tasks</h3>
            {open.length > 2 && (
              <Button
                variant="link"
                size="xs"
                className="h-5 px-0 text-muted-foreground"
                onClick={() =>
                  inspect({
                    title: "Open tasks",
                    description: "Tasks still open at the end of the period, sorted by first start.",
                    tasks: open,
                  })
                }
              >
                View all {formatCount(open.length)}
                <ChevronRight className="size-3" />
              </Button>
            )}
          </div>
          {open.slice(0, 2).map((task) => (
            <div key={task.id} className={rowStyle}>
              <Clock3 className="size-4 text-amber-500" />
              <span className="min-w-0 flex-1">
                <span className="block truncate font-medium">{task.title}</span>
                <span className="mt-0.5 block truncate text-xs text-muted-foreground">
                  {task.waitingFor ?? task.id}
                </span>
              </span>
              <span className="text-xs tabular-nums text-muted-foreground">
                {formatCompactDuration((elapsedMinutes(task, cutoff) ?? 0) * 60000)}
              </span>
            </div>
          ))}
        </>
      )}
    </section>
  );
}

export function MetricsWork({
  view,
  report,
  previous,
  labelsEnabled,
  inspect,
  columns,
}: WorkProps & { previous?: MetricsReport; labelsEnabled: boolean; view: MetricView; columns: string }) {
  const [group, setGroup] = useState<SpendGroup>("Automation");
  if (view === "health") {
    return (
      <>
        {report.runs.length > 0 && (
          <AutomationReliability
            report={report}
            onViewAll={() =>
              inspect({
                title: "Failed runs",
                description: "Runs that failed in this period, most recent first.",
                runs: report.failed,
              })
            }
          />
        )}
        {!report.runsOnly && (
          <div className="grid min-w-0 gap-4 lg:grid-cols-2">
            <TaskTimeChart report={report} />
            <OpenTaskAge
              report={report}
              onViewAll={() =>
                inspect({
                  title: "Open tasks",
                  description: "Tasks still open at the end of the period, sorted by first start.",
                  tasks: report.open,
                })
              }
            />
          </div>
        )}
      </>
    );
  }
  if (view === "velocity") {
    if (report.runsOnly) return <ActivityChart report={report} />;
    return (
      <>
        <VelocityCharts report={report} />
        <VelocityDelivery report={report} />
        <VelocityBreakdown report={report} labelsEnabled={labelsEnabled} />
      </>
    );
  }
  const breakdown = spendBreakdown(report, group);
  const totals = reportTotals(report);
  if (view === "overview") {
    return (
      <>
        <div className={columns}>
          <RecentResults report={report} inspect={inspect} />
          <SpendChart totals={totals} breakdown={breakdown} onGroupChange={setGroup} />
        </div>
        {(!report.outcomes?.length || report.runsOnly) && (
          <div className={columns}>
            <ActivityChart report={report} />
            <Attention report={report} inspect={inspect} />
          </div>
        )}
      </>
    );
  }
  return (
    <SpendBody
      totals={totals}
      previous={previous && reportTotals(previous)}
      days={report.days}
      breakdown={breakdown}
      onGroupChange={setGroup}
      labelsEnabled={labelsEnabled}
      rankings={{
        Models: modelRanks(report, previous),
        People: taskRanks(report, "People"),
        Sources: taskRanks(report, "Sources"),
        Labels: labelsEnabled ? taskRanks(report, "Labels") : [],
      }}
      automations={report.automations.map(({ name, spend, runs, failed }) => ({
        id: name,
        name,
        spend,
        finished: runs.length,
        failed: failed.length,
        recentFailures: runs
          .slice(0, 24)
          .reverse()
          .map((run) => Boolean(run.failure)),
      }))}
    />
  );
}

export function MetricsDetails({
  detail,
  close,
  showLabels,
  report,
}: {
  detail: Inspection | null;
  close: () => void;
  showLabels: boolean;
  report: MetricsReport;
}) {
  if (!detail) return null;
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) close();
      }}
    >
      <DialogContent className="max-h-[85vh] gap-3 overflow-hidden bg-card sm:max-w-xl">
        <DialogTitle className="pr-6 leading-snug">{detail.title}</DialogTitle>
        <DialogDescription className="text-[13px]">{detail.description}</DialogDescription>
        <div className="min-h-0 divide-y divide-border overflow-y-auto border-t border-border text-[13px]">
          {!detail.tasks?.length && !detail.runs?.length && (
            <p className="py-4 text-muted-foreground">No matching records.</p>
          )}
          {detail.tasks?.map((task) => {
            const minutes = elapsedMinutes(task, task.completedAt ?? offsetDay(report.end, 1));
            const duration = minutes === null ? "—" : formatCompactDuration(minutes * 60_000) || "<1m";
            return (
              <div key={task.id} className="space-y-1 py-3">
                <div className="flex justify-between gap-3 font-medium">
                  <span>{task.title}</span>
                  <span className="shrink-0 tabular-nums">{duration}</span>
                </div>
                <p className="text-xs text-muted-foreground">
                  {task.id} · {task.owner?.name ?? "No Owner"} ·{" "}
                  {task.completedAt ? dateLabel(task.completedAt) : "Open"} ·{" "}
                  {task.evidence ?? task.waitingFor ?? (task.completedAt ? "Completed" : "In progress")}
                </p>
                {showLabels && (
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
          })}
          {detail.runs?.map((run) => (
            <div key={run.id} className="space-y-1 py-3">
              <div className="flex justify-between gap-3 font-medium">
                <span>{run.automation}</span>
                <span>{formatSpend(spendOf([run]))}</span>
              </div>
              <p className="text-xs text-muted-foreground">
                {dateLabel(run.finishedAt)} · {run.id} · {run.taskId ?? "No task link"}
              </p>
              {run.taskId && <p>{report.byId.get(run.taskId)?.title}</p>}
              {run.failure && <p className="text-rose-600 dark:text-rose-400">{run.failure}</p>}
              {run.summary && <p>{run.summary}</p>}
            </div>
          ))}
        </div>
      </DialogContent>
    </Dialog>
  );
}
