import type {
  FactoriesFactoryMetricVelocityPeriod,
  FactoriesFactoryMetricVelocityRow,
  FactoriesFactoryMetricVelocityTotals,
} from "@/api-client";
import type { TaskGroup } from "./spendRanks";

export function velocityTotals(totals: FactoriesFactoryMetricVelocityTotals = {}) {
  const timedCount = totals.timedTasks ?? 0;
  return {
    started: totals.started ?? 0,
    completed: totals.completed ?? 0,
    rejected: totals.rejected ?? 0,
    failedTasks: totals.failedTasks ?? 0,
    archived: totals.archived ?? 0,
    rejectedAfterStart: totals.rejectedAfterStart ?? 0,
    timedCount,
    elapsed: timedCount ? (totals.medianCycleMinutes ?? 0) : null,
    runs: totals.finishedRuns ?? 0,
    failed: totals.failedRuns ?? 0,
  };
}

export type VelocityTotals = ReturnType<typeof velocityTotals>;
export function deliveryCount(totals: Pick<VelocityTotals, "completed" | "rejected" | "failedTasks">) {
  return totals.completed + totals.rejected + totals.failedTasks;
}

export type VelocityRow = Pick<
  VelocityTotals,
  "started" | "completed" | "rejected" | "failedTasks" | "archived" | "elapsed"
> & {
  id: string;
  name: string;
  avatarUrl?: string;
};
export type VelocityReport = VelocityTotals & {
  days: (VelocityTotals & { date: string })[];
  runsOnly: boolean;
  breakdown: (group: TaskGroup) => { rows: VelocityRow[]; overlap: boolean };
};

function velocityRow(row: FactoriesFactoryMetricVelocityRow): VelocityRow {
  const id = row.id ?? "";
  const name = row.name || id;
  return {
    id,
    name,
    avatarUrl: row.avatarUrl,
    ...velocityTotals(row.totals),
  };
}

export function velocityPeriod(period: FactoriesFactoryMetricVelocityPeriod): VelocityReport {
  const totals = velocityTotals(period.totals);
  const groups = { Sources: period.sources, Labels: period.labels, People: period.people };
  return {
    ...totals,
    days: (period.days ?? []).map((day) => ({ date: day.date ?? "", ...velocityTotals(day.totals) })),
    runsOnly: !period.hasTaskActivity && totals.runs > 0,
    breakdown: (group) => ({
      rows: (groups[group] ?? []).map(velocityRow),
      overlap: group === "Labels" && Boolean(period.overlappingLabels),
    }),
  };
}
