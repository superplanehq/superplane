import { useState } from "react";
import { Clock3, GitMerge, GitPullRequest, GitPullRequestClosed, Info, Layers, Percent } from "lucide-react";
import { Bar, BarChart, CartesianGrid, XAxis, YAxis } from "recharts";
import type { FactoriesFactoryMetricVelocityPeriod, FactoriesFactoryMetricVelocityPrs } from "@/api-client";
import { formatCompactDuration } from "@/lib/duration";
import { Checkbox } from "@/components/ui/checkbox";
import { ChartContainer, ChartTooltip, ChartTooltipContent } from "@/components/ui/chart";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { dateLabel, formatCount, formatRate } from "./metricsReport";

const origins = ["workspace", "imported"] as const;
const originNames = { workspace: "Created", imported: "Imported" };
const statuses = ["open", "merged", "closed"] as const;
const series = {
  open: { label: "Open", color: "var(--color-indigo-400)" },
  merged: { label: "Merged", color: "var(--color-emerald-500)" },
  closed: { label: "Closed", color: "var(--color-red-400)" },
};
const deliveryRows = [
  { key: "total", label: "Total PRs", icon: Layers, format: formatCount },
  { key: "open", label: series.open.label, icon: GitPullRequest, format: formatCount },
  { key: "merged", label: series.merged.label, icon: GitMerge, format: formatCount },
  { key: "closed", label: series.closed.label, icon: GitPullRequestClosed, format: formatCount },
  { key: "mergeRate", label: "Merge rate", icon: Percent, format: formatRate },
  {
    key: "duration",
    label: "Median time to merge",
    icon: Clock3,
    format: (minutes: number) => formatCompactDuration(minutes * 60_000) || "<1m",
  },
] as const;
const panel = cn(factoryCardClassName, "min-w-0 px-4 pt-4 pb-3 sm:px-5");

function prCount(count: number) {
  return `${formatCount(count)} ${count === 1 ? "PR" : "PRs"}`;
}

type DeliveryProps = { current: FactoriesFactoryMetricVelocityPeriod };

function deliveryTotals(group?: FactoriesFactoryMetricVelocityPrs) {
  const { open = 0, merged = 0, closed = 0 } = group?.status ?? {};
  const total = open + merged + closed;
  return {
    total,
    open,
    merged,
    closed,
    mergeRate: total ? merged / total : null,
    duration: group?.timedMerges ? (group.medianMergeMinutes ?? 0) : null,
  };
}

