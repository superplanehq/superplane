import { ArrowDownRight, ArrowUpRight } from "lucide-react";
import { cn } from "@/lib/utils";
import { formatCount } from "./metricsReport";

export function Change({
  value,
  previous,
  better,
  percentagePoints = false,
}: {
  value: number | null;
  previous: number | null;
  better?: "up" | "down";
  percentagePoints?: boolean;
}) {
  if (value === 0 && previous === 0) return <span className="text-muted-foreground">No change</span>;
  if (value === null || previous === null || (!percentagePoints && previous === 0))
    return <span className="text-muted-foreground">No comparison</span>;
  const delta = percentagePoints
    ? Math.round((value - previous) * 1000) / 10
    : Math.round(((value - previous) / previous) * 100);
  if (!delta) return <span className="text-muted-foreground">No change</span>;
  const direction = delta > 0 ? "up" : "down";
  const Icon = delta > 0 ? ArrowUpRight : ArrowDownRight;
  const tone =
    better === undefined
      ? "text-muted-foreground"
      : direction === better
        ? "text-emerald-700 dark:text-emerald-400"
        : "text-rose-600 dark:text-rose-400";
  return (
    <span className={cn("inline-flex items-center gap-0.5 font-medium", tone)}>
      <Icon className="size-3.5" aria-hidden />
      <span className="sr-only">{direction} </span>
      {formatCount(Math.abs(delta))}
      {percentagePoints ? " pp" : "%"}
    </span>
  );
}
