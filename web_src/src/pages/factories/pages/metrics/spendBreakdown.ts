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
