import { useState } from "react";
import { ChevronDown } from "lucide-react";
import { getNiceTickValues } from "recharts";
import { Frame, FrameFooter, FrameHeader, FramePanel } from "@/components/reui/frame";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import { formatCount, formatSpend } from "./metricsReport";
import type { SpendComparison } from "./spendPeriod";

const limit = 8;
const grid =
  "grid grid-cols-[32%_minmax(0,1fr)_6rem] @xl:grid-cols-[13rem_minmax(0,1fr)_7rem] items-center gap-3 @xl:gap-6 px-2";

function signedSpend(value: number) {
  if (!value) return formatSpend(0);
  const amount = Math.abs(value);
  return (value > 0 ? "+" : "-") + (amount < 0.5 ? "<$0.01" : formatSpend(amount));
}

function ChangeBars({ comparison }: { comparison: SpendComparison }) {
  const [expanded, setExpanded] = useState(false);
  const { rows } = comparison;
  const values = rows.map((row) => row.delta);
  const ticks = getNiceTickValues([Math.min(0, ...values), Math.max(0, ...values)], 5, false);
  const min = ticks[0];
  const max = ticks[ticks.length - 1];
  const placeOf = (value: number) => ((value - min) / (max - min)) * 100;

  return (
    <div className="@container text-xs tabular-nums">
      <div className={cn(grid, "h-7 text-muted-foreground")} aria-hidden>
        <span>Automation</span>
        <div className="relative h-4">
          {ticks.map((tick, i) => (
            <span
              key={tick}
              style={{ left: `${placeOf(tick)}%` }}
              className={cn(
                "absolute -translate-x-1/2",
                tick !== 0 && "@max-2xl:hidden",
                i === 0 && "translate-x-0",
                i === ticks.length - 1 && "-translate-x-full",
              )}
            >
              {tick % 100 ? formatSpend(tick) : (tick < 0 ? "-$" : "$") + formatCount(Math.abs(tick) / 100)}
            </span>
          ))}
        </div>
        <span className="text-right">Change</span>
      </div>
      <ul aria-label="Spend change by automation">
        {(expanded ? rows : rows.slice(0, limit)).map(({ id, name, before, after, delta }) => (
          <li key={id} className="border-b border-dashed border-border/60 last:border-0">
            <Tooltip>
              <TooltipTrigger asChild>
                <div
                  tabIndex={0}
                  className={cn(
                    grid,
                    "h-[34px] rounded-full text-[13px] outline-ring/50 transition-colors hover:bg-muted/70 focus-visible:bg-muted/70 focus-visible:outline-2",
                  )}
                >
                  <span className="truncate">{name}</span>
                  <div aria-hidden className="relative h-full">
                    {ticks.map((tick) => (
                      <span
                        key={tick}
                        style={{ left: `${placeOf(tick)}%` }}
                        className={cn("absolute inset-y-0 w-px", tick ? "bg-foreground/[0.06]" : "bg-foreground/25")}
                      />
                    ))}
                    {delta !== 0 && (
                      <span
                        className={cn(
                          "absolute top-1/2 h-3 min-w-px -translate-y-1/2 rounded-full motion-safe:transition-transform motion-safe:duration-[520ms] motion-safe:ease-[cubic-bezier(0.23,1,0.32,1)] motion-safe:starting:scale-x-0",
                          delta > 0
                            ? "origin-left bg-linear-to-r from-amber-500/70 to-amber-500"
                            : "origin-right bg-linear-to-l from-emerald-500/70 to-emerald-500",
                        )}
                        style={{
                          left: `${placeOf(Math.min(0, delta))}%`,
                          width: `${Math.abs(placeOf(delta) - placeOf(0))}%`,
                        }}
                      />
                    )}
                  </div>
                  <span
                    className={cn(
                      "text-right font-medium",
                      delta < 0 && "text-emerald-700 dark:text-emerald-400",
                      delta === 0 && "text-muted-foreground",
                    )}
                  >
                    {signedSpend(delta)}
                  </span>
                </div>
              </TooltipTrigger>
              <TooltipContent
                sideOffset={4}
                className="grid max-w-sm grid-cols-[1fr_auto] gap-x-4 gap-y-1 p-3 tabular-nums"
              >
                <strong className="col-span-2 wrap-anywhere">{name}</strong>
                <span>{comparison.before}</span>
                <span className="text-right">{formatSpend(before)}</span>
                <span>{comparison.after}</span>
                <span className="text-right">{formatSpend(after)}</span>
              </TooltipContent>
            </Tooltip>
          </li>
        ))}
      </ul>
      {rows.length > limit && (
        <Button
          variant="link"
          size="xs"
          className="mx-auto mt-1 flex text-muted-foreground"
          aria-expanded={expanded}
          onClick={() => setExpanded(!expanded)}
        >
          {expanded ? "Show less" : `View all ${formatCount(rows.length)} automations`}
          <ChevronDown className={cn("size-3", expanded && "rotate-180")} />
        </Button>
      )}
    </div>
  );
}

function ChangeSummary({ comparison }: { comparison: SpendComparison }) {
  if (comparison.incomplete)
    return (
      <FrameFooter className="text-xs text-muted-foreground">
        Some charges may lack an automation because run history is incomplete.
      </FrameFooter>
    );
  const { rows, delta } = comparison;
  const [first, second] = rows;
  const sameDirection = (change: number) => Math.sign(change) === Math.sign(delta);
  if (rows.length < 3 || !delta || !sameDirection(first.delta) || !sameDirection(second.delta)) return null;
  const share = Math.round(((first.delta + second.delta) / delta) * 100);
  if (share <= 0 || share > 100) return null;
  return (
    <FrameFooter className="block text-[13px] text-muted-foreground wrap-anywhere">
      <strong className="font-medium text-foreground">{first.name}</strong> and{" "}
      <strong className="font-medium text-foreground">{second.name}</strong> accounted for{" "}
      <strong className="font-medium text-foreground">{share}%</strong> of the {delta > 0 ? "increase" : "decrease"}.
    </FrameFooter>
  );
}

export function AutomationSpendChanges({ comparison }: { comparison: SpendComparison }) {
  return (
    <Frame dense role="region" aria-label="Spend changes by automation">
      <FrameHeader className="flex-row flex-wrap items-center justify-between gap-2">
        <h2 className="text-sm font-semibold">Spend changes by automation</h2>
        <div className="flex gap-4 text-xs text-muted-foreground">
          <span className="flex items-center gap-1.5">
            <span className="size-2 rounded-xs bg-amber-500" />
            Increase
          </span>
          <span className="flex items-center gap-1.5">
            <span className="size-2 rounded-xs bg-emerald-500" />
            Decrease
          </span>
        </div>
      </FrameHeader>
      <FramePanel>
        <div className="mb-3 flex flex-wrap items-baseline gap-x-3 gap-y-1">
          <strong className="text-2xl font-semibold tracking-tight tabular-nums">
            {signedSpend(comparison.delta)}
          </strong>
          <span className="text-xs text-muted-foreground">
            {comparison.after} vs. {comparison.before}
          </span>
        </div>
        <ChangeBars comparison={comparison} />
      </FramePanel>
      <ChangeSummary comparison={comparison} />
    </Frame>
  );
}
