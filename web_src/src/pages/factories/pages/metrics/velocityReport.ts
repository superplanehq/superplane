import type {
  FactoriesFactoryMetricVelocityOutcomes,
  FactoriesFactoryMetricVelocityPeriod,
  FactoriesFactoryMetricVelocityRow,
  FactoriesFactoryMetricVelocityTotals,
} from "@/api-client";
import { formatCount } from "./metricsReport";
import type { TaskGroup } from "./spendRanks";

function taskOutcomes(value?: FactoriesFactoryMetricVelocityOutcomes | null) {
  const counts = value ?? {};
  const total = counts.total ?? 0;
  const completed = counts.completed ?? 0;
  return {
    total,
    completed,
    open: (counts.open ?? 0) + (counts.draft ?? 0),
    rejected: (counts.rejected ?? 0) + (counts.prClosed ?? 0),
    archived: counts.archived ?? 0,
    failed: counts.failed ?? 0,
    completionRate: total ? completed / total : null,
  };
}

export type TaskOutcomes = ReturnType<typeof taskOutcomes>;

export function hasPullRequestHistory(period: FactoriesFactoryMetricVelocityPeriod) {
  // The first days can have a rolling merge time even when no PR merged in this period.
  return Boolean(
    period.repositories?.length ||
      period.repositoryMergesIncomplete ||
      period.days?.some((day) => day.createdMedianMergeMinutes != null || day.importedMedianMergeMinutes != null),
  );
}

export function completionSummary({ completed, total }: TaskOutcomes) {
  return `${formatCount(completed)} of ${formatCount(total)} ${total === 1 ? "task" : "tasks"} completed`;
}

export function velocityTotals(totals: FactoriesFactoryMetricVelocityTotals = {}) {
  const outcomes = taskOutcomes(totals.createdTasks);
  return {
    outcomes,
    created: outcomes.total,
    // The count includes earlier tasks completed in this period. The rate follows tasks created in this period.
    completed: totals.completed ?? 0,
    completionRate: outcomes.completionRate,
    elapsed: totals.timedTasks ? (totals.medianCycleMinutes ?? 0) : null,
    runs: totals.finishedRuns ?? 0,
    failed: totals.failedRuns ?? 0,
  };
}

function velocityRows(rows: FactoriesFactoryMetricVelocityRow[] = []) {
  return rows
    .filter((row) => row.totals?.createdTasks?.total)
    .map((row) => ({
      id: row.id ?? "",
      name: row.name || row.id || "",
      avatarUrl: row.avatarUrl,
      outcomes: taskOutcomes(row.totals?.createdTasks),
    }))
    .sort((a, b) => b.outcomes.total - a.outcomes.total || a.name.localeCompare(b.name));
}

export function velocityPeriod(period: FactoriesFactoryMetricVelocityPeriod) {
  const totals = velocityTotals(period.totals);
  const groups = { Sources: period.sources, Labels: period.labels, People: period.people };
  return {
    ...totals,
    asOf: period.asOf,
    days: (period.days ?? []).map((day) => ({ date: day.date ?? "", ...velocityTotals(day.totals) })),
    runsOnly: !period.hasTaskActivity && totals.runs > 0,
    breakdown: (group: TaskGroup) => ({
      rows: velocityRows(groups[group]),
      overlap: group === "Labels" && Boolean(period.totals?.createdTasks?.overlappingLabels),
    }),
  };
}

export type VelocityTotals = ReturnType<typeof velocityTotals>;
export type VelocityReport = ReturnType<typeof velocityPeriod>;
