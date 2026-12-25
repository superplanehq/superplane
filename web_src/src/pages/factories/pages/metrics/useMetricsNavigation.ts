import { useLayoutEffect, useRef } from "react";
import { useSearchParams } from "react-router";
import type { WorkOrderFilterOption } from "../../lib/workOrderFilterOptions";

export const defaultLiveView = { id: "spend", label: "Spend", tooltip: "See where the workspace spent money" } as const;

export const liveViews = [
  { id: "velocity", label: "Velocity", tooltip: "See what the workspace produced" },
  { id: "health", label: "Health", tooltip: "Find delays and failed runs" },
  defaultLiveView,
] as const;

type Dimension = "label" | "automation" | "owner";
export type Filter = { key: Dimension; title: string; options: WorkOrderFilterOption[]; selected: string[] };

export function useMetricsParams() {
  const [params, setParams] = useSearchParams();
  // A second filter or view change can arrive before the router commits the first.
  const pending = useRef(params);
  useLayoutEffect(() => {
    pending.current = params;
  }, [params]);

  function update(changes: Record<string, string[]>) {
    const next = new URLSearchParams(pending.current);
    for (const [key, values] of Object.entries(changes)) {
      next.delete(key);
      values.forEach((value) => next.append(key, value));
    }
    pending.current = next;
    setParams(next, { replace: true });
  }
  return { params, update };
}

export type Navigation = {
  asOf: string;
  report: { start: string; end: string };
  view: (typeof liveViews)[number];
  views: typeof liveViews;
  filters: Filter[];
  update: ReturnType<typeof useMetricsParams>["update"];
  maxDays: number;
};
