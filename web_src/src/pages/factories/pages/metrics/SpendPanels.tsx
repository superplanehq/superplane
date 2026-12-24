import { useState } from "react";
import { Bot } from "lucide-react";
import type { FactoriesFactorySpendPeriod } from "@/api-client";
import { cn } from "@/lib/utils";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { MetricCards } from "./MetricCards";
import { ActivityChart, SpendChart } from "./MetricsCharts";
import { formatCount, formatSpend } from "./metricsReport";
import { SpendRanks } from "./SpendRankCards";
import type { SpendGroup } from "./spendBreakdown";
import { spendPeriod, type SpendPeriod } from "./spendPeriod";

const cards = [
  { name: "Total spend", metric: "spend", color: "var(--color-indigo-400)" },
  { name: "Average per task", metric: "averageTaskCost", color: "var(--color-amber-400)" },
  { name: "Models", metric: "model", color: "var(--color-sky-400)" },
  { name: "Sandboxes", metric: "compute", color: "var(--color-teal-400)" },
] as const;

function Automations({ rows }: { rows: SpendPeriod["automations"] }) {
  const grid =
    "grid grid-cols-[minmax(0,1fr)_54px_52px_72px] items-center gap-2 px-5 sm:grid-cols-[minmax(0,1fr)_160px_85px_76px_95px] sm:gap-5";
  return (
    <section aria-label="Automations" className={cn(factoryCardClassName, "pb-2")}>
      <h2 className="px-5 pt-4 pb-2 text-sm font-semibold">Automations</h2>
      <div className={cn(grid, "border-b border-border py-2 text-right text-xs text-muted-foreground")}>
        <span className="text-left">Name</span>
        <span className="hidden text-left sm:block">Last 24 runs</span>
        <span>Finished</span>
        <span>Failed</span>
        <span>Spend</span>
      </div>
      {rows.map(({ id, name, recentFailures, finished, failed, spend }) => (
        <div key={id} className={cn(grid, "w-full min-w-0 py-3 text-right text-[13px] tabular-nums")}>
          <span className="flex min-w-0 items-center gap-2 text-left font-medium">
            <Bot className="hidden size-4 text-muted-foreground sm:inline" />
            <span className="truncate" title={name}>
              {name}
            </span>
          </span>
          <span aria-hidden className="hidden gap-0.5 sm:flex">
            {recentFailures.map((failure, index) => (
              <span
                key={index}
                className={cn("h-4 w-1 flex-none rounded-[1px]", failure ? "bg-rose-400" : "bg-emerald-500/70")}
              />
            ))}
          </span>
          <span>{formatCount(finished)}</span>
          <span className={failed ? "text-rose-600 dark:text-rose-400" : "text-muted-foreground"}>
            {formatCount(failed)}
          </span>
          <span>{formatSpend(spend)}</span>
        </div>
      ))}
    </section>
  );
}

export function SpendBody({
  totals,
  previous,
  days,
  breakdown,
  rankings,
  automations,
  onGroupChange,
  labelsEnabled,
}: SpendPeriod & {
  onGroupChange: (group: SpendGroup) => void;
  labelsEnabled: boolean;
}) {
  const metrics = cards.map((card) => {
    const value = totals[card.metric];
    return {
      ...card,
      value,
      display: value === null ? "—" : formatSpend(value),
      previous: previous?.[card.metric] ?? null,
    };
  });
  return (
    <>
      <MetricCards metrics={metrics} days={days} />
      <div className="grid min-w-0 grid-cols-1 gap-4 lg:grid-cols-[1.42fr_1fr]">
        <ActivityChart breakdown={breakdown} />
        <SpendChart totals={totals} breakdown={breakdown} onGroupChange={onGroupChange} />
      </div>
      <SpendRanks rankings={rankings} labelsEnabled={labelsEnabled} />
      {automations.length > 0 && <Automations rows={automations} />}
    </>
  );
}

export function SpendPanels({
  current,
  previous,
  labelsEnabled,
  compareTaskAverage = true,
}: {
  current: FactoriesFactorySpendPeriod;
  previous?: FactoriesFactorySpendPeriod;
  labelsEnabled: boolean;
  compareTaskAverage?: boolean;
}) {
  const [group, setGroup] = useState<SpendGroup>("Automation");
  const period = spendPeriod(current, previous, group);
  if (period.previous && !compareTaskAverage) period.previous.averageTaskCost = null;
  return <SpendBody {...period} labelsEnabled={labelsEnabled} onGroupChange={setGroup} />;
}
