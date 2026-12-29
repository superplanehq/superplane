import { useEffect, useRef } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  factoriesDescribeFactoryHealth,
  factoriesDescribeFactoryMetricVelocity,
  factoriesDescribeFactorySpend,
  factoriesSyncFactoryVelocity,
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
import { isBrowserTransportError } from "@/hooks/useFactoryWebsocketErrors";
import { useTaskLabelsEnabled } from "@/hooks/useTaskLabelsEnabled";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { useFactoriesLayout } from "../../layout/factoriesLayoutContext";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { EmptyMetrics, MetricsLayout } from "./MetricsLayout";
import { offsetDay } from "./metricsReport";
import { HealthPanels } from "./HealthPanels";
import { SpendPanels } from "./SpendPanels";
import { VelocityPanels } from "./VelocityPanels";
import { defaultLiveView, liveViews, useMetricsParams, type Filter } from "./useMetricsNavigation";

const maxDays = 90;
const syncPollInterval = 2_000;
const maxSyncPolls = 60;
const backfillPollInterval = 60_000;
const retryPollInterval = 5 * 60_000;
const maxHistoryPolls = 120;
type MetricsReport =
  | ({ view: "health" } & FactoriesDescribeFactoryHealthResponse)
  | ({ view: "velocity" } & FactoriesDescribeFactoryMetricVelocityResponse)
  | ({ view: "spend" } & FactoriesDescribeFactorySpendResponse);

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

function needsInitialSync(report?: MetricsReport) {
  const activity = report?.view === "velocity" ? report.current?.prActivity : undefined;
  return !!activity?.githubPending && !activity.githubFailed;
}

// Only temporary errors allow a cached report to remain visible.
function canRetryRefresh(error: unknown) {
  if (isBrowserTransportError(error)) return true;
  if (!error || typeof error !== "object" || !("status" in error) || typeof error.status !== "number") return false;
  return error.status >= 500 || error.status === 408 || error.status === 429;
}

function useInitialVelocitySync(organizationId: string, factoryId: string, pending: boolean) {
  // One sync covers every date range and filter in this workspace.
  const requested = useRef(new Set<string>());
  const { mutate } = useMutation({
    retry: false,
    mutationFn: () =>
      factoriesSyncFactoryVelocity(
        withOrganizationHeader({ organizationId, path: { factoryId }, body: { initialOnly: true } }),
      ),
  });
  useEffect(() => {
    if (!pending || requested.current.has(factoryId)) return;
    requested.current.add(factoryId);
    mutate();
  }, [pending, factoryId, mutate]);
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
  const result = useQuery<MetricsReport>({
    queryKey: [...scope, query],
    enabled: Boolean(organizationId && factoryId),
    staleTime: 60_000,
    refetchInterval: ({ state }) => {
      if (state.data?.view !== "velocity" || state.dataUpdateCount + state.errorUpdateCount > maxHistoryPolls) {
        return false;
      }
      if (state.status === "error") return canRetryRefresh(state.error) ? retryPollInterval : false;
      const activity = state.data.current?.prActivity;
      if (activity?.githubFailed) return retryPollInterval;
      if (needsInitialSync(state.data) && state.dataUpdateCount <= maxSyncPolls) return syncPollInterval;
      if (activity?.githubBackfilling) return backfillPollInterval;
      return activity?.githubIncomplete ? retryPollInterval : false;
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
  const report = result.isError && (view.id !== "velocity" || !canRetryRefresh(result.error)) ? undefined : result.data;
  useInitialVelocitySync(organizationId, factoryId, !result.isPlaceholderData && needsInitialSync(report));

  const filters = [
    ...(labelsEnabled ? [metricsFilter("label", "Labels", labels, report?.labels)] : []),
    metricsFilter("automation", "Automations", automationIds, report?.automations),
    metricsFilter("owner", "People", ownerIds, report?.owners),
  ];
  const navigation = { view, views: liveViews, asOf, maxDays, filters, update, report: { start: from, end: to } };
  return { navigation, labelsEnabled, result, report, query };
}

function hasTaskOrRunActivity(period: FactoriesFactoryHealthPeriod | FactoriesFactoryMetricVelocityPeriod) {
  return Boolean(
    period.hasTaskActivity || period.totals?.finishedRuns || ("prActivity" in period && period.prActivity),
  );
}

function hasSpendActivity(period: FactoriesFactorySpendPeriod) {
  return Boolean(
    period.taskCount || period.automations?.length || Number(period.modelMicros) || Number(period.computeMicros),
  );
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
}: {
  report: MetricsReport;
  labelsEnabled: boolean;
  query: ReturnType<typeof useWorkspaceMetrics>["query"];
}) {
  if (!report.current) return null;
  if (report.view === "health") {
    return (
      <HealthPanels key={JSON.stringify(query)} current={report.current} previous={report.previous} query={query} />
    );
  }

  const automationComparisonIncomplete =
    query.automationIds.length > 0 && (report.current.runHistoryIncomplete || report.previous?.runHistoryIncomplete);
  if (report.view === "velocity") {
    return (
      <VelocityPanels
        current={report.current}
        previous={automationComparisonIncomplete ? undefined : report.previous}
        labelsEnabled={labelsEnabled}
      />
    );
  }
  return (
    <SpendPanels
      current={report.current}
      previous={automationComparisonIncomplete ? undefined : report.previous}
      labelsEnabled={labelsEnabled}
    />
  );
}

function MetricsResult({ result, report, labelsEnabled, query }: ReturnType<typeof useWorkspaceMetrics>) {
  if (!report?.current) {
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
  const currentIncomplete = report.current.runHistoryIncomplete;
  const showPreviousNotice =
    report.previous?.runHistoryIncomplete && (report.view !== "spend" || query.automationIds.length > 0);
  return (
    <>
      {result.isRefetchError && (
        <p role="alert" className="text-sm text-muted-foreground">
          SuperPlane could not refresh metrics. The last report is still visible.
        </p>
      )}
      {(currentIncomplete || showPreviousNotice) && <RunHistoryNotice currentIncomplete={currentIncomplete} />}
      {active ? <MetricsPanels report={report} labelsEnabled={labelsEnabled} query={query} /> : <EmptyMetrics />}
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