function PullRequestTrend({ current }: DeliveryProps) {
  const [sources, setSources] = useState({ workspace: true, imported: true });
  const included = origins.filter((origin) => sources[origin]);
  const totals = { open: 0, merged: 0, closed: 0 };
  const days = (current.days ?? []).map((day) => {
    const counts = { date: day.date, open: 0, merged: 0, closed: 0 };
    for (const origin of included) {
      for (const status of statuses) {
        counts[status] += day[origin]?.[status] ?? 0;
      }
    }
    for (const status of statuses) totals[status] += counts[status];
    return counts;
  });
  const end = days.at(-1)?.date;
  const total = totals.open + totals.merged + totals.closed;

  return (
    <section className={panel} aria-label="PRs by status">
      <div className="flex min-h-6 flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-1.5">
          <h2 className="text-sm font-semibold">PRs by status</h2>
          <Tooltip>
            <TooltipTrigger asChild>
              <button type="button" aria-label="About PR status" className="cursor-help text-muted-foreground">
                <Info className="size-3.5" />
              </button>
            </TooltipTrigger>
            <TooltipContent className="max-w-64">
              Grouped by date first tracked. {end && `Status as of ${dateLabel(end, true)}.`}
            </TooltipContent>
          </Tooltip>
        </div>
        <fieldset className="flex items-center gap-4 text-xs text-muted-foreground">
          <legend className="sr-only">PR sources</legend>
          {origins.map((origin) => (
            <label key={origin} className="flex cursor-pointer items-center gap-1.5 hover:text-foreground">
              <Checkbox
                className="size-3.5 focus-visible:ring-2 focus-visible:ring-ring"
                checked={sources[origin]}
                onChange={(event) => setSources({ ...sources, [origin]: event.target.checked })}
              />
              {originNames[origin]}
            </label>
          ))}
        </fieldset>
      </div>
      <div className="mt-3 flex flex-wrap items-center gap-x-4 gap-y-1.5 text-xs tabular-nums text-muted-foreground">
        <span className="font-medium text-foreground">{prCount(total)}</span>
        {statuses.map((status) => (
          <span key={status} className="inline-flex items-center gap-1.5">
            <span aria-hidden className="size-2 rounded-xs" style={{ background: series[status].color }} />
            {series[status].label}
            <strong className="font-medium text-foreground">{formatCount(totals[status])}</strong>
          </span>
        ))}
      </div>
      {total === 0 ? (
        <p className="mt-4 grid h-[185px] place-items-center text-sm text-muted-foreground">
          {included.length ? "No PRs in this period." : "Select a source to show PRs."}
        </p>
      ) : (
        <ChartContainer config={series} className="mt-4 h-[185px] w-full aspect-auto">
          <BarChart data={days} margin={{ top: 6, right: 8, left: 0, bottom: 0 }} barCategoryGap="16%">
            <CartesianGrid vertical={false} strokeDasharray="3 4" />
            <XAxis
              dataKey="date"
              tickFormatter={(day) => dateLabel(day)}
              tickLine={false}
              axisLine={false}
              tickMargin={10}
              minTickGap={22}
              height={32}
              interval="preserveStartEnd"
            />
            <YAxis allowDecimals={false} tickLine={false} axisLine={false} width="auto" tickMargin={9} />
            <ChartTooltip
              cursor={{ fill: "var(--muted)", fillOpacity: 0.35 }}
              content={
                <ChartTooltipContent
                  labelFormatter={(day, items) => {
                    const count = items.reduce((sum, item) => sum + Number(item.value), 0);
                    return `${dateLabel(String(day), true)} · ${prCount(count)}`;
                  }}
                />
              }
            />
            {statuses.map((status) => (
              <Bar
                key={status}
                dataKey={status}
                stackId="prs"
                fill={series[status].color}
                maxBarSize={44}
                isAnimationActive={false}
              />
            ))}
          </BarChart>
        </ChartContainer>
      )}
    </section>
  );
}

function PullRequestDelivery({ current }: DeliveryProps) {
  const totals = { workspace: deliveryTotals(current.workspace), imported: deliveryTotals(current.imported) };
  return (
    <section className={cn(panel, "flex flex-col")}>
      <div className="flex h-6 items-center gap-1.5">
        <h2 className="text-sm font-semibold">PR delivery</h2>
        <Tooltip>
          <TooltipTrigger asChild>
            <button type="button" aria-label="About PR delivery" className="cursor-help text-muted-foreground">
              <Info className="size-3.5" />
            </button>
          </TooltipTrigger>
          <TooltipContent className="max-w-64 space-y-1.5">
            <p>Created PRs link to existing tasks. Imported PRs create new tasks.</p>
            <p>Merge rate = merged PRs ÷ total PRs.</p>
            <p>Time to merge starts when tracking begins.</p>
          </TooltipContent>
        </Tooltip>
      </div>
      <table className="mt-2 w-full flex-1 text-right text-[13px] tabular-nums" aria-label="PR delivery">
        <thead className="text-xs text-muted-foreground">
          <tr className="[&>th]:py-2 [&>th]:font-medium">
            <th scope="col" className="text-left">
              Metric
            </th>
            {origins.map((origin) => (
              <th key={origin} scope="col" className="pl-2">
                {originNames[origin]}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {deliveryRows.map(({ key, label, icon: Icon, format }) => (
            <tr key={key} className="border-t border-border">
              <th scope="row" className="py-1.5 text-left font-normal">
                <span className="flex items-center gap-2">
                  <Icon className="size-4 shrink-0 text-muted-foreground" />
                  {label}
                </span>
              </th>
              {origins.map((origin) => {
                const value = totals[origin][key];
                return (
                  <td key={origin} className="pl-2 font-medium whitespace-nowrap">
                    {value === null ? "—" : format(value)}
                  </td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  );
}

export function VelocityDelivery({ current }: DeliveryProps) {
  return (
    <div className="grid gap-4 lg:grid-cols-[minmax(0,2fr)_minmax(340px,1fr)]">
      <PullRequestTrend current={current} />
      <PullRequestDelivery current={current} />
    </div>
  );
}
