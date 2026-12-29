import type { FactoriesFactoryMetricVelocityPeriod, FactoriesFactoryMetricPr as PullRequest } from "@/api-client";
import { formatCompactDuration } from "@/lib/duration";
import { offsetDay } from "./metricsReport";

export type PRSource = "created" | "imported" | "linked" | "github";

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
  let merged = 0;
  let closed = 0;
  for (const pr of prs) {
    if (pr.merged) {
      merged++;
      // A PR that merged before import has no measured duration.
      if (pr.mergeMinutes != null) times.push(pr.mergeMinutes);
    } else if (pr.closed) closed++;
  }
  const total = prs.length;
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

function sourcePRs(activity: FactoriesFactoryMetricVelocityPeriod["prActivity"], source: PRSource) {
  if (source === "linked") return activity?.linked?.prs ?? [];
  return activity?.[source] ?? [];
}

// Task PRs start when first tracked. GitHub-only PRs start when opened.
// The line uses merge dates, even for PRs from before the period.
export function pullRequestActivity(period: FactoriesFactoryMetricVelocityPeriod, selected: PRSource[]) {
  const dates = (period.days ?? []).flatMap(({ date }) => (date ? [date] : []));
  const bars = new Map(dates.map((date) => [date, { open: 0, merged: 0, closed: 0, github: 0 }]));
  const merges = new Map<string, number[]>();
  const bySource: Partial<Record<PRSource, PRTotals>> = {};
  for (const source of selected) {
    const group: PullRequest[] = [];
    for (const pr of sourcePRs(period.prActivity, source)) {
      if (pr.merged && pr.mergeMinutes != null) {
        const times = merges.get(pr.merged) ?? [];
        times.push(pr.mergeMinutes);
        merges.set(pr.merged, times);
      }
      const bar = bars.get(pr.opened ?? "");
      if (!bar) continue;
      if (source === "github") {
        if (pr.merged) bar.github++;
      } else {
        bar[pr.merged ? "merged" : pr.closed ? "closed" : "open"]++;
      }
      group.push(pr);
    }
    bySource[source] = summarize(group);
  }

  const days = Array.from(bars, ([date, bar]) => {
    const week = Array.from({ length: 7 }, (_, index) => merges.get(offsetDay(date, -index)) ?? []).flat();
    return { date, bar, mergeTime: median(week), merges: week.length };
  });
  return { days, bySource };
}

export type PullRequestActivity = ReturnType<typeof pullRequestActivity>;

// Older servers return only aggregate counts by tracking date. Keep the
// original table independent of chart filters when showing that response.
export function legacyActivity(
  period: FactoriesFactoryMetricVelocityPeriod,
  selected: PRSource[],
  available: PRSource[],
) {
  const bySource: Partial<Record<PRSource, PRTotals>> = {};
  for (const source of available) {
    const group = source === "imported" ? period.imported : period.workspace;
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
      const counts = source === "imported" ? day.imported : day.workspace;
      bar.open += counts?.open ?? 0;
      bar.merged += counts?.merged ?? 0;
      bar.closed += counts?.closed ?? 0;
    }
    return { date: day.date ?? "", bar, mergeTime: null, merges: 0 };
  });
  return { bySource, days, total: days.reduce((sum, { bar }) => sum + bar.open + bar.merged + bar.closed, 0) };
}
