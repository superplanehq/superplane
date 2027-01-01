import { useId } from "react";
import { Bar, CartesianGrid, ComposedChart, Line, XAxis, YAxis, useIsTooltipActive } from "recharts";
import type { FactoriesFactoryMetricVelocityDay, FactoriesFactoryMetricVelocityPeriod } from "@/api-client";
import { ChartContainer, ChartTooltip } from "@/components/ui/chart";
import { cn } from "@/lib/utils";
import type { FactoryVCSProvider } from "@/pages/home/factories";
import { dateLabel, formatCount, mergeDuration, offsetDay } from "./metricsReport";

export type PRSource = "created" | "imported" | FactoryVCSProvider;
const statuses = ["open", "merged", "closed"] as const;
type Segment = (typeof statuses)[number] | FactoryVCSProvider;

function isRepositorySegment(segment: Segment) {
  return segment === "github" || segment === "bitbucket";
}

function RepositoryIndicator() {
  return (
    <span
      aria-hidden
      className="size-2.5 rounded-xs border border-emerald-400 bg-[repeating-linear-gradient(135deg,transparent_0_2px,var(--color-emerald-400)_2px_3px)]"
    />
  );
}

const series = {
  github: { label: "GitHub Merged", color: "var(--color-emerald-400)" },
  bitbucket: { label: "Bitbucket Merged", color: "var(--color-emerald-400)" },
  open: { label: "Open", color: "var(--color-indigo-400)" },
  merged: { label: "Merged", color: "var(--color-emerald-500)" },
  closed: { label: "Closed", color: "var(--color-red-400)" },
  mergeTime: { label: "Time to merge", color: "var(--color-amber-500)" },
};

function prCount(count: number) {
  return `${formatCount(count)} ${count === 1 ? "PR" : "PRs"}`;
}

function ActivityBars({ segments }: { segments: Segment[] }) {
  const id = useId();
  const active = useIsTooltipActive();
  const provider = segments.find(isRepositorySegment);
  const bar = {
    stackId: "prs",
    maxBarSize: 44,
    isAnimationActive: false,
    opacity: active ? 0.35 : 1,
    activeBar: { opacity: 1 },
    className: "motion-safe:transition-opacity",
  };
  return (
    <>
      {provider && (
        <>
          <defs>
            <pattern id={id} patternUnits="userSpaceOnUse" width={5} height={5} patternTransform="rotate(45)">
              <rect width={5} height={5} fill={series[provider].color} fillOpacity={0.18} />
              <line x1={0} x2={0} y1={0} y2={5} stroke={series[provider].color} strokeWidth={2} />
            </pattern>
          </defs>
          <Bar {...bar} dataKey={provider} fill={`url(#${id})`} stroke={series[provider].color} />
        </>
      )}
      {statuses.map(
        (status) =>
          segments.includes(status) && <Bar key={status} {...bar} dataKey={status} fill={series[status].color} />,
      )}
    </>
  );
}

function selectedMedian(day: FactoriesFactoryMetricVelocityDay, sources: Record<PRSource, boolean>) {
  if (sources.created && sources.imported) return day.combinedMedianMergeMinutes;
  if (sources.created) return day.createdMedianMergeMinutes;
  if (sources.imported) return day.importedMedianMergeMinutes;
  return null;
}

interface ActivityProps {
  current: FactoriesFactoryMetricVelocityPeriod;
  sources: Record<PRSource, boolean>;
  provider: FactoryVCSProvider;
}

function prActivity({ current, sources, provider }: ActivityProps) {
  const showRepository = sources[provider] && Boolean(current.repositories?.length);
  const tracked = sources.created || sources.imported;
  const segments: Segment[] = tracked && current.hasTaskActivity ? [...statuses] : [];
  if (showRepository) segments.push(provider);

  const emptyCounts = { open: 0, merged: 0, closed: 0, github: 0, bitbucket: 0 };
  const totals = { ...emptyCounts };
  const days = (current.days ?? []).map((day) => {
    // The repository sync records merge dates. Task PRs use their first tracking date.
    const point = {
      date: day.date ?? "",
      ...emptyCounts,
      mergeTime: selectedMedian(day, sources) ?? null,
    };
    if (showRepository) point[provider] = day.otherMerges ?? 0;
    for (const status of statuses) {
      if (sources.created) point[status] += day.workspace?.[status] ?? 0;
      if (sources.imported) point[status] += day.imported?.[status] ?? 0;
    }
    for (const key of segments) totals[key] += point[key];
    return point;
  });
  const total = segments.reduce((sum, key) => sum + totals[key], 0);
  const showLine = days.some((day) => day.mergeTime !== null);
  return { days, totals, total, segments, showLine, hasSource: tracked || showRepository };
}

type Activity = ReturnType<typeof prActivity>;

function mergeTimeStep(days: Activity["days"]) {
  const peak = Math.max(...days.map((day) => day.mergeTime ?? 0));
  const steps = [1, 5, 10, 15, 30, 60, 120, 180, 240, 360, 480, 720, 1080];
  return steps.find((step) => step * 2 >= peak) ?? Math.ceil(peak / 2880) * 1440;
}

