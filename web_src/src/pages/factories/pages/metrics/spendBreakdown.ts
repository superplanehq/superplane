import type { MetricsReport, MetricsRun, MetricsTask } from "./metricsReport";

export const spendGroups = ["Automation", "Resource", "People", "Source"] as const;
export type SpendGroup = (typeof spendGroups)[number];

const colors = ["indigo-500", "sky-400", "teal-400", "amber-400", "rose-400", "slate-400"];
export interface SpendTotals {
  spend: number;
  model: number;
  compute: number;
  averageTaskCost: number | null;
}
export type SpendDay = SpendTotals & { date: string };
export type SpendBucket = { name: string; spend: number; daily: number[]; separate?: boolean };

function category(group: SpendGroup, run: MetricsRun, task?: MetricsTask) {
  if (group === "Automation") return { id: run.automation, name: run.automation };
  if (!run.taskId) return { id: "standalone", name: "Standalone runs", separate: true };
  if (group === "Source") {
    const name = task?.source ?? "Unknown source";
    return { id: `source-${name}`, name };
  }
  if (!task?.owner) return { id: "unassigned", name: "No Owner", separate: true };
  return { id: `owner-${task.owner.id}`, name: task.owner.name };
}

export function reportTotals(report: MetricsReport): SpendTotals {
  return {
    spend: report.spend,
    model: report.modelSpend,
    compute: report.spend - report.modelSpend,
    averageTaskCost: report.taskCosts.average,
  };
}

export function spendBreakdown(report: MetricsReport, group: SpendGroup) {
  const { runs, days, byId } = report;
  const totals = reportTotals(report);
  if (group === "Resource") return groupedSpend(group, totals, days, []);
  const dayIndex = new Map(days.map((day, index) => [day.date, index]));
  const buckets = new Map<string, SpendBucket>();
  for (const run of runs) {
    const cost = run.modelCents + run.computeCents;
    if (!cost) continue;
    const item = category(group, run, run.taskId ? byId.get(run.taskId) : undefined);
    const bucket = buckets.get(item.id) ?? {
      name: item.name,
      separate: item.separate,
      spend: 0,
      daily: days.map(() => 0),
    };
    bucket.spend += cost;
    bucket.daily[dayIndex.get(run.finishedAt.slice(0, 10))!] += cost;
    buckets.set(item.id, bucket);
  }
  return groupedSpend(group, totals, days, [...buckets.values()]);
}

function rankedBuckets(group: SpendGroup, buckets: SpendBucket[]) {
  // Rank once for the full period so "Other" contains the same categories on every day.
  const paid = buckets.filter((row) => row.spend > 0);
  const separate = paid.filter((row) => row.separate);
  const rows = paid.filter((row) => !row.separate).sort((a, b) => b.spend - a.spend);
  const limit = Math.min(5, colors.length - separate.length);
  if (rows.length > limit) {
    const rest = rows.splice(limit - 1);
    rows.push({
      name: group === "People" ? "Other people" : "Other",
      spend: rest.reduce((sum, row) => sum + row.spend, 0),
      daily: rest[0].daily.map((_, i) => rest.reduce((sum, row) => sum + row.daily[i], 0)),
    });
  }
  return [...rows, ...separate];
}

export function groupedSpend(group: SpendGroup, totals: SpendTotals, daily: SpendDay[], rows: SpendBucket[]) {
  const buckets =
    group === "Resource"
      ? [
          { name: "Models", spend: totals.model, daily: daily.map((day) => day.model) },
          { name: "Sandboxes", spend: totals.compute, daily: daily.map((day) => day.compute) },
        ]
      : rankedBuckets(group, rows);
  const segments = buckets.map(({ name, spend }, index) => ({
    name,
    spend,
    key: `series${index}`,
    fill: `var(--color-${colors[index]})`,
  }));
  const days = daily.map(({ date, spend }, index) => {
    const day: Record<string, number | string> = { date, spend };
    segments.forEach(({ key }, i) => {
      day[key] = buckets[i].daily[index];
    });
    return day;
  });
  return { group, segments, days };
}

export type SpendBreakdown = ReturnType<typeof groupedSpend>;
