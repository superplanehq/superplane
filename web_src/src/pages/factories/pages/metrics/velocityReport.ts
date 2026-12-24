import type {
  FactoriesFactoryMetricVelocityPeriod,
  FactoriesFactoryMetricVelocityRow,
  FactoriesFactoryMetricVelocityTotals,
} from "@/api-client";
import { elapsedMinutes, median, type MetricsReport, type MetricsTask } from "./metricsReport";
import { groupsFor, type TaskGroup } from "./spendRanks";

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
  owner: MetricsTask["owner"];
};
export type VelocityReport = VelocityTotals & {
  days: (Omit<VelocityTotals, "timedCount" | "rejectedAfterStart"> & { date: string })[];
  runsOnly: boolean;
  breakdown: (group: TaskGroup) => { rows: VelocityRow[]; overlap: boolean };
};

function velocityRow(row: FactoriesFactoryMetricVelocityRow): VelocityRow {
  const id = row.id ?? "";
  const name = row.name || id;
  return {
    id,
    name,
    owner: id === "unassigned" ? undefined : { id, name, avatarUrl: row.avatarUrl },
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

export function previewVelocityTotals(report: MetricsReport): VelocityTotals {
  return {
    started: report.started.length,
    completed: report.completed.length,
    rejected: report.rejected.length,
    failedTasks: report.failedTasks.length,
    archived: report.archived.length,
    rejectedAfterStart: report.rejected.filter((task) => task.startedAt).length,
    timedCount: report.timedCount,
    elapsed: report.medianMinutes,
    runs: report.runs.length,
    failed: report.failed.length,
  };
}

export function previewVelocity(report: MetricsReport): VelocityReport {
  return {
    ...previewVelocityTotals(report),
    days: report.days,
    runsOnly: report.runsOnly,
    breakdown: (group) => previewBreakdown(report, group),
  };
}

function previewBreakdown(report: MetricsReport, group: TaskGroup) {
  type Row = Omit<VelocityRow, "elapsed"> & { minutes: number[] };
  const rows = new Map<string, Row>();
  let overlap = false;
  for (const event of ["started", "completed", "rejected", "failedTasks", "archived"] as const) {
    for (const task of report[event]) {
      const groups = groupsFor(task, group);
      if (groups.length > 1) overlap = true;
      const minutes = event === "completed" ? elapsedMinutes(task) : null;
      for (const item of groups) {
        const row: Row = rows.get(item.id) ?? {
          ...item,
          owner: task.owner,
          started: 0,
          completed: 0,
          rejected: 0,
          failedTasks: 0,
          archived: 0,
          minutes: [],
        };
        row[event]++;
        if (minutes !== null) row.minutes.push(minutes);
        rows.set(item.id, row);
      }
    }
  }
  const sorted = Array.from(rows.values(), ({ minutes, ...row }) => ({ ...row, elapsed: median(minutes) })).sort(
    (a, b) => b.completed - a.completed || b.started - a.started || a.name.localeCompare(b.name),
  );
  return { rows: sorted, overlap };
}
