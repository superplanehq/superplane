import type { FactoriesFactoryMetricVelocityPeriod } from "@/api-client";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { formatCompactDuration } from "@/lib/duration";
import { MetricCards } from "./MetricCards";
import { ActivityChart } from "./MetricsCharts";
import { formatRate } from "./metricsReport";
import { VelocityBreakdown } from "./VelocityBreakdown";
import { VelocityDelivery } from "./VelocityDelivery";
import {
  completionSummary,
  velocityPeriod,
  velocityTotals,
  type TaskOutcomes,
  type VelocityReport,
  type VelocityTotals,
} from "./velocityReport";

function CompletionRate({ outcomes }: { outcomes: TaskOutcomes }) {
  if (outcomes.completionRate === null) return "—";
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span className="cursor-help" tabIndex={0}>
          {formatRate(outcomes.completionRate)}
        </span>
      </TooltipTrigger>
      <TooltipContent>{completionSummary(outcomes)}</TooltipContent>
    </Tooltip>
  );
}

function failedRunsCard(report: VelocityReport, previous?: VelocityTotals) {
  return {
    name: "Failed runs",
    metric: "failed",
    value: report.failed,
    previous: previous?.failed ?? null,
    better: "down",
    color: "var(--color-rose-400)",
  } as const;
}

function velocityCards(report: VelocityReport, previous?: VelocityTotals) {
  if (report.runsOnly) {
    return [
      {
        name: "Finished runs",
        metric: "runs",
        value: report.runs,
        previous: previous?.runs ?? null,
        color: "var(--color-emerald-500)",
      },
      failedRunsCard(report, previous),
    ] as const;
  }
  const { elapsed } = report;
  return [
    {
      name: "Tasks opened",
      metric: "created",
      value: report.created,
      previous: previous?.created ?? null,
      color: "var(--color-indigo-400)",
    },
    {
      name: "Tasks completed",
      metric: "completed",
      value: report.completed,
      previous: previous?.completed ?? null,
      better: "up",
      color: "var(--color-emerald-500)",
    },
    {
      name: "Completion rate",
      metric: "completionRate",
      value: report.completionRate,
      display: <CompletionRate outcomes={report.outcomes} />,
      previous: previous?.completionRate ?? null,
      better: "up",
      color: "var(--color-sky-400)",
    },
    {
      name: "Median time to complete",
      metric: "elapsed",
      value: elapsed,
      display: elapsed === null ? "—" : formatCompactDuration(elapsed * 60_000) || "<1m",
      previous: previous?.elapsed ?? null,
      better: "down",
      color: "var(--color-amber-500)",
    },
  ] as const;
}

function hasPRActivity(period: FactoriesFactoryMetricVelocityPeriod) {
  const activity = period.prActivity;
  if (!activity) return false;
  if (activity.githubPending || activity.githubFailed) return true;
  const sources = [activity.created, activity.imported, activity.linked?.prs, activity.github];
  return sources.some((prs) => prs?.length);
}

export function VelocityPanels({
  current,
  previous,
  labelsEnabled,
}: {
  current: FactoriesFactoryMetricVelocityPeriod;
  previous?: FactoriesFactoryMetricVelocityPeriod;
  labelsEnabled: boolean;
}) {
  const report = velocityPeriod(current);
  const showCards = current.hasTaskActivity || report.runsOnly;
  const showDelivery = !report.runsOnly || hasPRActivity(current);
  const runComparisonIncomplete = report.runsOnly && (current.runHistoryIncomplete || previous?.runHistoryIncomplete);
  const cards = velocityCards(
    report,
    previous && !runComparisonIncomplete ? velocityTotals(previous.totals) : undefined,
  );
  return (
    <>
      {showCards && <MetricCards metrics={cards} days={report.days} runCount={report.runs} />}
      {report.runsOnly && <ActivityChart runs={report.days} />}
      {showDelivery && <VelocityDelivery current={current} />}
      {current.hasTaskActivity && <VelocityBreakdown report={report} labelsEnabled={labelsEnabled} />}
    </>
  );
}
