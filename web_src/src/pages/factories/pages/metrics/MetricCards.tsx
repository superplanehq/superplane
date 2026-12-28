import type { ReactNode } from "react";
import { cn } from "@/lib/utils";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { Change } from "./Change";
import { Sparkline } from "./MetricsCharts";
import { formatCount } from "./metricsReport";

interface MetricCard<Key extends string> {
  name: string;
  metric: Key;
  value: number | null;
  previous: number | null;
  color: string;
  display?: ReactNode;
  better?: "up" | "down";
}

export function MetricCards<Key extends string>({
  metrics,
  days,
  runCount,
}: {
  metrics: readonly MetricCard<Key>[];
  days: Record<NoInfer<Key>, number | null>[];
  runCount?: number;
}) {
  return (
    <div
      className={cn(
        "grid grid-cols-2 gap-3 lg:gap-4",
        metrics.length === 3 && "sm:grid-cols-3 max-sm:[&>:first-child]:col-span-2",
        metrics.length === 4 && "lg:grid-cols-4",
      )}
    >
      {metrics.map((item) => (
        <article
          key={item.metric}
          aria-label={item.name}
          className={cn(factoryCardClassName, "relative flex min-w-0 flex-col items-start gap-1 px-4 py-4 sm:px-5")}
        >
          <span className="text-[13px] font-medium text-muted-foreground">{item.name}</span>
          <span className="text-[1.55rem] font-semibold leading-tight tracking-tight tabular-nums md:text-[1.75rem]">
            {item.display ?? (item.value === null ? "—" : formatCount(item.value))}
            {item.metric === "failed" && runCount !== undefined && (
              <span className="ml-1 text-sm font-normal text-muted-foreground">/ {formatCount(runCount)}</span>
            )}
          </span>
          <span
            className="mt-0.5 inline-flex items-center text-xs"
            title={`Compared with the previous ${days.length} days`}
          >
            <Change
              value={item.value}
              previous={item.previous}
              better={item.better}
              percentagePoints={item.metric === "successRate" || item.metric === "completionRate"}
            />
          </span>
          {item.value !== null && <Sparkline days={days} metric={item.metric} color={item.color} />}
        </article>
      ))}
    </div>
  );
}
