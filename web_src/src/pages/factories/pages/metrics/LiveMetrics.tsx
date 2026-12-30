import { useQuery } from "@tanstack/react-query";
import { useRef, type RefObject } from "react";
import {
  factoriesDescribeFactoryHealth,
  factoriesDescribeFactoryMetricVelocity,
  factoriesDescribeFactorySpend,
  type FactoriesDescribeFactoryHealthResponse,
  type FactoriesDescribeFactoryMetricVelocityResponse,
  type FactoriesDescribeFactorySpendResponse,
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
import { EmptyMetrics, MetricsLayout } from "./MetricsLayout";
import { offsetDay } from "./metricsReport";
import { HealthPanels } from "./HealthPanels";
import { SpendPanels } from "./SpendPanels";
import { VelocityPanels } from "./VelocityPanels";
import { hasPullRequestHistory } from "./velocityReport";
import { defaultLiveView, liveViews, useMetricsParams, type Filter } from "./useMetricsNavigation";

const maxDays = 90;
// Allow one five-minute sync cycle and time for the first backfill.
const maxInitialSyncRefreshes = 7;
type MetricsReport =
  | ({ view: "health" } & FactoriesDescribeFactoryHealthResponse)
  | ({ view: "velocity" } & FactoriesDescribeFactoryMetricVelocityResponse)
  | ({ view: "spend" } & FactoriesDescribeFactorySpendResponse);

function waitingForRepositorySync(report?: MetricsReport) {
  return report?.view === "velocity" && report.current?.repositoryMergesPending;
}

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
  const reportRef = useRef<HTMLDivElement>(null);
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
  const scope = [...factoryQueryKeys.metrics(organizationId, factoryId), view.id, labelsEnabled];
  const result = useQuery<MetricsReport>({
    queryKey: [...scope, query],
    enabled: Boolean(organizationId && factoryId),
    staleTime: 60_000,
    refetchInterval: ({ state }) => {
      if (!waitingForRepositorySync(state.data)) return false;
      // The first response counts as one. Failed refreshes also use the budget.
      return state.dataUpdateCount + state.errorUpdateCount <= maxInitialSyncRefreshes ? 60_000 : false;
    },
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
  return { navigation, labelsEnabled, result, query, reportRef };
}

function hasTaskOrRunActivity(period: FactoriesFactoryHealthPeriod | FactoriesFactoryMetricVelocityPeriod) {
  return Boolean(period.hasTaskActivity || period.totals?.finishedRuns);
}

function hasSpend(period?: FactoriesFactorySpendPeriod) {
  return Boolean(Number(period?.modelMicros) || Number(period?.computeMicros));
}

function RunHistoryNotice({ currentIncomplete }: { currentIncomplete?: boolean }) {
  return (
    <p role="status" className="text-sm text-muted-foreground">
      {currentIncomplete
        ? "Run history is incomplete for the selected period because it starts outside your retention window."
        : "Run history is incomplete for the comparison period because it starts outside your retention window."}
    </p>
  );
}

function MetricsPanels({
  report,
  labelsEnabled,
  query,
  reportRef,
}: {
  report: MetricsReport;
  labelsEnabled: boolean;
  query: ReturnType<typeof useWorkspaceMetrics>["query"];
  reportRef: RefObject<HTMLElement | null>;
}) {
  if (!report.current) return null;
  if (report.view === "health") {
    return (
      <HealthPanels
        key={JSON.stringify(query)}
        current={report.current}
        previous={report.previous}
        query={query}
        reportRef={reportRef}
      />
    );
  }

  if (report.view === "velocity") {
    return <VelocityPanels current={report.current} previous={report.previous} labelsEnabled={labelsEnabled} />;
  }
  return <SpendPanels current={report.current} previous={report.previous} labelsEnabled={labelsEnabled} />;
}

function hasMetrics(report: MetricsReport) {
  if (!report.current) return false;
  if (report.view === "spend") {
    // A drop to zero still has a meaningful comparison.
    const { current, previous } = report;
    return Boolean(current.taskCount || current.automations?.length || hasSpend(current) || hasSpend(previous));
  }
  if (hasTaskOrRunActivity(report.current)) return true;
  return (
    report.view === "velocity" && (hasPullRequestHistory(report.current) || Boolean(report.current.taskColumns?.length))
  );
}

function reportForComparison(report: MetricsReport, automationIds: string[]): MetricsReport {
  if (report.view === "health" || !automationIds.length) return report;
  if (report.current?.runHistoryIncomplete || report.previous?.runHistoryIncomplete) {
    return { ...report, previous: undefined };
  }
  return report;
}

function MetricsResult({ result, labelsEnabled, query, reportRef }: ReturnType<typeof useWorkspaceMetrics>) {
  const report = result.data;
  if (!report?.current || (result.isError && !waitingForRepositorySync(report))) {
    return (
      <section role="alert" className={`${factoryCardClassName} space-y-3 py-16 text-center`}>
        <p className="text-sm">SuperPlane could not load workspace metrics.</p>
        <Button size="sm" variant="outline" onClick={() => void result.refetch()}>
          Try again
        </Button>
      </section>
    );
  }

  const currentIncomplete = report.current.runHistoryIncomplete;
  const showPreviousNotice =
    report.previous?.runHistoryIncomplete && (report.view !== "spend" || query.automationIds.length > 0);
  const visible = reportForComparison(report, query.automationIds);
  return (
    <>
      {(currentIncomplete || showPreviousNotice) && <RunHistoryNotice currentIncomplete={currentIncomplete} />}
      {hasMetrics(visible) ? (
        <MetricsPanels report={visible} labelsEnabled={labelsEnabled} query={query} reportRef={reportRef} />
      ) : (
        <EmptyMetrics />
      )}
    </>
  );
}

export function LiveMetrics() {
  const metrics = useWorkspaceMetrics();
  const isHealth = metrics.navigation.view.id === "health";
  const loading = metrics.result.isPending || metrics.result.isPlaceholderData;
  return (
    <MetricsLayout navigation={metrics.navigation}>
      {loading && (
        <div role="status" className="py-24 text-center text-sm text-muted-foreground">
          Loading metrics…
        </div>
      )}
      {/* Keep chart selections but hide stale totals while filters change. */}
      <div
        ref={isHealth ? metrics.reportRef : undefined}
        tabIndex={isHealth ? -1 : undefined}
        role={isHealth ? "region" : undefined}
        aria-label={isHealth ? "Health" : undefined}
        className="space-y-4"
        hidden={loading}
      >
        {!metrics.result.isPending && <MetricsResult {...metrics} />}
      </div>
    </MetricsLayout>
  );
}
