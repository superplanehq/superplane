import { useState, type Ref } from "react";
import { Badge } from "@/components/reui/badge";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { ChevronRight } from "lucide-react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { ScopePills } from "../../workOrders/header/ScopePills";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { dateLabel, formatCount, formatRate, formatSpend } from "./metricsReport";
import type { HealthReport, HealthAutomation } from "./healthReport";

const scopes = [
  { id: "failed", label: "With failures", tooltip: "Show automations with at least one failed run" },
  { id: "all", label: "All", tooltip: "Show all automations that ran in this period" },
] as const;

const status = {
  passed: { label: "Succeeded", color: "bg-emerald-500/60" },
  failed: { label: "Failed", color: "bg-rose-400" },
  none: { label: "No runs", color: "bg-muted-foreground/15" },
};

export type FailureScope = "all" | { automationId: string; name: string; date: string };
type FailureAction = { onViewFailures?: (scope: FailureScope, trigger: HTMLButtonElement) => void };

function DailyResults({ automation, onViewFailures }: { automation: HealthAutomation } & FailureAction) {
  const { id, name, daily } = automation;
  const bar = "flex flex-1 flex-col overflow-hidden rounded-[2px] hover:ring-1 hover:ring-foreground";
  return (
    <div className="flex h-8 items-stretch gap-0.5">
      {daily.map(({ date, count, failed }) => {
        const label =
          dateLabel(date) + " · " + (count ? `${formatCount(failed)} of ${formatCount(count)} failed` : "No runs");
        const result = (
          <>
            {failed > 0 && <span className={cn("min-h-px", status.failed.color)} style={{ flex: failed }} />}
            {count > failed && <span className={status.passed.color} style={{ flex: count - failed }} />}
          </>
        );
        if (failed > 0 && id && date && onViewFailures) {
          return (
            <Button
              key={date}
              type="button"
              variant="ghost"
              title={label}
              aria-label={name + " · " + label}
              aria-haspopup="dialog"
              className={cn(
                bar,
                "h-full min-w-0 cursor-pointer items-stretch gap-0 p-0 hover:bg-transparent dark:hover:bg-transparent",
              )}
              onClick={(event) => onViewFailures({ automationId: id, name, date }, event.currentTarget)}
            >
              {result}
            </Button>
          );
        }
        return (
          <span key={date} title={label} className={cn(bar, !count && status.none.color)}>
            <span className="sr-only">{label}</span>
            {result}
          </span>
        );
      })}
    </div>
  );
}

function runTime(at: string) {
  return dateLabel(at) + ", " + at.slice(11, 16) + " UTC";
}

function FailureStreaks({ automation }: { automation: HealthAutomation }) {
  const streaks = [automation.ongoingStreak, automation.longestRecoveredStreak].filter((streak) => streak != null);
  if (!streaks.length) return null;
  return (
    <div className="mt-2 flex flex-wrap gap-2">
      {streaks.map(({ count, firstFailureAt, lastFailureAt, recoveredAt }) => (
        <Tooltip key={firstFailureAt}>
          <TooltipTrigger asChild>
            <Badge variant={recoveredAt ? "secondary" : "destructive-light"} tabIndex={0}>
              {formatCount(count ?? 0)} consecutive failures · {recoveredAt ? "Recovered" : "Ongoing"}
            </Badge>
          </TooltipTrigger>
          <TooltipContent>
            {firstFailureAt && <div>First failure · {runTime(firstFailureAt)}</div>}
            {lastFailureAt && <div>Last failure · {runTime(lastFailureAt)}</div>}
            {recoveredAt && <div>Next successful run · {runTime(recoveredAt)}</div>}
          </TooltipContent>
        </Tooltip>
      ))}
    </div>
  );
}

export function AutomationReliability({
  report,
  headingRef,
  onViewFailures,
}: { report: HealthReport; headingRef: Ref<HTMLHeadingElement> } & FailureAction) {
  const [scope, setScope] = useState<(typeof scopes)[number]["id"]>("failed");
  const { automations, failed, days } = report;
  const filtered = failed > 0 && scope === "failed";
  const rows = automations
    .filter((row) => !filtered || row.failed)
    .sort((a, b) => b.failed - a.failed || b.runs - a.runs);
  return (
    <section className={cn(factoryCardClassName, "min-w-0")}>
      <div className="flex flex-wrap items-center justify-between gap-2 px-5 pt-4 pb-3">
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
          <h2 ref={headingRef} tabIndex={-1} className="text-sm font-semibold">
            Automation reliability
          </h2>
          <span className="text-xs text-muted-foreground">
            {formatCount(failed)} of {formatCount(report.runs)} runs failed
          </span>
        </div>
        {failed > 0 && (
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
            {rows.map((automation) => {
              const { id, name, runs, failed, latestFailure, spend } = automation;
              return (
                <tr key={id} className="[&>td]:px-3 [&>td]:py-3">
                  <th scope="row" className="sticky left-0 w-1/4 bg-card py-2.5 pr-2 pl-5 text-left font-medium">
                    <span className="block w-36 wrap-anywhere sm:w-60">{name}</span>
                    {latestFailure && (
                      <span
                        className="mt-0.5 block w-36 truncate text-xs font-normal text-muted-foreground sm:w-60"
                        title={latestFailure}
                      >
                        <span className="sr-only">Latest error · </span>
                        {latestFailure}
                      </span>
                    )}
                  </th>
                  <td style={{ minWidth: Math.max(128, days.length * 8 + 24) }}>
                    <DailyResults automation={automation} onViewFailures={onViewFailures} />
                    <FailureStreaks automation={automation} />
                  </td>
                  <td>{formatCount(runs)}</td>
                  <td className={failed ? "font-medium text-rose-600 dark:text-rose-400" : "text-muted-foreground"}>
                    {formatCount(failed)}
                  </td>
                  <td>{runs ? formatRate((runs - failed) / runs) : "—"}</td>
                  <td className="whitespace-nowrap last:pr-5">{formatSpend(spend)}</td>
                </tr>
              );
            })}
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
        {failed > 0 && onViewFailures && (
          <Button
            variant="link"
            size="xs"
            className="h-5 px-0 text-muted-foreground"
            onClick={(event) => onViewFailures("all", event.currentTarget)}
          >
            View all failed runs <ChevronRight className="size-3" />
          </Button>
        )}
      </div>
    </section>
  );
}
