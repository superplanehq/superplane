import { useId, useState } from "react";
import { ArrowDown, ArrowUpRight } from "lucide-react";
import { Link } from "@/components/Link/link";
import { Badge } from "@/components/reui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import { useFactoriesLayout } from "../../layout/factoriesLayoutContext";
import { factoryAppRunPath, workOrderDetailPath } from "../../lib/factoryPagePaths";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { dateLabel, formatCount, formatSpend } from "./metricsReport";
import {
  recurringFailures,
  type HealthAutomation,
  type HealthReport,
  type HealthTask,
  type RecurringFailure,
} from "./healthReport";

function LastSuccessLink({ automation }: { automation: HealthAutomation }) {
  const { organizationId, routeSegment } = useFactoriesLayout();
  const { id, name, latestSuccessAt, latestSuccessRunId } = automation;
  if (!id || !latestSuccessRunId || name.endsWith(" (deleted)")) return null;
  return (
    <Link
      href={factoryAppRunPath(organizationId, routeSegment, id, latestSuccessRunId)}
      title={latestSuccessAt && dateLabel(latestSuccessAt) + ", " + latestSuccessAt.slice(11, 16) + " UTC"}
      className="inline-flex items-center gap-1 underline decoration-current/40 underline-offset-4 hover:decoration-current"
    >
      Last successful run
      <ArrowUpRight aria-hidden className="size-3 shrink-0" />
    </Link>
  );
}

export function TaskLink({ task }: { task: HealthTask }) {
  const { organizationId, routeSegment } = useFactoriesLayout();
  const number = task.key.match(/-(\d+)$/)?.[1];
  const meta = (
    <span className="mt-1 block truncate text-xs text-muted-foreground">
      {task.key}
      {task.outcome && " · " + task.outcome}
    </span>
  );
  if (!number || task.archived) {
    return (
      <span className="min-w-0 text-left">
        <span className="block truncate font-medium">{task.title}</span>
        {meta}
      </span>
    );
  }
  return (
    <Link
      href={workOrderDetailPath(organizationId, routeSegment, number)}
      className="group min-w-0 text-left"
      title={task.title}
    >
      <span className="flex min-w-0 items-center gap-1 font-medium">
        <span className="truncate underline decoration-current/40 underline-offset-4 group-hover:decoration-current">
          {task.title}
        </span>
        <ArrowUpRight aria-hidden className="size-3 shrink-0" />
      </span>
      {meta}
    </Link>
  );
}

function FailureTasks({ group }: { group: RecurringFailure }) {
  const { reason, count, tasks, automation } = group;
  if (!tasks.length) return <span className="block truncate font-medium">{reason}</span>;
  return (
    <Dialog>
      <DialogTrigger asChild>
        <Button
          variant="link"
          size="sm"
          className="block h-auto max-w-full truncate rounded-sm p-0 text-left underline decoration-current/40 hover:decoration-current"
          title={reason}
        >
          {reason}
        </Button>
      </DialogTrigger>
      <DialogContent className="max-h-[85vh] gap-3 overflow-hidden bg-card sm:max-w-xl">
        <DialogTitle className="pr-6 leading-snug">{reason}</DialogTitle>
        <DialogDescription className="text-[13px]">
          {automation.name} · {formatCount(count)} failures · {formatCount(tasks.length)}{" "}
          {tasks.length === 1 ? "task" : "tasks"}
        </DialogDescription>
        <ul className="min-h-0 min-w-0 divide-y divide-border overflow-y-auto border-t border-border text-[13px]">
          {tasks.map(({ task, count }) => (
            <li key={task.key} className="flex items-center justify-between gap-4 py-3 pr-2">
              <TaskLink task={task} />
              <span className="shrink-0 text-xs text-muted-foreground tabular-nums">
                {formatCount(count)} {count === 1 ? "failure" : "failures"}
              </span>
            </li>
          ))}
        </ul>
      </DialogContent>
    </Dialog>
  );
}

export function RecurringFailures({ report }: { report: HealthReport }) {
  const groups = recurringFailures(report);
  return (
    <section className={cn(factoryCardClassName, "flex min-w-0 flex-col")}>
      <h2 className="flex min-h-14 items-center px-5 text-sm font-semibold">Recurring failures</h2>
      <div className="flex items-center gap-4 border-b border-border px-5 pb-2 text-xs text-muted-foreground">
        <span className="flex-1">Failure reason</span>
        <span>Tasks</span>
        <span className="w-14 text-right">Failures</span>
      </div>
      <ul className="divide-y divide-border/70">
        {groups.map((group) => {
          const { count, tasks, automation, firstFailureAt, lastFailureAt } = group;
          const start = firstFailureAt && dateLabel(firstFailureAt);
          const end = lastFailureAt && dateLabel(lastFailureAt);
          const dates = start && end && start !== end ? start + " – " + end : end;
          return (
            <li
              key={automation.id + (group.nodeId ? ":node:" + group.nodeId : ":reason:" + group.reason)}
              className="flex min-h-16 items-center gap-4 px-5 py-2 text-[13px] tabular-nums"
            >
              <div className="min-w-0 flex-1">
                <FailureTasks group={group} />
                <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground">
                  <span>
                    {automation.name}
                    {dates && " · " + dates}
                  </span>
                  <LastSuccessLink automation={automation} />
                </div>
              </div>
              <span>{formatCount(tasks.length)}</span>
              <span className="w-14 text-right text-rose-600 dark:text-rose-400">{formatCount(count)}</span>
            </li>
          );
        })}
      </ul>
      {!groups.length && <p className="p-5 text-sm text-muted-foreground">No recurring failures in this period.</p>}
    </section>
  );
}

