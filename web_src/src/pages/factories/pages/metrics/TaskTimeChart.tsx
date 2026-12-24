import { useState } from "react";
import { Bar, BarChart, CartesianGrid, XAxis, YAxis } from "recharts";
import { ChartContainer, ChartTooltip, ChartTooltipContent } from "@/components/ui/chart";
import { formatCompactDuration } from "@/lib/duration";
import { cn } from "@/lib/utils";
import { ScopePills } from "../../workOrders/header/ScopePills";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { dateLabel, formatCount } from "./metricsReport";

import type { HealthReport } from "./healthReport";

const options = [
  { id: "waiting", label: "Waiting", tooltip: "Daily median wait time" },
  { id: "running", label: "Running", tooltip: "Daily median run time" },
] as const;

const series = {
  waiting: { label: "Median wait time", color: "var(--color-amber-500)" },
  running: { label: "Median run time", color: "var(--color-teal-500)" },
};

function duration(minutes: number) {
  return formatCompactDuration(minutes * 60_000) || "0m";
}

export function TaskTimeChart({ report }: { report: HealthReport }) {
  const [metric, setMetric] = useState<keyof typeof series>("waiting");
  const median = report[metric];
  const { label, color } = series[metric];
  const count = report.healthSampleSize;
  return (
    <section className={cn(factoryCardClassName, "flex min-w-0 flex-col px-5 py-4")}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-sm font-semibold">Time per task</h2>
        <ScopePills value={metric} onChange={setMetric} options={options} testIdPrefix="metrics-task-time" />
      </div>
      {median === null ? (
        <p className="my-auto py-8 text-sm text-muted-foreground">
          No tasks closed during this period with recorded run times.
        </p>
      ) : (
        <>
          <p className="mt-2 text-xs tabular-nums text-muted-foreground">
            {label} <strong className="font-medium text-foreground">{duration(median)}</strong> · {formatCount(count)}{" "}
            closed {count === 1 ? "task" : "tasks"}
          </p>
          <ChartContainer config={series} className="mt-3 h-36 w-full aspect-auto">
            <BarChart data={report.days} margin={{ top: 6, left: 0, bottom: 0, right: 8 }}>
              <CartesianGrid vertical={false} strokeDasharray="3 4" />
              <XAxis
                dataKey="date"
                tickFormatter={(day) => dateLabel(day)}
                tickLine={false}
                axisLine={false}
                tickMargin={8}
                minTickGap={18}
              />
              <YAxis
                tickLine={false}
                axisLine={false}
                width="auto"
                tickCount={4}
                allowDecimals={false}
                tickFormatter={(minutes) =>
                  minutes >= 60 ? formatCount(Math.round(minutes / 6) / 10) + "h" : minutes + "m"
                }
              />
              <ChartTooltip
                cursor={{ fill: "var(--muted)", fillOpacity: 0.35 }}
                content={
                  <ChartTooltipContent
                    labelFormatter={(day, items) => dateLabel(String(items[0]?.payload?.date ?? day), true)}
                    formatter={(value) => (
                      <span>
                        {label} · {duration(Number(value))}
                      </span>
                    )}
                  />
                }
              />
              <Bar dataKey={metric} fill={color} fillOpacity={0.86} maxBarSize={44} isAnimationActive={false} />
            </BarChart>
          </ChartContainer>
          <p className="mt-auto border-t border-border pt-3 text-xs text-muted-foreground">
            Running counts time when at least one linked automation ran. Waiting covers the rest of the time from
            creation to closure, including time in the backlog.
          </p>
        </>
      )}
    </section>
  );
}
