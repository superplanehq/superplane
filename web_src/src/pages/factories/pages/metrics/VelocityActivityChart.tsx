import { useId } from "react";
import {
  Bar,
  CartesianGrid,
  ComposedChart,
  Line,
  Rectangle,
  ReferenceDot,
  XAxis,
  YAxis,
  useActiveTooltipLabel,
  useIsTooltipActive,
  usePlotArea,
  useYAxisScale,
  type BarShapeProps,
} from "recharts";
import { ChartContainer, ChartTooltip } from "@/components/ui/chart";
import { dateLabel, formatCount, offsetDay } from "./metricsReport";
import { mergeDuration, type PullRequestActivity, type PRSource } from "./pullRequestActivity";

const statuses = ["open", "merged", "closed"] as const;
const series = {
  open: { label: "Open", color: "var(--color-indigo-400)" },
  merged: { label: "Merged", color: "var(--color-emerald-500)" },
  closed: { label: "Closed", color: "var(--color-red-400)" },
  github: { label: "GitHub only · Merged", color: "var(--color-emerald-400)" },
  mergeTime: { label: "7-day median time to merge", color: "var(--color-amber-500)" },
};
type Segment = (typeof statuses)[number] | "github";

type ActivityChartProps = {
  points: Pick<PullRequestActivity["days"][number], "date" | "bar" | "mergeTime" | "merges">[];
  selected: PRSource[];
  legacyTotal?: number;
};

function activityData({ points, selected, legacyTotal }: ActivityChartProps) {
  const segments: Segment[] = selected.some((key) => key !== "github") ? [...statuses] : [];
  if (selected.includes("github")) segments.unshift("github");
  const days = points.map(({ date, bar, mergeTime, merges }) => ({
    date,
    ...bar,
    mergeTime,
    merges,
    height: segments.reduce((sum, key) => sum + bar[key], 0),
  }));
  const times = days.flatMap((day) => day.mergeTime ?? []);
  return { days, times, segments, legacyTotal };
}

type Activity = ReturnType<typeof activityData>;
type Point = Activity["days"][number];

function GitHubHatch({ id }: { id: string }) {
  return (
    <defs>
      <pattern id={id} patternUnits="userSpaceOnUse" width={5} height={5} patternTransform="rotate(45)">
        <rect width={5} height={5} fill={series.github.color} fillOpacity={0.18} />
        <line x1={0} x2={0} y1={0} y2={5} stroke={series.github.color} strokeWidth={2} />
      </pattern>
    </defs>
  );
}

function SegmentLabel({ segment }: { segment: Segment }) {
  const patternId = useId();
  return (
    <span className="inline-flex items-center gap-1.5">
      {segment === "github" ? (
        <svg aria-hidden className="size-2.5" viewBox="0 0 10 10">
          <GitHubHatch id={patternId} />
          <rect x={0.5} y={0.5} width={9} height={9} rx={2} fill={`url(#${patternId})`} stroke={series.github.color} />
        </svg>
      ) : (
        <span aria-hidden className="size-2.5 rounded-[2px]" style={{ background: series[segment].color }} />
      )}
      {series[segment].label}
    </span>
  );
}

function ActivityTooltip({ day, segments }: { day: Point; segments: Segment[] }) {
  return (
    <div className="min-w-44 rounded-lg border border-border/60 bg-background px-3 py-2 text-xs tabular-nums shadow-md">
      <div className="mb-1.5 font-medium">{dateLabel(day.date, true)}</div>
      <dl className="grid grid-cols-[1fr_auto] items-center gap-x-5 gap-y-1">
        {segments.map((key) => (
          <div key={key} className="contents">
            <dt className="flex text-muted-foreground">
              <SegmentLabel segment={key} />
            </dt>
            <dd className="text-right font-medium">{formatCount(day[key])}</dd>
          </div>
        ))}
      </dl>
      {day.mergeTime !== null && (
        <div className="mt-1.5 border-t border-border pt-1.5">
          <div className="flex items-center justify-between gap-5">
            <span className="text-muted-foreground">Median time to merge</span>
            <span className="font-medium">{mergeDuration(day.mergeTime)}</span>
          </div>
          <div className="mt-0.5 text-muted-foreground">
            {dateLabel(offsetDay(day.date, -6))} – {dateLabel(day.date)} · {formatCount(day.merges)}{" "}
            {day.merges === 1 ? "merge" : "merges"}
          </div>
        </div>
      )}
    </div>
  );
}

function plotScales(days: Point[], times: number[]) {
  const peak = Math.max(...days.map((day) => day.height));
  const step = [1, 2, 3, 5, 10, 15, 20, 25, 50, 100].find((value) => value * 4 >= peak) ?? Math.ceil(peak / 4);
  const maxTime = Math.max(...times, 0);
  const timeStep =
    [5, 10, 15, 30, 60, 120, 180, 240, 360, 480, 720, 1080, 1440, 2160].find((value) => value * 2 >= maxTime) ??
    Math.ceil(maxTime / 2880) * 1440;
  // Both scales share the same date axis. Reserve four intervals for the
  // counts, one for separation and the top two for merge time.
  const ticks = [0, step, 2 * step, 3 * step, 4 * step];
  if (times.length) ticks.push(5 * step, 6 * step, 7 * step);
  const tickLabel = (y: number) => {
    if (y <= 4 * step) return formatCount(y);
    const minutes = (y / step - 5) * timeStep;
    return timeStep < 60 ? minutes + "m" : minutes / 60 + "h";
  };
  return { ticks, tickLabel, timeDomain: [-5 * timeStep, 2 * timeStep] as [number, number] };
}

