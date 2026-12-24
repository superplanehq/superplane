import type { FactoriesFactoryMetricVelocityPeriod } from "@/api-client";
import { formatCompactDuration } from "@/lib/duration";
import { MetricCards } from "./MetricCards";
import { ActivityChart } from "./MetricsCharts";
import { VelocityBreakdown } from "./VelocityBreakdown";
import { VelocityCharts } from "./VelocityCharts";
import { VelocityDelivery } from "./VelocityDelivery";
import { velocityPeriod, velocityTotals, type VelocityReport, type VelocityTotals } from "./velocityReport";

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
      name: "Tasks started",
      metric: "started",
      value: report.started,
      previous: previous?.started ?? null,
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
      name: "Tasks rejected",
      metric: "rejected",
      value: report.rejected,
      previous: previous?.rejected ?? null,
      color: "var(--color-amber-500)",
    },
    {
      name: "Median cycle time",
      metric: "elapsed",
      value: elapsed,
      display: elapsed === null ? "—" : formatCompactDuration(elapsed * 60_000) || "<1m",
      previous: previous?.elapsed ?? null,
      better: "down",
      color: "var(--color-sky-400)",
    },
  ] as const;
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
  const runComparisonIncomplete = report.runsOnly && (current.runHistoryIncomplete || previous?.runHistoryIncomplete);
  const cards = velocityCards(
    report,
    previous && !runComparisonIncomplete ? velocityTotals(previous.totals) : undefined,
  );
  return (
    <>
      <MetricCards metrics={cards} days={report.days} runCount={report.runs} />
      {report.runsOnly ? (
        <ActivityChart runs={report.days} />
      ) : (
        <>
          <VelocityCharts report={report} />
          <VelocityDelivery current={current} />
          <VelocityBreakdown report={report} labelsEnabled={labelsEnabled} />
        </>
      )}
    </>
  );
}
