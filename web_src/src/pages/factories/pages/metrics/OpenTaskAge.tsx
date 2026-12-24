import { ChevronRight } from "lucide-react";
import { Button } from "@/components/ui/button";
import { formatCompactDuration } from "@/lib/duration";
import { cn } from "@/lib/utils";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { dateLabel, elapsedMinutes, formatCount, offsetDay, type MetricsReport } from "./metricsReport";

function openWork(report: MetricsReport) {
  const cutoff = offsetDay(report.end, 1);
  const ages = [
    { label: "Under 1 day", color: "bg-sky-400", count: 0 },
    { label: "1–3 days", color: "bg-indigo-400", count: 0 },
    { label: "3 days or more", color: "bg-amber-500", count: 0 },
  ];
  const groups = new Map<string, { reason: string; count: number; oldest: number }>();
  for (const task of report.open) {
    const minutes = elapsedMinutes(task, cutoff) ?? 0;
    const days = minutes / 1440;
    const bucket = days < 1 ? 0 : days < 3 ? 1 : 2;
    ages[bucket].count++;
    const reason = task.waitingFor ?? "No recorded reason";
    const row = groups.get(reason) ?? { reason, count: 0, oldest: 0 };
    row.count++;
    row.oldest = Math.max(row.oldest, minutes);
    groups.set(reason, row);
  }
  return { ages, rows: [...groups.values()].sort((a, b) => b.oldest - a.oldest) };
}

export function OpenTaskAge({ report, onViewAll }: { report: MetricsReport; onViewAll: () => void }) {
  const { ages, rows } = openWork(report);
  return (
    <section className={cn(factoryCardClassName, "flex min-w-0 flex-col px-5 py-4")}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-sm font-semibold">Open tasks by age</h2>
        {report.open.length > 0 && (
          <Button variant="link" size="xs" className="h-7 px-0 text-muted-foreground" onClick={onViewAll}>
            View all {formatCount(report.open.length)} <ChevronRight className="size-3" />
          </Button>
        )}
      </div>
      {report.open.length === 0 ? (
        <p className="my-auto py-8 text-sm text-muted-foreground">
          No started tasks were open on {dateLabel(report.end)}.
        </p>
      ) : (
        <>
          <div aria-hidden className="mt-4 flex h-3 gap-0.5 overflow-hidden rounded-sm">
            {ages.map(
              ({ count, label, color }) =>
                count > 0 && <span key={label} className={color} style={{ flexGrow: count }} />,
            )}
          </div>
          <ul className="mt-3 flex flex-wrap justify-between gap-2 text-xs text-muted-foreground">
            {ages.map(({ label, color, count }) => (
              <li key={label} className="flex items-center gap-1.5">
                <span className={cn("size-2 rounded-[2px]", color)} />
                {label}
                <strong className="font-medium tabular-nums text-foreground">{formatCount(count)}</strong>
              </li>
            ))}
          </ul>
          <table aria-label="Open tasks by wait reason" className="my-3 w-full text-right text-[13px] tabular-nums">
            <thead className="border-b border-border text-xs text-muted-foreground">
              <tr className="[&>th]:py-2 [&>th]:font-medium">
                <th scope="col" className="text-left">
                  Wait reason
                </th>
                <th scope="col">Tasks</th>
                <th scope="col" className="pl-3">
                  Oldest task
                </th>
              </tr>
            </thead>
            <tbody>
              {rows.map(({ reason, count, oldest }) => (
                <tr key={reason}>
                  <th scope="row" className="py-1.5 pr-3 text-left font-normal wrap-anywhere">
                    {reason}
                  </th>
                  <td>{formatCount(count)}</td>
                  <td className="pl-3 font-medium whitespace-nowrap">
                    {formatCompactDuration(oldest * 60_000) || "<1m"}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          <p className="mt-auto border-t border-border pt-3 text-xs text-muted-foreground">
            Age runs from the first task start through {dateLabel(report.end)}.
          </p>
        </>
      )}
    </section>
  );
}
