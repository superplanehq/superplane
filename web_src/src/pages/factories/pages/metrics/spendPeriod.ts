import type { FactoriesFactorySpendPeriod, FactoriesFactorySpendRow } from "@/api-client";
import { rangeLabel } from "./metricsReport";
import { groupedSpend, type SpendGroup, type SpendTotals } from "./spendBreakdown";
import { modelShares, type SpendRankings } from "./spendRanks";

// Keep fractional cents for sums and comparisons. Only round for display.
function cents(micros?: string) {
  return Number(micros ?? 0) / 10_000;
}

function taskAverage({ taskCount, taskCostMicros }: Pick<FactoriesFactorySpendPeriod, "taskCount" | "taskCostMicros">) {
  return taskCount ? cents(taskCostMicros) / taskCount : null;
}

function totalMicros(period: FactoriesFactorySpendPeriod) {
  return Number(period.modelMicros ?? 0) + Number(period.computeMicros ?? 0);
}

function spendTotals(period: FactoriesFactorySpendPeriod): SpendTotals {
  return {
    spend: totalMicros(period) / 10_000,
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

function periodLabel(period: FactoriesFactorySpendPeriod, fallback: string) {
  const from = period.days?.[0]?.date;
  const to = period.days?.at(-1)?.date;
  return from && to ? rangeLabel(from, to) : fallback;
}

function hasIncompleteAttribution(period: FactoriesFactorySpendPeriod) {
  if (!period.runHistoryIncomplete) return false;
  // The spend report uses the nil UUID for charges it cannot link to an automation.
  const unknownAutomationId = "00000000-0000-0000-0000-000000000000";
  return period.automations?.some((row) => row.id === unknownAutomationId && cents(row.spendMicros) !== 0);
}

function automationChanges(current: FactoriesFactorySpendPeriod, previous: FactoriesFactorySpendPeriod) {
  if (hasIncompleteAttribution(current) || hasIncompleteAttribution(previous)) return null;

  const earlier = new Map(previous.automations?.map((row) => [row.id, row]));
  const latest = new Map(current.automations?.map((row) => [row.id, row]));
  const ids = new Set([...latest.keys(), ...earlier.keys()]);
  if (!ids.size) return null;

  const rows = Array.from(ids, (id) => {
    const prior = earlier.get(id);
    const next = latest.get(id);
    const before = Number(prior?.spendMicros ?? 0);
    const after = Number(next?.spendMicros ?? 0);
    return {
      id,
      name: next?.name || prior?.name || "Unknown automation",
      before: before / 10_000,
      after: after / 10_000,
      delta: (after - before) / 10_000,
    };
  });
  rows.sort((a, b) => Math.abs(b.delta) - Math.abs(a.delta) || a.name.localeCompare(b.name));
  return {
    rows,
    delta: (totalMicros(current) - totalMicros(previous)) / 10_000,
    before: periodLabel(previous, "Previous period"),
    after: periodLabel(current, "Selected period"),
  };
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
    changes: previous && automationChanges(current, previous),
  };
}

export type SpendComparison = NonNullable<ReturnType<typeof automationChanges>>;
