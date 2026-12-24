import { useEffect } from "react";
import { factoriesListTaskLabels } from "@/api-client";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { useWorkOrderListState, type WorkOrderListState } from "@/pages/factories/lib/useWorkOrderListState";
import { useTaskLabels } from "./useTaskLabels";
import { useTaskLabelsEnabled } from "./useTaskLabelsEnabled";

export function useWorkspaceWorkOrderListState(organizationId: string, factoryId: string): WorkOrderListState {
  const enabled = useTaskLabelsEnabled(organizationId);
  const state = useWorkOrderListState(factoryId, enabled);
  const { taskLabelIds } = state.filters;
  const needsCatalog = state.filterMenuOpen || taskLabelIds.length > 0;
  const taskLabels = useTaskLabels(organizationId, factoryId, enabled && needsCatalog);
  const { removeFilter } = state;
  const { data: catalog, isSuccess, fetchStatus } = taskLabels;

  // A label can move to an earlier page during pagination. Confirm absence by ID.
  useEffect(() => {
    if (!enabled || !isSuccess || fetchStatus !== "idle" || !taskLabelIds.length) return;
    const available = new Set(catalog.map(({ id }) => id));
    const missingIds = taskLabelIds.filter((id) => !available.has(id));
    if (!missingIds.length) return;

    const controller = new AbortController();
    const { signal } = controller;
    void Promise.all(
      missingIds.map(async (labelId) => {
        const response = await factoriesListTaskLabels(
          withOrganizationHeader({ organizationId, path: { factoryId }, query: { labelId }, signal }),
        ).catch(() => undefined);
        return response?.data && !response.data.labels?.length ? labelId : undefined;
      }),
    ).then((deletedIds) => {
      if (signal.aborted) return;
      for (const id of deletedIds) {
        if (id !== undefined) removeFilter("taskLabelIds", id);
      }
    });
    return () => controller.abort();
  }, [enabled, isSuccess, fetchStatus, catalog, taskLabelIds, organizationId, factoryId, removeFilter]);

  return enabled ? { ...state, taskLabels } : state;
}
