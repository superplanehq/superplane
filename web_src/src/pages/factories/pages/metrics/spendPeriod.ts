import type { FactoriesFactorySpendPeriod, FactoriesFactorySpendRow } from "@/api-client";
import { groupedSpend, type SpendGroup, type SpendTotals } from "./spendBreakdown";
import { modelShares, type SpendRankings } from "./spendRanks";

// Keep fractional cents for sums and comparisons. Only round for display.
function cents(micros?: string) {
  return Number(micros ?? 0) / 10_000;
}

function taskAverage({ taskCount, taskCostMicros }: Pick<FactoriesFactorySpendPeriod, "taskCount" | "taskCostMicros">) {
  return taskCount ? cents(taskCostMicros) / taskCount : null;
}

function spendTotals(period: FactoriesFactorySpendPeriod): SpendTotals {
  return {
    spend: (Number(period.modelMicros ?? 0) + Number(period.computeMicros ?? 0)) / 10_000,
    model: cents(period.modelMicros),
    compute: cents(period.computeMicros),
    averageTaskCost: taskAverage(period),
  };
}

function spendRow(row: FactoriesFactorySpendRow) {
  return {
    id: row.id || row.name || "",
    name: row.name || row.id || "Unknown",
    spend: cents(row.spendMicros),
  };
}

function taskRows(rows: FactoriesFactorySpendRow[] = []) {
  return rows
    .filter((row) => row.id !== "standalone")
    .map((row) => ({
      ...spendRow(row),
      avatarUrl: row.avatarUrl || undefined,
      taskCount: row.taskCount ?? 0,
      average: taskAverage(row),
    }));
}

function chartRows(period: FactoriesFactorySpendPeriod, group: SpendGroup) {
  if (group === "Resource") return [];
  if (group === "Automation") return period.automations ?? [];
  if (group === "People") return period.people ?? [];
  return period.sources ?? [];
}

export function spendPeriod(
  current: FactoriesFactorySpendPeriod,
  previous: FactoriesFactorySpendPeriod | undefined,
  group: SpendGroup,
) {
  const totals = spendTotals(current);
  const days = (current.days ?? []).map((day) => ({ date: day.date ?? "", ...spendTotals(day) }));
  const buckets = chartRows(current, group).map((row) => ({
    ...spendRow(row),
    separate: row.id === "standalone" || row.id === "unassigned",
    daily: days.map((_, index) => cents(row.dailyMicros?.[index])),
  }));
  const earlier = new Map((previous?.models ?? []).map(spendRow).map((row) => [row.id, row.spend]));
  const rankings: SpendRankings = {
    Models: modelShares((current.models ?? []).map(spendRow), totals.model, earlier),
    People: taskRows(current.people),
    Sources: taskRows(current.sources),
    Labels: taskRows(current.labels),
  };

  return {
    totals,
    previous: previous && spendTotals(previous),
    days,
    breakdown: groupedSpend(group, totals, days, buckets),
    rankings,
    automations: (current.automations ?? []).map((row) => ({
      ...spendRow(row),
      finished: row.finishedRuns ?? 0,
      failed: row.failedRuns ?? 0,
      recentFailures: row.recentFailures ?? [],
    })),
  };
}

export type SpendPeriod = ReturnType<typeof spendPeriod>;
