import type { FactoriesFactoryMetricVelocityPeriod, FactoriesFactoryMetricPr as PullRequest } from "@/api-client";
import { formatCompactDuration } from "@/lib/duration";
import { offsetDay } from "./metricsReport";

export type PRSource = "created" | "imported" | "github";

export function mergeDuration(minutes: number) {
  return formatCompactDuration(minutes * 60_000) || "<1m";
}

function median(times: number[]) {
  if (!times.length) return null;
  times.sort((a, b) => a - b);
  const mid = Math.floor(times.length / 2);
  return times.length % 2 ? times[mid] : (times[mid - 1] + times[mid]) / 2;
}

function summarize(prs: PullRequest[]) {
  const times: number[] = [];
  let closed = 0;
  for (const pr of prs) {
    if (pr.merged) times.push(pr.mergeMinutes ?? 0);
    else if (pr.closed) closed++;
  }
  const total = prs.length;
  const merged = times.length;
  return {
    total,
    open: total - merged - closed,
    merged,
    closed,
    duration: median(times),
    mergeRate: total ? merged / total : null,
  };
}

export type PRTotals = ReturnType<typeof summarize>;

function openingDates(period: FactoriesFactoryMetricVelocityPeriod) {
  return (period.days ?? []).flatMap(({ date }) => (date ? [date] : []));
}

export function comparisonTotals(period: FactoriesFactoryMetricVelocityPeriod, selected: PRSource[]) {
  const dates = new Set(openingDates(period));
  const prs = selected.flatMap((source) => period.prActivity?.[source] ?? []);
  return summarize(prs.filter((pr) => pr.opened && dates.has(pr.opened)));
}

// Card, bar, and delivery totals follow the opening date. The line uses
// the merge date, even for PRs opened before the period.
export function pullRequestActivity(period: FactoriesFactoryMetricVelocityPeriod, selected: PRSource[]) {
  const dates = openingDates(period);
  const opened = new Map(
    dates.map((date) => [
      date,
      {
        prs: [] as PullRequest[],
        bar: { open: 0, merged: 0, closed: 0, github: 0 },
      },
    ]),
  );
  const merges = new Map<string, number[]>();
  const bySource: Partial<Record<PRSource, PRTotals>> = {};
  const inPeriod: PullRequest[] = [];
  for (const source of selected) {
    const group: PullRequest[] = [];
    for (const pr of period.prActivity?.[source] ?? []) {
      if (pr.merged) {
        const times = merges.get(pr.merged) ?? [];
        times.push(pr.mergeMinutes ?? 0);
        merges.set(pr.merged, times);
      }
      const day = opened.get(pr.opened ?? "");
      if (!day) continue;
      if (source === "github") {
        if (pr.merged) day.bar.github++;
      } else {
        day.bar[pr.merged ? "merged" : pr.closed ? "closed" : "open"]++;
      }
      day.prs.push(pr);
      group.push(pr);
      inPeriod.push(pr);
    }
    bySource[source] = summarize(group);
  }

  const days = Array.from(opened, ([date, { prs, bar }]) => {
    const week = Array.from({ length: 7 }, (_, index) => merges.get(offsetDay(date, -index)) ?? []).flat();
    return { date, ...summarize(prs), bar, mergeTime: median(week), merges: week.length };
  });
  return { days, totals: summarize(inPeriod), bySource };
}

export type PullRequestActivity = ReturnType<typeof pullRequestActivity>;

// Older servers return only aggregate counts by tracking date. Keep the
// original table independent of chart filters when showing that response.
export function legacyActivity(period: FactoriesFactoryMetricVelocityPeriod, selected: PRSource[]) {
  const bySource: Partial<Record<PRSource, PRTotals>> = {};
  for (const source of ["created", "imported"] as const) {
    const group = source === "created" ? period.workspace : period.imported;
    const { open = 0, merged = 0, closed = 0 } = group?.status ?? {};
    const total = open + merged + closed;
    bySource[source] = {
      open,
      merged,
      closed,
      total,
      mergeRate: total ? merged / total : null,
      duration: group?.timedMerges ? (group.medianMergeMinutes ?? 0) : null,
    };
  }

  const days = (period.days ?? []).map((day) => {
    const bar = { open: 0, merged: 0, closed: 0, github: 0 };
    for (const source of selected) {
      const counts = source === "created" ? day.workspace : day.imported;
      bar.open += counts?.open ?? 0;
      bar.merged += counts?.merged ?? 0;
      bar.closed += counts?.closed ?? 0;
    }
    return { date: day.date ?? "", bar, mergeTime: null, merges: 0 };
  });
  return { bySource, days, total: days.reduce((sum, { bar }) => sum + bar.open + bar.merged + bar.closed, 0) };
}