const sorts = { runs: "Runs", failed: "Failures", spend: "Spend" };
type Sort = keyof typeof sorts;
const columns = Object.keys(sorts) as Sort[];
type Baseline = { average: number; limit: number };

function taskOutliers(report: HealthReport) {
  const rows = [...report.tasks.values()];
  if (!rows.length) return [];

  // Keep the baseline fixed when the table shows only open tasks.
  function baseline(key: Sort, minimum = 1): Baseline {
    const total = rows.reduce((sum, row) => sum + row[key], 0);
    return {
      average: total / rows.length,
      limit: Math.max(minimum, Math.ceil((3 * total) / rows.length)),
    };
  }
  const baselines = { runs: baseline("runs"), failed: baseline("failed", 3), spend: baseline("spend") };
  return rows
    .filter((row) => columns.some((key) => row[key] >= baselines[key].limit))
    .map((row) => ({ ...row, baselines }));
}

const formatDecimal = new Intl.NumberFormat("en-US", { maximumFractionDigits: 1 }).format;

function outlierComparison(metric: Sort, value: number, average: number) {
  const multiple = formatDecimal(value / average);
  if (metric === "spend") {
    const cost = average < 5000 ? "less than $0.01" : formatSpend(average / 10_000);
    return `${multiple}× the average of ${cost} per task`;
  }
  const count = average < 1 ? average.toLocaleString("en-US", { maximumSignificantDigits: 2 }) : formatDecimal(average);
  const unit = metric === "runs" ? "run" : "failure";
  return `${multiple}× the average of ${count} ${unit}${count === "1" ? "" : "s"} per task`;
}

function OutlierValue({ metric, value, baseline }: { metric: Sort; value: number; baseline: Baseline }) {
  const display = metric === "spend" ? formatSpend(value / 10_000) : formatCount(value);
  if (value < baseline.limit) return <span className="pr-1.5">{display}</span>;
  const comparison = outlierComparison(metric, value, baseline.average);
  return (
    <span className="justify-self-end">
      <Tooltip>
        <TooltipTrigger asChild>
          <Badge variant={metric === "failed" ? "destructive-light" : "warning-light"} tabIndex={0}>
            {display}
            <span className="sr-only">
              {" "}
              {sorts[metric]} outlier, {comparison}
            </span>
          </Badge>
        </TooltipTrigger>
        <TooltipContent>{comparison}</TooltipContent>
      </Tooltip>
    </span>
  );
}

const taskLine = "grid grid-cols-[minmax(0,1fr)_3rem_4rem_4.25rem] items-center gap-2 px-5 text-right tabular-nums";
export function TaskOutliers({ report }: { report: HealthReport }) {
  const openOnlyId = useId();
  const [openOnly, setOpenOnly] = useState(false);
  const [sort, setSort] = useState<Sort>("spend");
  const visible = taskOutliers(report)
    .filter((row) => !openOnly || row.outcome === "Open")
    .sort((a, b) => b[sort] - a[sort] || b.spend - a.spend)
    .slice(0, 5);
  return (
    <section className={cn(factoryCardClassName, "flex min-w-0 flex-col")}>
      <div className="flex min-h-14 flex-wrap items-center justify-between gap-2 px-5 py-2">
        <h2 className="text-sm font-semibold">Task outliers</h2>
        <label htmlFor={openOnlyId} className="flex cursor-pointer items-center gap-1.5 text-xs text-muted-foreground">
          <Checkbox
            id={openOnlyId}
            className="size-3.5"
            checked={openOnly}
            onChange={(event) => setOpenOnly(event.target.checked)}
          />
          Open only
        </label>
      </div>
      <div className={cn(taskLine, "border-b border-border pb-2 text-xs text-muted-foreground")}>
        <span className="text-left">Task</span>
        {columns.map((key) => (
          <Button
            key={key}
            size="xs"
            variant="link"
            className="h-4 justify-end gap-0.5 px-0 font-normal text-muted-foreground"
            onClick={() => setSort(key)}
            aria-pressed={key === sort}
            aria-label={"Sort by " + sorts[key]}
          >
            {key === sort && <ArrowDown className="size-3" />}
            {sorts[key]}
          </Button>
        ))}
      </div>
      <ul className="divide-y divide-border/70 text-[13px]">
        {visible.map((row) => (
          <li key={row.key} className={cn(taskLine, "min-h-16 py-2")}>
            <TaskLink task={row} />
            {columns.map((key) => (
              <OutlierValue key={key} metric={key} value={row[key]} baseline={row.baselines[key]} />
            ))}
          </li>
        ))}
      </ul>
      {!visible.length && (
        <p className="p-5 text-sm text-muted-foreground">
          {openOnly ? "No open task outliers in this period." : "No task outliers in this period."}
        </p>
      )}
    </section>
  );
}
