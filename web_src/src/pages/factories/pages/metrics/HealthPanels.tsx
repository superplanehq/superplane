import { useRef, useState, type RefObject } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import {
  factoriesListFactoryHealthFailures,
  type FactoriesDescribeFactoryHealthData,
  type FactoriesFactoryHealthPeriod,
  type FactoriesFactoryHealthFailure,
} from "@/api-client";
import { Link } from "@/components/Link/link";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog";
import { factoryQueryKeys } from "@/hooks/useFactoryData";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { useFactoriesLayout } from "../../layout/factoriesLayoutContext";
import { factoryAppRunPath, workOrderDetailPath } from "../../lib/factoryPagePaths";
import { AutomationReliability, type FailureScope } from "./AutomationReliability";
import { healthPeriod, healthTotals, type HealthReport } from "./healthReport";
import { MetricCards } from "./MetricCards";
import { dateLabel, formatRate, formatSpend } from "./metricsReport";
import { RecurringFailures, TaskLink, TaskOutliers } from "./HealthActivity";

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
function TaskKeyLink({ taskKey, archived }: { taskKey?: string; archived?: boolean }) {
  const { organizationId, routeSegment } = useFactoriesLayout();
  if (!taskKey) return null;
  const number = taskKey.match(/-(\d+)$/)?.[1];
  if (archived || !number) return <span>{taskKey}</span>;
  return (
    <Link className={linkStyle} href={workOrderDetailPath(organizationId, routeSegment, number)}>
      {taskKey}
    </Link>
  );
}

function RunLink({
  run,
  label = run.automationName || "Unknown automation",
}: {
  run: FactoriesFactoryHealthFailure;
  label?: string;
}) {
  const { organizationId, routeSegment } = useFactoriesLayout();
  if (!run.automationId || !run.id || run.automationName?.endsWith(" (deleted)")) return <span>{label}</span>;
  return (
    <Link
      className={linkStyle + " underline decoration-current/40"}
      title={run.id}
      href={factoryAppRunPath(organizationId, routeSegment, run.automationId, run.id)}
    >
      {label}
    </Link>
  );
}

function FailureRow({
  run,
  tasks,
  daily,
}: {
  run: FactoriesFactoryHealthFailure;
  tasks: HealthReport["tasks"];
  daily: boolean;
}) {
  const task = run.taskKey ? tasks.get(run.taskKey) : undefined;
  const dailyTask = daily ? task : undefined;
  const runLabel = run.id ? "Run " + run.id.slice(0, 8) : "Run";
  const runLink = <RunLink run={run} label={daily ? runLabel : undefined} />;
  return (
    <div className="space-y-1 py-3">
      <div className="flex justify-between gap-3 font-medium">
        {dailyTask ? <TaskLink task={dailyTask} /> : runLink}
        <span>{formatSpend(Number(run.costMicros ?? 0) / 10_000)}</span>
      </div>
      <div className="flex flex-wrap gap-x-2 text-xs text-muted-foreground">
        {run.finishedAt && (
          <time dateTime={run.finishedAt}>
            {dateLabel(run.finishedAt)} · {run.finishedAt.slice(11, 16)} UTC
          </time>
        )}
        {dailyTask ? runLink : <TaskKeyLink taskKey={run.taskKey} archived={task?.archived} />}
        {!daily && run.id && <span title={run.id}>{runLabel}</span>}
      </div>
      {run.reason && <p className="wrap-anywhere text-rose-600 dark:text-rose-400">{run.reason}</p>}
    </div>
  );
}

type HealthQuery = NonNullable<FactoriesDescribeFactoryHealthData["query"]>;