function ActivityLegend({ data }: { data: Activity }) {
  return (
    <div className="mt-3 flex flex-wrap items-center gap-x-4 gap-y-2 text-xs tabular-nums text-muted-foreground">
      {data.legacyTotal !== undefined && (
        <span className="font-medium text-foreground">
          {formatCount(data.legacyTotal)} {data.legacyTotal === 1 ? "PR" : "PRs"}
        </span>
      )}
      {data.segments.map((key) => (
        <span key={key} className="inline-flex items-center gap-1.5">
          <SegmentLabel segment={key} />
          <strong className="font-medium text-foreground">
            {formatCount(data.days.reduce((sum, day) => sum + day[key], 0))}
          </strong>
        </span>
      ))}
      {data.times.length > 0 && (
        <span className="inline-flex items-center gap-1.5">
          <svg className="h-3 w-5" viewBox="0 0 20 12" aria-hidden>
            <path d="M0 6h20" stroke={series.mergeTime.color} strokeWidth="2" />
            <circle cx="10" cy="6" r="3" fill={series.mergeTime.color} />
          </svg>
          {series.mergeTime.label}
        </span>
      )}
    </div>
  );
}

const fade = "motion-safe:transition-opacity motion-safe:duration-150 motion-safe:ease-[cubic-bezier(0.23,1,0.32,1)]";

function ActivityBars({ data }: { data: Activity }) {
  const { days, segments } = data;
  const patternId = useId();
  const area = usePlotArea();
  const scale = useYAxisScale("time");
  const label = useActiveTooltipLabel();
  const active = useIsTooltipActive();
  const index = active ? days.findIndex((day) => day.date === label) : -1;
  const focused = days[index];
  const width = (area?.width ?? 0) / Math.max(days.length, 1);
  return (
    <>
      <GitHubHatch id={patternId} />
      {area && focused && (
        <rect
          x={area.x + width * index}
          y={area.y}
          width={width}
          height={area.height}
          rx={4}
          fill="var(--foreground)"
          opacity={0.07}
          pointerEvents="none"
        />
      )}
      <ChartTooltip
        cursor={false}
        isAnimationActive={false}
        offset={Math.min(44, width / 2 + 4)}
        position={{ y: focused && focused.mergeTime !== null ? scale?.(focused.mergeTime) : area?.y }}
        content={() => (focused ? <ActivityTooltip day={focused} segments={segments} /> : null)}
      />
      {segments.map((key) => (
        <Bar
          key={key}
          dataKey={key}
          stackId="prs"
          fill={series[key].color}
          maxBarSize={36}
          isAnimationActive={false}
          shape={({ x, y, width, height, index, value }: BarShapeProps) => {
            const day = days[index];
            const top = Array.isArray(value) && value[1] === day.height;
            return (
              <Rectangle
                x={x}
                y={y}
                width={width}
                height={height}
                radius={top ? [3, 3, 0, 0] : 0}
                fill={key === "github" ? `url(#${patternId})` : series[key].color}
                stroke={key === "github" ? series.github.color : "none"}
                opacity={focused && focused !== day ? 0.3 : 1}
                className={fade}
              />
            );
          }}
        />
      ))}
    </>
  );
}

export function VelocityActivityChart(props: ActivityChartProps) {
  const data = activityData(props);
  const { days, times } = data;
  const { ticks, tickLabel, timeDomain } = plotScales(days, times);
  const showLine = times.length > 0;
  const last = days.at(-1);
  const previousTime = days.at(-2)?.mergeTime;
  return (
    <>
      <ActivityLegend data={data} />
      <div className="mt-4 overflow-x-auto">
        <ChartContainer
          config={series}
          className="w-full aspect-auto"
          style={{ height: showLine ? 249 : 210, minWidth: days.length * 11 + 54 }}
        >
          <ComposedChart
            key={data.segments.join("-")}
            data={days}
            aria-label={
              props.legacyTotal === undefined
                ? "PR activity by opening date and median time to merge"
                : "PRs by date first tracked"
            }
            margin={{ top: showLine ? 24 : 10, right: 8, bottom: 0, left: 0 }}
            barCategoryGap="19%"
          >
            <CartesianGrid vertical={false} strokeDasharray="3 4" />
            <XAxis
              dataKey="date"
              tickFormatter={(date) => dateLabel(date)}
              tickLine={false}
              axisLine={false}
              tickMargin={10}
              height={32}
              minTickGap={24}
              interval="preserveStartEnd"
            />
            <YAxis
              ticks={ticks}
              domain={[0, ticks[ticks.length - 1]]}
              tickFormatter={tickLabel}
              tickLine={false}
              axisLine={false}
              width={44}
              tickMargin={10}
              allowDataOverflow
            />
            <YAxis hide yAxisId="time" domain={timeDomain} allowDataOverflow />
            <ActivityBars data={data} />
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
            {last && last.mergeTime !== null && (
              <ReferenceDot
                yAxisId="time"
                x={last.date}
                y={last.mergeTime}
                r={8}
                fill={series.mergeTime.color}
                fillOpacity={0.16}
                stroke="none"
                label={{
                  value: mergeDuration(last.mergeTime),
                  position: previousTime != null && previousTime > last.mergeTime ? "bottom" : "top",
                  dx: -18,
                  fontSize: 12,
                  fill: "var(--foreground)",
                  stroke: "var(--card)",
                  strokeWidth: 3,
                  paintOrder: "stroke",
                  offset: 3,
                }}
              />
            )}
          </ComposedChart>
        </ChartContainer>
      </div>
    </>
  );
}
