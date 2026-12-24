import type { FactoriesFactoryHealthPeriod, FactoriesFactoryHealthTotals } from "@/api-client";
import { elapsedMinutes, offsetDay, spendOf, type MetricsReport } from "./metricsReport";

function cents(micros?: string) {
  return Number(micros ?? 0) / 10_000;
}

export function healthTotals(totals: FactoriesFactoryHealthTotals = {}) {
  const runs = totals.finishedRuns ?? 0;
  const failed = totals.failedRuns ?? 0;
  const healthSampleSize = totals.timedTasks ?? 0;
  return {
    runs,
    failed,
    successRate: runs ? (runs - failed) / runs : null,
    affectedTasks: totals.affectedTasks ?? 0,
    failedSpend: cents(totals.failedCostMicros),
    healthSampleSize,
    waiting: healthSampleSize ? (totals.medianWaitMinutes ?? 0) : null,
    running: healthSampleSize ? (totals.medianRunMinutes ?? 0) : null,
  };
}

export function healthPeriod(period: FactoriesFactoryHealthPeriod) {
  const totals = healthTotals(period.totals);
  const days = (period.days ?? []).map((day) => ({ date: day.date ?? "", ...healthTotals(day.totals) }));
  const automations = (period.automations ?? []).map((row) => ({
    id: row.id || row.name || "",
    name: row.name || "Unknown automation",
    runs: row.finishedRuns ?? 0,
    failed: row.failedRuns ?? 0,
    spend: cents(row.failedCostMicros),
    latestFailure: row.latestFailure,
    daily: days.map(({ date }, index) => ({
      date,
      count: row.dailyFinished?.[index] ?? 0,
      failed: row.dailyFailed?.[index] ?? 0,
    })),
  }));
  return {
    ...totals,
    days,
    automations,
    start: days[0]?.date ?? "",
    end: days.at(-1)?.date ?? "",
    runsOnly: !period.hasTaskActivity && totals.runs > 0,
    open: period.openTasks ?? [],
  };
}

export type HealthReport = ReturnType<typeof healthPeriod>;

export function previewHealth(report: MetricsReport): HealthReport {
  const cutoff = offsetDay(report.end, 1);
  const automations = report.automations.map(({ name, runs, failed }) => {
    const daily = report.days.map(({ date }) => ({ date, count: 0, failed: 0 }));
    const byDay = new Map(daily.map((day) => [day.date, day]));
    for (const run of runs) {
      const day = byDay.get(run.finishedAt.slice(0, 10));
      if (!day) continue;
      day.count++;
      if (run.failure) day.failed++;
    }
    return {
      id: name,
      name,
      runs: runs.length,
      failed: failed.length,
      spend: spendOf(failed),
      latestFailure: failed[0]?.failure,
      daily,
    };
  });
  return {
    ...report,
    runs: report.runs.length,
    failed: report.failed.length,
    automations,
    open: report.open.map((task) => ({ ageMinutes: elapsedMinutes(task, cutoff) ?? 0, waitingFor: task.waitingFor })),
  };
}
