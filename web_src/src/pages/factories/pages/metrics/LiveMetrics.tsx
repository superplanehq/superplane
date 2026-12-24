import { useQuery } from "@tanstack/react-query";
import {
  factoriesDescribeFactoryHealth,
  factoriesDescribeFactoryMetricVelocity,
  factoriesDescribeFactorySpend,
  type FactoriesFactoryHealthPeriod,
  type FactoriesFactoryMetricVelocityPeriod,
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
import { HealthPanels } from "./HealthPanels";
import { SpendPanels } from "./SpendPanels";
import { VelocityPanels } from "./VelocityPanels";
import { defaultLiveView, liveViews, useMetricsParams, type Filter } from "./useMetricsNavigation";

const maxDays = 90;

function validDay(day: string | null): day is string {
  return !!day && /^\d{4}-\d{2}-\d{2}$/.test(day) && !Number.isNaN(Date.parse(day)) && offsetDay(day, 0) === day;
}

function metricsRange(params: URLSearchParams, today: string) {
  const from = params.get("from");
  const to = params.get("to");
  if (validDay(from) && validDay(to) && from <= to && to <= today && from >= offsetDay(to, 1 - maxDays)) {
    return { from, to };
  }
  return { from: offsetDay(today, -29), to: today };
}

function metricsFilter(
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

function useWorkspaceMetrics() {
  const { organizationId, factoryId } = useFactoriesLayout();
  const labelsEnabled = useTaskLabelsEnabled(organizationId);
  const { params, update } = useMetricsParams();
  const view = liveViews.find((item) => item.id === params.get("view")) ?? defaultLiveView;
  const asOf = new Date().toISOString().slice(0, 10);
  const { from, to } = metricsRange(params, asOf);
  const selected = (key: Filter["key"]) => [...new Set(params.getAll(key).filter(Boolean))];
  const labels = labelsEnabled ? selected("label") : [];
  const automationIds = selected("automation");
  const ownerIds = selected("owner");
  const query = { from, to, labels, automationIds, ownerIds };
  const scope = [...factoryQueryKeys.detail(organizationId, factoryId), "metrics", view.id, labelsEnabled];
  const result = useQuery({
    queryKey: [...scope, query],
    enabled: Boolean(organizationId && factoryId),
    staleTime: 60_000,
    queryFn: async ({ signal }) => {
      const options = withOrganizationHeader({ organizationId, path: { factoryId }, query, signal });
      if (view.id === "velocity") {
        const response = await factoriesDescribeFactoryMetricVelocity(options);
        return { view: view.id, ...response.data } as const;
      }
      if (view.id === "health") {
        const response = await factoriesDescribeFactoryHealth(options);
        return { view: view.id, ...response.data } as const;
      }
      const response = await factoriesDescribeFactorySpend(options);
      return { view: view.id, ...response.data } as const;
    },
    // Keep the filter menu open across selections within the same workspace.
    placeholderData: (previous, previousQuery) => {
      const key = previousQuery?.queryKey;
      if (scope.every((part, index) => key?.[index] === part)) return previous;
    },
  });

  const filters = [
    ...(labelsEnabled ? [metricsFilter("label", "Labels", labels, result.data?.labels)] : []),
    metricsFilter("automation", "Automations", automationIds, result.data?.automations),
    metricsFilter("owner", "People", ownerIds, result.data?.owners),
  ];
  const navigation = { view, views: liveViews, asOf, maxDays, filters, update, report: { start: from, end: to } };
  return { navigation, labelsEnabled, result, query };
}

function hasTaskOrRunActivity(period: FactoriesFactoryHealthPeriod | FactoriesFactoryMetricVelocityPeriod) {
  return Boolean(period.hasTaskActivity || period.totals?.finishedRuns);
}

function hasSpendActivity(period: FactoriesFactorySpendPeriod) {
  return Boolean(
    period.taskCount || period.automations?.length || Number(period.modelMicros) || Number(period.computeMicros),
  );
}

function MetricsResult({ result, labelsEnabled, query }: ReturnType<typeof useWorkspaceMetrics>) {
  const report = result.data;
  if (!report?.current || result.isError) {
    return (
      <section role="alert" className={`${factoryCardClassName} space-y-3 py-16 text-center`}>
        <p className="text-sm">SuperPlane could not load workspace metrics.</p>
        <Button size="sm" variant="outline" onClick={() => void result.refetch()}>
          Try again
        </Button>
      </section>
    );
  }

  const active = report.view === "spend" ? hasSpendActivity(report.current) : hasTaskOrRunActivity(report.current);
  if (!active) return <EmptyMetrics />;

  const days = report.previous?.days ?? [];
  const start = days[0]?.date;
  const end = days.at(-1)?.date;
  return (
    <>
      {report.view === "velocity" && (
        <VelocityPanels current={report.current} previous={report.previous} labelsEnabled={labelsEnabled} />
      )}
      {report.view === "health" && (
        <HealthPanels
          key={JSON.stringify(query)}
          current={report.current}
          previous={report.previous}
          labelsEnabled={labelsEnabled}
        />
      )}
      {report.view === "spend" && (
        <SpendPanels current={report.current} previous={report.previous} labelsEnabled={labelsEnabled} />
      )}
      {start && end && <MetricsComparison start={start} end={end} />}
    </>
  );
}

export function LiveMetrics() {
  const metrics = useWorkspaceMetrics();
  const loading = metrics.result.isPending || metrics.result.isPlaceholderData;
  return (
    <MetricsLayout navigation={metrics.navigation}>
      {loading && (
        <div role="status" className="py-24 text-center text-sm text-muted-foreground">
          Loading metrics…
        </div>
      )}
      {/* Keep chart selections but hide stale totals while filters change. */}
      <div className="space-y-4" hidden={loading}>
        {!metrics.result.isPending && <MetricsResult {...metrics} />}
      </div>
    </MetricsLayout>
  );
}
