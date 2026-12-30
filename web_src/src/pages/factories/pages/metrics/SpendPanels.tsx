import { useState } from "react";
import type { FactoriesFactorySpendPeriod } from "@/api-client";
import { AutomationSpendChanges } from "./AutomationSpendChanges";
import { MetricCards } from "./MetricCards";
import { ActivityChart, SpendChart } from "./MetricsCharts";
import { formatSpend } from "./metricsReport";
import { SpendRanks } from "./SpendRankCards";
import type { SpendGroup } from "./spendBreakdown";
import { spendPeriod } from "./spendPeriod";

const cards = [
  { name: "Total spend", metric: "spend", color: "var(--color-indigo-400)" },
  { name: "Average per task", metric: "averageTaskCost", color: "var(--color-amber-400)" },
  { name: "Models", metric: "model", color: "var(--color-sky-400)" },
  { name: "Sandboxes", metric: "compute", color: "var(--color-teal-400)" },
] as const;

export function SpendPanels({
  current,
  previous: previousPeriod,
  labelsEnabled,
}: {
  current: FactoriesFactorySpendPeriod;
  previous?: FactoriesFactorySpendPeriod;
  labelsEnabled: boolean;
}) {
  const [group, setGroup] = useState<SpendGroup>("Automation");
  const { totals, previous, days, breakdown, rankings, changes } = spendPeriod(current, previousPeriod, group);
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
        <SpendChart totals={totals} breakdown={breakdown} onGroupChange={setGroup} />
      </div>
      <SpendRanks rankings={rankings} labelsEnabled={labelsEnabled} />
      {changes && <AutomationSpendChanges comparison={changes} />}
    </>
  );
}
