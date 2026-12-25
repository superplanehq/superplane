import { useState } from "react";
import { Bar, CartesianGrid, ComposedChart, Line, ReferenceLine, XAxis, YAxis } from "recharts";
import { ChartContainer, ChartTooltip, ChartTooltipContent } from "@/components/ui/chart";
import { formatCompactDuration } from "@/lib/duration";
import { cn } from "@/lib/utils";
import { ScopePills } from "../../workOrders/header/ScopePills";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { dateLabel, formatCount, formatRate } from "./metricsReport";
import type { VelocityReport } from "./velocityReport";

const options = [
  { id: "throughput", label: "Throughput", tooltip: "Daily starts and task outcomes" },
  { id: "time", label: "Cycle time", tooltip: "Median time from first start to completion" },
] as const;

const series = {
  started: { label: "Started", color: "var(--color-indigo-400)" },
  completed: { label: "Completed", color: "var(--color-emerald-500)" },
  rejected: { label: "Rejected", color: "var(--color-amber-500)" },
  failedTasks: { label: "Failed", color: "var(--color-rose-400)" },
  archived: { label: "Archived", color: "var(--color-slate-400)" },
  elapsed: { label: "Median cycle time", color: "var(--color-sky-400)" },
};
const outcomes = ["completed", "rejected", "failedTasks", "archived"] as const;

function duration(minutes: number) {
  return formatCompactDuration(minutes * 60_000) || "<1m";
}

function ThroughputLegend() {
  return (
    <div className="flex flex-wrap gap-x-4 gap-y-2 text-xs text-muted-foreground">
      {(["started", ...outcomes] as const).map((key) => (
        <span key={key} className="flex items-center gap-1.5">
          {key === "started" ? (
            <span className="w-4 border-t-2 border-dashed" style={{ borderColor: series[key].color }} />
          ) : (
            <span className="size-2 rounded-[2px]" style={{ background: series[key].color }} />
          )}
          {series[key].label}
        </span>
      ))}
    </div>
  );
}

function DailyTrend({ report, cycle }: { report: VelocityReport; cycle: boolean }) {
  if (cycle && report.elapsed === null) {
    return (
      <p className="grid h-[226px] place-items-center text-sm text-muted-foreground">
        {report.completed === 0
          ? "No tasks completed in this period."
          : "The completed tasks have no recorded start time."}
      </p>
    );
  }
  return (
    <ChartContainer config={series} className="mt-4 h-[210px] w-full aspect-auto">
      <ComposedChart data={report.days} margin={{ top: 6, left: 0, bottom: 0, right: 10 }} barCategoryGap="19%">
        <CartesianGrid vertical={false} strokeDasharray="3 4" />
        <XAxis
          dataKey="date"
          tickFormatter={(day) => dateLabel(day)}
          tickLine={false}
          axisLine={false}
          tickMargin={10}
          minTickGap={22}
          height={32}
        />
        <YAxis
          tickLine={false}
          axisLine={false}
          allowDecimals={false}
          width="auto"
          tickMargin={10}
          tickFormatter={
            cycle
              ? (minutes) => (minutes >= 60 ? formatCount(Math.round(minutes / 6) / 10) + "h" : minutes + "m")
              : formatCount
          }
        />
        <ChartTooltip
          cursor={{ fill: "var(--muted)", fillOpacity: 0.35 }}
          content={
            <ChartTooltipContent
              labelFormatter={(day, items) => dateLabel(String(items[0]?.payload?.date ?? day), true)}
              formatter={
                cycle
                  ? (value) => <span className="font-medium">Median cycle time · {duration(Number(value))}</span>
                  : undefined
              }
            />
          }
        />
        {cycle ? (
          <>
            {report.elapsed !== null && (
              <ReferenceLine y={report.elapsed} stroke="var(--muted-foreground)" strokeDasharray="5 4" />
            )}
            <Line
              type="linear"
              dataKey="elapsed"
              stroke={series.elapsed.color}
              strokeWidth={2}
              dot={{ r: 2.5 }}
              isAnimationActive={false}
            />
          </>
        ) : (
          <>
            {outcomes.map((key) => (
              <Bar
                key={key}
                dataKey={key}
                fill={series[key].color}
                fillOpacity={0.86}
                stackId="closed"
                maxBarSize={44}
                isAnimationActive={false}
              />
            ))}
            <Line
              dataKey="started"
              type="linear"
              stroke={series.started.color}
              strokeWidth={2}
              strokeDasharray="5 3"
              dot={{ r: 2.5, fill: series.started.color, strokeWidth: 0 }}
              isAnimationActive={false}
            />
          </>
        )}
      </ComposedChart>
    </ChartContainer>
  );
}

function OutcomeSummary({ report }: { report: VelocityReport }) {
  const closed = outcomes.reduce((sum, key) => sum + report[key], 0);
  const after = report.rejectedAfterStart;
  if (!closed) return <p className="text-xs text-muted-foreground">No tasks closed in this period.</p>;
  return (
    <div className="flex flex-wrap items-center justify-between gap-3 text-xs tabular-nums text-muted-foreground">
      <div className="flex flex-wrap items-center gap-x-5 gap-y-2">
        <span className="font-medium text-foreground">
          {formatCount(closed)} {closed === 1 ? "task" : "tasks"} closed
        </span>
        <ul aria-label="Task outcomes" className="flex flex-wrap gap-x-4 gap-y-2">
          {outcomes.map((key) => (
            <li key={key} className="flex items-center gap-1.5">
              <span className="size-2 rounded-[2px]" style={{ background: series[key].color }} />
              {series[key].label} <strong className="font-medium text-foreground">{formatCount(report[key])}</strong> (
              {formatRate(report[key] / closed)})
            </li>
          ))}
        </ul>
      </div>
      {report.rejected > 0 && (
        <span>
          Rejected · {formatCount(report.rejected - after)} before start, {formatCount(after)} after start
        </span>
      )}
    </div>
  );
}

export function VelocityCharts({ report }: { report: VelocityReport }) {
  const [view, setView] = useState<(typeof options)[number]["id"]>("throughput");
  const cycle = view === "time";
  return (
    <section className={cn(factoryCardClassName, "min-w-0")}>
      <div className="px-4 pt-4 pb-3 sm:px-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <ScopePills value={view} onChange={setView} options={options} testIdPrefix="velocity-trend" />
          {cycle ? (
            <span className="flex items-center gap-2 text-xs text-muted-foreground">
              <span className="w-4 border-t border-dashed" />
              Period median {report.elapsed === null ? "—" : duration(report.elapsed)}
            </span>
          ) : (
            <ThroughputLegend />
          )}
        </div>
        <DailyTrend report={report} cycle={cycle} />
      </div>
      <div className="border-t border-border px-5 py-3">
        {cycle ? (
          <p className="text-xs text-muted-foreground">
            Cycle time runs from first start to completion, including waits.
            {report.timedCount > 0 &&
              report.completed > 1 &&
              ` Based on ${formatCount(report.timedCount)} of ${formatCount(report.completed)} completed tasks.`}
          </p>
        ) : (
          <OutcomeSummary report={report} />
        )}
      </div>
    </section>
  );
}
