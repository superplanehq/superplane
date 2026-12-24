import { useMemo } from "react";
import { useSearchParams } from "react-router";
import { buildAssigneeFilterOptions, type WorkOrderFilterOption } from "../../lib/workOrderFilterOptions";
import { offsetDay, reportForPeriod, sampleDays, type MetricsSnapshot } from "./metricsReport";

export const defaultLiveView = { id: "spend", label: "Spend", tooltip: "See where the workspace spent money" } as const;

export const liveViews = [
  { id: "velocity", label: "Velocity", tooltip: "See what the workspace produced" },
  { id: "health", label: "Health", tooltip: "Find delays and failed runs" },
  defaultLiveView,
] as const;

const views = [
  { id: "overview", label: "Overview", tooltip: "See results, costs, and issues together" },
  ...liveViews,
] as const;

export type MetricView = (typeof views)[number]["id"];
type Dimension = "label" | "automation" | "owner";
export type Filter = { key: Dimension; title: string; options: WorkOrderFilterOption[]; selected: string[] };

function namedOptions(names: string[]) {
  return [...new Set(names)].sort().map((value) => ({ value, label: value }));
}

function dateRange(params: URLSearchParams, asOf: string) {
  const start = params.get("from");
  const end = params.get("to");
  if (start && end && start >= offsetDay(asOf, 1 - sampleDays) && start <= end && end <= asOf) {
    const days = (Date.parse(end) - Date.parse(start)) / 86_400_000 + 1;
    if (Number.isInteger(days) && days > 0 && days <= sampleDays) return { days, end };
  }
  return { days: 30, end: asOf };
}

export function useMetricsParams() {
  const [params, setParams] = useSearchParams();
  function update(changes: Record<string, string[]>) {
    const next = new URLSearchParams(params);
    for (const [key, values] of Object.entries(changes)) {
      next.delete(key);
      values.forEach((value) => next.append(key, value));
    }
    setParams(next, { replace: true });
  }
  return { params, update };
}

export function useMetricsNavigation(snapshot: MetricsSnapshot, labelsEnabled: boolean) {
  const { params, update } = useMetricsParams();
  const view = views.find((item) => item.id === params.get("view")) ?? views[0];
  const { days, end } = dateRange(params, snapshot.asOf);
  const options = useMemo(
    () => ({
      label: labelsEnabled ? namedOptions(snapshot.tasks.flatMap((task) => task.labels)) : [],
      automation: namedOptions(snapshot.runs.map((run) => run.automation)),
      owner: snapshot.tasks.length
        ? buildAssigneeFilterOptions(
            [],
            snapshot.tasks.flatMap((task) => (task.owner ? [task.owner] : [])),
          )
        : [],
    }),
    [snapshot, labelsEnabled],
  );
  function selected(key: Dimension) {
    const values = params.getAll(key);
    return options[key].filter((option) => values.includes(option.value)).map((option) => option.value);
  }
  const scope = { labels: selected("label"), automations: selected("automation"), owners: selected("owner") };
  const filters: Filter[] = [
    { key: "label", title: "Labels", options: options.label, selected: scope.labels },
    { key: "automation", title: "Automations", options: options.automation, selected: scope.automations },
    { key: "owner", title: "People", options: options.owner, selected: scope.owners },
  ];
  const report = reportForPeriod(snapshot, days, scope, end);
  const previousEnd = offsetDay(report.start, -1);
  const previous =
    offsetDay(previousEnd, 1 - days) >= offsetDay(snapshot.asOf, 1 - sampleDays)
      ? reportForPeriod(snapshot, days, scope, previousEnd)
      : undefined;

  return { view, views, report, previous, asOf: snapshot.asOf, filters, update };
}

export type Navigation = {
  asOf: string;
  report: { start: string; end: string };
  view: (typeof views)[number];
  views: readonly (typeof views)[number][];
  filters: Filter[];
  update: ReturnType<typeof useMetricsParams>["update"];
  maxDays?: number;
};
