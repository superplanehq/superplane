import { useState } from "react";
import { EmptyMetrics, MetricsComparison, MetricsLayout } from "./MetricsLayout";
import { useMetricsNavigation } from "./useMetricsNavigation";
import { useTaskLabelsEnabled } from "@/hooks/useTaskLabelsEnabled";
import { formatCompactDuration } from "@/lib/duration";

import { useFactoriesLayout } from "../../layout/factoriesLayoutContext";
import { MetricCards } from "./MetricCards";
import { MetricsOverview } from "./MetricsOverview";
import { MetricsDetails, MetricsWork, type Inspection } from "./MetricsWork";
import { formatRate, formatSpend, type MetricsReport, type MetricsSnapshot } from "./metricsReport";

const columns = "grid min-w-0 grid-cols-1 gap-4 lg:grid-cols-[1.42fr_1fr]";

function failedRunsCard(report: MetricsReport, previous?: MetricsReport) {
  return {
    name: "Failed runs",
    metric: "failed",
    value: report.failed.length,
    previous: previous?.failed.length ?? null,
    better: "down",
    color: "var(--color-rose-400)",
  } as const;
}

function velocityCards(report: MetricsReport, previous?: MetricsReport) {
  if (report.runsOnly) {
    return [
      {
        name: "Finished runs",
        metric: "runs",
        value: report.runs.length,
        previous: previous?.runs.length ?? null,
        color: "var(--color-emerald-500)",
      },
      failedRunsCard(report, previous),
    ] as const;
  }
  const { medianMinutes } = report;
  return [
    {
      name: "Tasks started",
      metric: "started",
      value: report.started.length,
      previous: previous?.started.length ?? null,
      color: "var(--color-indigo-400)",
    },
    {
      name: "Tasks completed",
      metric: "completed",
      value: report.completed.length,
      previous: previous?.completed.length ?? null,
      better: "up",
      color: "var(--color-emerald-500)",
    },
    {
      name: "Tasks rejected",
      metric: "rejected",
      value: report.rejected.length,
      previous: previous?.rejected.length ?? null,
      color: "var(--color-amber-500)",
    },
    {
      name: "Median cycle time",
      metric: "elapsed",
      value: medianMinutes,
      display: medianMinutes === null ? "—" : formatCompactDuration(medianMinutes * 60_000) || "<1m",
      previous: previous?.medianMinutes ?? null,
      better: "down",
      color: "var(--color-sky-400)",
    },
  ] as const;
}

function healthCards(report: MetricsReport, previous?: MetricsReport) {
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
  if (report.runsOnly) return [success, failedRunsCard(report, previous), failedCost];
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

export function MetricsDashboard({ snapshot, sample = false }: { snapshot: MetricsSnapshot; sample?: boolean }) {
  const { organizationId } = useFactoriesLayout();
  const labelsEnabled = useTaskLabelsEnabled(organizationId);
  const navigation = useMetricsNavigation(snapshot, labelsEnabled);
  const { report, previous, view } = navigation;
  const [detail, inspect] = useState<Inspection | null>(null);
  const hasTasksForSpend = view.id === "spend" && report.taskCosts.tasks.length > 0;
  const active = report.runs.length || report.hasTaskActivity || hasTasksForSpend;
  return (
    <MetricsLayout navigation={navigation} sample={sample}>
      {active ? (
        <>
          {view.id === "overview" && <MetricsOverview report={report} previous={previous} />}
          {view.id === "velocity" && (
            <MetricCards metrics={velocityCards(report, previous)} days={report.days} runCount={report.runs.length} />
          )}
          {view.id === "health" && (
            <MetricCards metrics={healthCards(report, previous)} days={report.days} runCount={report.runs.length} />
          )}
          <MetricsWork
            previous={previous}
            labelsEnabled={labelsEnabled}
            view={view.id}
            report={report}
            columns={columns}
            inspect={inspect}
          />
          {previous && <MetricsComparison start={previous.start} end={previous.end} />}
        </>
      ) : (
        <EmptyMetrics />
      )}
      <MetricsDetails detail={detail} close={() => inspect(null)} showLabels={labelsEnabled} report={report} />
    </MetricsLayout>
  );
}
