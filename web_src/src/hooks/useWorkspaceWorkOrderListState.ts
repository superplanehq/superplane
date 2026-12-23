import { useWorkOrderListState, type WorkOrderListState } from "@/pages/factories/lib/useWorkOrderListState";
import { useTaskLabels } from "./useTaskLabels";
import { useTaskLabelsEnabled } from "./useTaskLabelsEnabled";

export function useWorkspaceWorkOrderListState(organizationId: string, factoryId: string): WorkOrderListState {
  const enabled = useTaskLabelsEnabled(organizationId);
  const state = useWorkOrderListState(factoryId, enabled);
  const needsCatalog = state.filterMenuOpen || state.filters.taskLabelIds.length > 0;
  const taskLabels = useTaskLabels(organizationId, factoryId, enabled && needsCatalog);
  return enabled ? { ...state, taskLabels } : state;
}