function FailedRuns({
  query: filters,
  tasks,
  scope,
}: {
  query: HealthQuery;
  tasks: HealthReport["tasks"];
  scope: FailureScope;
}) {
  const { organizationId, factoryId } = useFactoriesLayout();
  const query = scope === "all" ? filters : { ...filters, finishedOn: scope.date, automationIds: [scope.automationId] };
  const result = useInfiniteQuery({
    queryKey: [...factoryQueryKeys.metrics(organizationId, factoryId), "health", "failures", query],
    // Open a fresh first page after the dialog closes, even if the report stays mounted.
    gcTime: 0,
    initialPageParam: "",
    queryFn: async ({ pageParam, signal }) => {
      const response = await factoriesListFactoryHealthFailures(
        withOrganizationHeader({
          organizationId,
          path: { factoryId },
          query: { ...query, cursor: pageParam || undefined },
          signal,
        }),
      );
      return response.data;
    },
    getNextPageParam: (page) => page.nextCursor || undefined,
  });
  const runs = result.data?.pages.flatMap((page) => page.failures ?? []) ?? [];
  return (
    <div className="min-h-0 divide-y divide-border overflow-y-auto border-t border-border text-[13px]">
      {runs.map((run) => (
        <FailureRow key={run.id} run={run} tasks={tasks} daily={scope !== "all"} />
      ))}
      {result.isPending && (
        <p role="status" className="pt-3">
          Loading failed runs…
        </p>
      )}
      {result.isSuccess && !runs.length && <p className="pt-3">No failed runs match these filters.</p>}
      {result.isError ? (
        <div role="alert" className="flex items-center justify-between gap-2 pt-3">
          SuperPlane could not load failed runs.
          <Button
            size="sm"
            variant="outline"
            disabled={result.isFetching}
            onClick={() => void (result.isFetchNextPageError ? result.fetchNextPage() : result.refetch())}
          >
            Try again
          </Button>
        </div>
      ) : (
        result.hasNextPage && (
          <div className="pt-3 text-center">
            <Button
              size="sm"
              variant="outline"
              disabled={result.isFetching}
              onClick={() => void result.fetchNextPage()}
            >
              {result.isFetchingNextPage ? "Loading…" : "Load more"}
            </Button>
          </div>
        )
      )}
    </div>
  );
}

function HealthActivity({ report, showRunDetails }: { report: HealthReport; showRunDetails: boolean }) {
  if (!showRunDetails) return report.runsOnly ? null : <TaskOutliers report={report} />;
  return (
    <div className={report.runsOnly ? "min-w-0" : "grid min-w-0 items-start gap-4 lg:grid-cols-2"}>
      <RecurringFailures report={report} />
      {!report.runsOnly && <TaskOutliers report={report} />}
    </div>
  );
}

export function HealthPanels({
  current,
  previous,
  query,
  reportRef,
}: {
  current: FactoriesFactoryHealthPeriod;
  previous?: FactoriesFactoryHealthPeriod;
  query: HealthQuery;
  reportRef?: RefObject<HTMLElement | null>;
}) {
  const [scope, setScope] = useState<FailureScope | null>(null);
  const failureTrigger = useRef<HTMLButtonElement>(null);
  const reliabilityHeading = useRef<HTMLHeadingElement>(null);
  function openFailures(selection: FailureScope, trigger: HTMLButtonElement) {
    failureTrigger.current = trigger;
    setScope(selection);
  }

  const report = healthPeriod(current);
  const failuresOpen = scope !== null && !current.runDetailsHidden;
  const comparable = previous && !current.runHistoryIncomplete && !previous.runHistoryIncomplete;
  const cards = healthCards(report, comparable ? healthTotals(previous.totals) : undefined);
  return (
    <>
      <MetricCards metrics={cards} days={report.days} runCount={report.runs} />
      <HealthActivity report={report} showRunDetails={!current.runDetailsHidden} />
      {report.runs > 0 && (
        <AutomationReliability
          report={report}
          headingRef={reliabilityHeading}
          onViewFailures={current.runDetailsHidden ? undefined : openFailures}
        />
      )}
      <Dialog open={failuresOpen} onOpenChange={() => setScope(null)}>
        <DialogContent
          className="max-h-[85vh] gap-3 overflow-hidden bg-card sm:max-w-xl"
          onCloseAutoFocus={(event) => {
            event.preventDefault();
            // A refreshed report can remove the selected bar or the entire table.
            const trigger = failureTrigger.current;
            const target = trigger?.isConnected ? trigger : (reliabilityHeading.current ?? reportRef?.current);
            target?.focus();
          }}
        >
          <DialogTitle className="pr-6 leading-snug">Failed runs</DialogTitle>
          <DialogDescription className="text-[13px]">
            {scope && scope !== "all"
              ? `${scope.name} · ${dateLabel(scope.date, true)} UTC`
              : "Runs that failed in this period, most recent first."}
          </DialogDescription>
          {failuresOpen && <FailedRuns query={query} tasks={report.tasks} scope={scope} />}
        </DialogContent>
      </Dialog>
    </>
  );
}
