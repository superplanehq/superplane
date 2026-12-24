import { useQuery } from "@tanstack/react-query";
import {
  factoriesDescribeFactorySpend,
  type FactoriesFactorySpendOption,
  type FactoriesFactorySpendPeriod,
} from "@/api-client";
import { Button } from "@/components/ui/button";
import { factoryQueryKeys } from "@/hooks/useFactoryData";
import { useTaskLabelsEnabled } from "@/hooks/useTaskLabelsEnabled";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { useFactoriesLayout } from "../../layout/factoriesLayoutContext";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { EmptyMetrics, MetricsComparison, MetricsLayout } from "./MetricsLayout";
import { offsetDay } from "./metricsReport";
import { SpendPanels } from "./SpendPanels";
import { useMetricsParams, type Filter } from "./useMetricsNavigation";

const maxDays = 90;

function validDay(day: string | null): day is string {
  return !!day && /^\d{4}-\d{2}-\d{2}$/.test(day) && !Number.isNaN(Date.parse(day)) && offsetDay(day, 0) === day;
}

function spendRange(params: URLSearchParams, today: string) {
  const from = params.get("from");
  const to = params.get("to");
  if (validDay(from) && validDay(to) && from <= to && to <= today && from >= offsetDay(to, 1 - maxDays)) {
    return { from, to };
  }
  return { from: offsetDay(today, -29), to: today };
}

function spendFilter(
  key: Filter["key"],
  title: string,
  selected: string[],
  choices: FactoriesFactorySpendOption[] = [],
): Filter {
  const options = choices.flatMap(({ id, name }) => (id ? [{ value: id, label: name || id }] : []));
  // A task may have left the selected window. Keep the chip removable.
  for (const value of selected) {
    if (!options.some((option) => option.value === value)) options.push({ value, label: value });
  }
  return { key, title, options, selected };
}

function useWorkspaceSpend() {
  const { organizationId, factoryId } = useFactoriesLayout();
  const labelsEnabled = useTaskLabelsEnabled(organizationId);
  const { params, update } = useMetricsParams();
  const asOf = new Date().toISOString().slice(0, 10);
  const { from, to } = spendRange(params, asOf);
  const selected = (key: Filter["key"]) => [...new Set(params.getAll(key).filter(Boolean))];
  const labels = labelsEnabled ? selected("label") : [];
  const automationIds = selected("automation");
  const ownerIds = selected("owner");
  const query = { from, to, labels, automationIds, ownerIds };
  const result = useQuery({
    queryKey: [...factoryQueryKeys.detail(organizationId, factoryId), "spend", labelsEnabled, query],
    enabled: Boolean(organizationId && factoryId),
    staleTime: 60_000,
    queryFn: async ({ signal }) => {
      const response = await factoriesDescribeFactorySpend(
        withOrganizationHeader({ organizationId, path: { factoryId }, query, signal }),
      );
      return response.data;
    },
    // Keep the filter menu open across selections within the same workspace.
    placeholderData: (previous, previousQuery) => {
      const key = previousQuery?.queryKey;
      if (key?.[1] === organizationId && key[2] === factoryId && key[4] === labelsEnabled) return previous;
    },
  });

  const filters = [
    ...(labelsEnabled ? [spendFilter("label", "Labels", labels, result.data?.labels)] : []),
    spendFilter("automation", "Automations", automationIds, result.data?.automations),
    spendFilter("owner", "People", ownerIds, result.data?.owners),
  ];
  const navigation = { asOf, maxDays, filters, update, report: { start: from, end: to } };
  return { navigation, labelsEnabled, result };
}

function hasActivity(period: FactoriesFactorySpendPeriod) {
  return Boolean(
    period.taskCount || period.automations?.length || Number(period.modelMicros) || Number(period.computeMicros),
  );
}

function SpendResult({ result, labelsEnabled }: ReturnType<typeof useWorkspaceSpend>) {
  const { current, previous } = result.data ?? {};
  if (!current || result.isError) {
    return (
      <section role="alert" className={`${factoryCardClassName} space-y-3 py-16 text-center`}>
        <p className="text-sm">SuperPlane could not load workspace spend.</p>
        <Button size="sm" variant="outline" onClick={() => void result.refetch()}>
          Try again
        </Button>
      </section>
    );
  }
  if (!hasActivity(current)) return <EmptyMetrics />;
  const start = previous?.days?.[0]?.date;
  const end = previous?.days?.at(-1)?.date;
  return (
    <>
      <SpendPanels current={current} previous={previous} labelsEnabled={labelsEnabled} />
      {start && end && <MetricsComparison start={start} end={end} />}
    </>
  );
}

export function LiveSpend() {
  const spend = useWorkspaceSpend();
  const loading = spend.result.isPending || spend.result.isPlaceholderData;
  return (
    <MetricsLayout navigation={spend.navigation}>
      {loading && (
        <div role="status" className="py-24 text-center text-sm text-muted-foreground">
          Loading spend…
        </div>
      )}
      {/* Keep the grouping and ranking selection, but hide stale totals while filters change. */}
      <div className="space-y-4" hidden={loading}>
        {!spend.result.isPending && <SpendResult {...spend} />}
      </div>
    </MetricsLayout>
  );
}
