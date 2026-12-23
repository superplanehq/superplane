import { useEffect } from "react";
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

  // Reconcile saved filters after a local or remote deletion, only with a complete catalog.
  useEffect(() => {
    if (!enabled || !taskLabelIds.length || !taskLabels.isSuccess || taskLabels.isFetching) return;
    const available = new Set(taskLabels.data.map(({ id }) => id));
    for (const id of taskLabelIds) {
      if (!available.has(id)) removeFilter("taskLabelIds", id);
    }
  }, [enabled, taskLabelIds, taskLabels.isSuccess, taskLabels.isFetching, taskLabels.data, removeFilter]);

  return enabled ? { ...state, taskLabels } : state;
}