function SegmentLabel({ segment }: { segment: Segment }) {
  return (
    <span className="inline-flex items-center gap-1.5 text-muted-foreground">
      {isRepositorySegment(segment) ? (
        <RepositoryIndicator />
      ) : (
        <span aria-hidden className="size-2.5 rounded-xs" style={{ backgroundColor: series[segment].color }} />
      )}
      {series[segment].label}
    </span>
  );
}

function ActivityLegend({ activity }: { activity: Activity }) {
  const latest = activity.days.at(-1)?.mergeTime;
  return (
    <div className="mt-3 flex flex-wrap items-center gap-x-4 gap-y-1.5 text-xs tabular-nums">
      <span className="font-medium">{prCount(activity.total)}</span>
      {activity.segments.map((key) => (
        <span key={key} className="inline-flex items-center gap-1.5">
          <SegmentLabel segment={key} />
          <strong className="font-medium">{formatCount(activity.totals[key])}</strong>
        </span>
      ))}
      {activity.showLine && (
        <span className="inline-flex items-center gap-1.5 text-muted-foreground">
          <svg className="h-3 w-5" viewBox="0 0 20 12" aria-hidden>
            <path d="M0 6h20" stroke={series.mergeTime.color} strokeWidth="2" />
            <circle cx="10" cy="6" r="3" fill={series.mergeTime.color} />
          </svg>
          {series.mergeTime.label}
          {latest != null && <strong className="font-medium text-foreground">{mergeDuration(latest)}</strong>}
        </span>
      )}
    </div>
  );
}

function ActivityTooltip({ day, segments }: { day: Activity["days"][number]; segments: Segment[] }) {
  const total = segments.reduce((sum, key) => sum + day[key], 0);
  return (
    <div className="min-w-44 rounded-lg border border-border/60 bg-background px-3 py-2 text-xs tabular-nums shadow-md">
      <div className="mb-1.5 font-medium">
        {dateLabel(day.date, true)} · {prCount(total)}
      </div>
      <dl className="grid grid-cols-[1fr_auto] gap-x-5 gap-y-1">
        {segments.map((key) => (
          <div key={key} className="contents">
            <dt className="flex">
              <SegmentLabel segment={key} />
            </dt>
            <dd className="text-right font-medium">{formatCount(day[key])}</dd>
          </div>
        ))}
      </dl>
      {day.mergeTime !== null && (
        <div className="mt-1.5 border-t border-border pt-1.5">
          <div className="flex items-center justify-between gap-5">
            <span className="text-muted-foreground">{series.mergeTime.label}</span>
            <span className="font-medium">{mergeDuration(day.mergeTime)}</span>
          </div>
          <div className="mt-0.5 text-muted-foreground">
            {dateLabel(offsetDay(day.date, -6))} – {dateLabel(day.date)}
          </div>
        </div>
      )}
    </div>
  );
}

export function VelocityActivityChart(props: ActivityProps) {
  const activity = prActivity(props);
  const { days, segments, showLine } = activity;
  const step = mergeTimeStep(days);
  if (!activity.total && !showLine) {
    return (
      <p className="mt-4 grid h-[185px] place-items-center text-sm text-muted-foreground">
        {activity.hasSource ? "No PR activity for the selected sources." : "Select a source to show PRs."}
      </p>
    );
  }
  return (
    <>
      <ActivityLegend activity={activity} />
      <ChartContainer config={series} className={cn("mt-4 w-full aspect-auto", showLine ? "h-[249px]" : "h-[185px]")}>
        <ComposedChart
          key={segments.join("-")}
          data={days}
          margin={{ top: 8, right: 8, left: 0, bottom: 0 }}
          barCategoryGap="16%"
        >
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
          {/* Keep the duration line above the stacked counts on the same date axis. */}
          <YAxis
            allowDecimals={false}
            tickLine={false}
            axisLine={false}
            width="auto"
            tickMargin={9}
            padding={{ top: showLine ? 80 : 0 }}
          />
          {showLine && (
            <YAxis
              yAxisId="time"
              orientation="right"
              domain={[0, step * 2]}
              ticks={[0, step, step * 2]}
              tickFormatter={(minutes) => (minutes === 0 ? "0" : mergeDuration(minutes))}
              tickLine={false}
              axisLine={false}
              width="auto"
              tickMargin={9}
              padding={{ bottom: 145 }}
            />
          )}
          <ChartTooltip
            cursor={{ stroke: "var(--muted-foreground)", strokeDasharray: "3 3" }}
            isAnimationActive={false}
            content={({ label }) => {
              const day = days.find((item) => item.date === label);
              return day ? <ActivityTooltip day={day} segments={segments} /> : null;
            }}
          />
          <ActivityBars segments={segments} />
          {showLine && (
            <Line
              dataKey="mergeTime"
              yAxisId="time"
              stroke={series.mergeTime.color}
              strokeWidth={2}
              type="monotone"
              dot={{ r: 2.5, fill: series.mergeTime.color, stroke: "var(--card)", strokeWidth: 1.5 }}
              activeDot={{ r: 4, stroke: "var(--card)", strokeWidth: 2 }}
              isAnimationActive={false}
            />
          )}
        </ComposedChart>
      </ChartContainer>
    </>
  );
}
