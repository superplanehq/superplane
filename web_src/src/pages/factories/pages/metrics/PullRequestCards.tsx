import { MetricCards } from "./MetricCards";
import { mergeDuration, type PullRequestActivity, type PRTotals } from "./pullRequestActivity";

type CardProps = {
  activity: PullRequestActivity;
  previous?: PRTotals;
  showCounts: boolean;
};

export function PullRequestCards({ activity, previous, showCounts }: CardProps) {
  const { days, totals } = activity;
  const metrics = [
    {
      name: "PRs opened",
      metric: "total",
      value: showCounts ? totals.total : null,
      previous: previous?.total ?? null,
      color: "var(--color-indigo-400)",
    },
    {
      name: "PRs merged",
      metric: "merged",
      value: showCounts ? totals.merged : null,
      previous: previous?.merged ?? null,
      better: "up",
      color: "var(--color-emerald-500)",
    },
    {
      name: "PRs closed",
      metric: "closed",
      value: showCounts ? totals.closed : null,
      previous: previous?.closed ?? null,
      color: "var(--color-red-400)",
    },
    {
      name: "Median time to merge",
      metric: "duration",
      value: totals.duration,
      display: totals.duration === null ? "—" : mergeDuration(totals.duration),
      previous: previous?.duration ?? null,
      better: "down",
      color: "var(--color-amber-500)",
    },
  ] as const;
  return <MetricCards metrics={metrics} days={days} />;
}
