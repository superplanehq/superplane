import { useState } from "react";
import { ChevronRight } from "lucide-react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { ScopePills } from "../../workOrders/header/ScopePills";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import {
  dateLabel,
  formatCount,
  formatRate,
  formatSpend,
  spendOf,
  type MetricsReport,
  type MetricsRun,
} from "./metricsReport";

const scopes = [
  { id: "failed", label: "With failures", tooltip: "Show automations with at least one failed run" },
  { id: "all", label: "All", tooltip: "Show all automations that ran in this period" },
] as const;

const status = {
  passed: { label: "Succeeded", color: "bg-emerald-500/60" },
  failed: { label: "Failed", color: "bg-rose-400" },
  none: { label: "No runs", color: "bg-muted-foreground/15" },
};

function DailyResults({ runs, days }: { runs: MetricsRun[]; days: MetricsReport["days"] }) {
  const totals = new Map<string, { count: number; failed: number }>();
  for (const run of runs) {
    const date = run.finishedAt.slice(0, 10);
    const day = totals.get(date) ?? { count: 0, failed: 0 };
    day.count++;
    if (run.failure) day.failed++;
    totals.set(date, day);
  }
  return (
    <div className="flex h-8 items-stretch gap-0.5">
      {days.map(({ date }) => {
        const { count, failed } = totals.get(date) ?? { count: 0, failed: 0 };
        const label =
          dateLabel(date) + " · " + (count ? `${formatCount(failed)} of ${formatCount(count)} failed` : "No runs");
        return (
          <span
            key={date}
            title={label}
            className={cn(
              "flex flex-1 flex-col overflow-hidden rounded-[2px] hover:ring-1 hover:ring-foreground",
              !count && status.none.color,
            )}
          >
            <span className="sr-only">{label}</span>
            {failed > 0 && <span className={cn("min-h-px", status.failed.color)} style={{ flex: failed }} />}
            {count > failed && <span className={status.passed.color} style={{ flex: count - failed }} />}
          </span>
        );
      })}
    </div>
  );
}

export function AutomationReliability({ report, onViewAll }: { report: MetricsReport; onViewAll: () => void }) {
  const [scope, setScope] = useState<(typeof scopes)[number]["id"]>("failed");
  const { automations, failed, days } = report;
  const filtered = failed.length > 0 && scope === "failed";
  const rows = automations
    .filter((row) => !filtered || row.failed.length)
    .sort((a, b) => b.failed.length - a.failed.length || b.runs.length - a.runs.length);
  return (
    <section className={cn(factoryCardClassName, "min-w-0")}>
      <div className="flex flex-wrap items-center justify-between gap-2 px-5 pt-4 pb-3">
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
          <h2 className="text-sm font-semibold">Automation reliability</h2>
          <span className="text-xs text-muted-foreground">
            {formatCount(failed.length)} of {formatCount(report.runs.length)} runs failed
          </span>
        </div>
        {failed.length > 0 && (
          <ScopePills value={scope} onChange={setScope} options={scopes} testIdPrefix="metrics-reliability" />
        )}
      </div>
      <div className="overflow-x-auto">
        <table className="w-full text-right text-[13px] tabular-nums" aria-label="Automation reliability">
          <thead className="border-y border-border text-xs whitespace-nowrap text-muted-foreground">
            <tr className="[&>th]:px-3 [&>th]:py-2 [&>th]:font-medium">
              <th scope="col" className="sticky left-0 bg-card text-left first:pl-5">
                Automation
              </th>
              <th scope="col" className="text-left">
                <span className="flex justify-between gap-2">
                  <span>{dateLabel(report.start)}</span>
                  <span className="hidden xl:block">Daily results</span>
                  {days.length > 1 && <span>{dateLabel(report.end)}</span>}
                </span>
              </th>
              <th scope="col">Runs</th>
              <th scope="col" aria-sort="descending">
                Failed
              </th>
              <th scope="col">Success rate</th>
              <th scope="col" className="last:pr-5">
                Failed run cost
              </th>
            </tr>
          </thead>
          <tbody className="divide-y divide-border/60">
            {rows.map(({ name, runs, failed }) => (
              <tr key={name} className="[&>td]:px-3 [&>td]:py-3">
                <th scope="row" className="sticky left-0 w-1/4 bg-card py-2.5 pr-2 pl-5 text-left font-medium">
                  <span className="block w-36 wrap-anywhere sm:w-60">{name}</span>
                  {failed.length > 0 && (
                    <span
                      className="mt-0.5 block w-36 truncate text-xs font-normal text-muted-foreground sm:w-60"
                      title={failed[0].failure}
                    >
                      <span className="sr-only">Latest error · </span>
                      {failed[0].failure}
                    </span>
                  )}
                </th>
                <td style={{ minWidth: Math.max(128, days.length * 8 + 24) }}>
                  <DailyResults runs={runs} days={days} />
                </td>
                <td>{formatCount(runs.length)}</td>
                <td
                  className={failed.length ? "font-medium text-rose-600 dark:text-rose-400" : "text-muted-foreground"}
                >
                  {formatCount(failed.length)}
                </td>
                <td>{formatRate((runs.length - failed.length) / runs.length)}</td>
                <td className="whitespace-nowrap last:pr-5">{formatSpend(spendOf(failed))}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border px-5 py-3 text-xs text-muted-foreground">
        <div className="flex flex-wrap gap-x-4 gap-y-1">
          {Object.values(status).map(({ label, color }) => (
            <span key={label} className="flex items-center gap-1.5">
              <span className={cn("size-2.5 rounded-[2px]", color)} />
              {label}
            </span>
          ))}
        </div>
        {failed.length > 0 && (
          <Button variant="link" size="xs" className="h-5 px-0 text-muted-foreground" onClick={onViewAll}>
            View all failed runs <ChevronRight className="size-3" />
          </Button>
        )}
      </div>
    </section>
  );
}
