import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  factoriesDeleteTaskLabel,
  factoriesListTaskLabels,
  factoriesUpdateWorkOrderLabels,
  type FactoriesTaskLabel,
} from "@/api-client";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { factoryQueryKeys, invalidateAfterTaskLabelDeletion } from "./useFactoryData";
import { applyWorkOrderToCaches } from "./workOrderListCache";

export function useTaskLabels(organizationId: string, factoryId: string, enabled = true) {
  return useQuery({
    queryKey: factoryQueryKeys.taskLabels(organizationId, factoryId),
    enabled: Boolean(enabled && organizationId && factoryId),
    staleTime: 60_000,
    queryFn: async ({ signal }) => {
      const labels: FactoriesTaskLabel[] = [];
      for (;;) {
        const response = await factoriesListTaskLabels(
          withOrganizationHeader({
            organizationId,
            path: { factoryId },
            query: { limit: 100, offset: labels.length },
            signal,
          }),
        );
        if (!response.data) throw new Error("Could not load labels.");
        const page = response.data.labels ?? [];
        labels.push(...page);
        if (!page.length || labels.length >= (response.data.totalCount ?? 0)) return labels;
      }
    },
  });
}

export type TaskLabelChange = { add: string[] } | { remove: string[] };

export function useUpdateTaskLabels(organizationId: string, factoryId: string, orderId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: async (body: TaskLabelChange) => {
      const response = await factoriesUpdateWorkOrderLabels(
        withOrganizationHeader({ organizationId, path: { factoryId, orderId }, body }),
      );
      if (!response.data?.order) throw new Error("Could not save labels.");
      return response.data.order;
    },
    onSuccess: (order) => {
      applyWorkOrderToCaches(client, organizationId, factoryId, orderId, order);
      void client.invalidateQueries({ queryKey: factoryQueryKeys.workOrderEvents(organizationId, factoryId, orderId) });
      void client.invalidateQueries({ queryKey: factoryQueryKeys.taskLabels(organizationId, factoryId) });
    },
  });
}

export function useDeleteTaskLabel(organizationId: string, factoryId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: async (labelId: string) => {
      await factoriesDeleteTaskLabel(withOrganizationHeader({ organizationId, path: { factoryId, labelId } }));
    },
    onSuccess: (_, labelId) => {
      client.setQueryData<FactoriesTaskLabel[]>(factoryQueryKeys.taskLabels(organizationId, factoryId), (labels) =>
        labels?.filter((label) => label.id !== labelId),
      );
      invalidateAfterTaskLabelDeletion(client, organizationId, factoryId);
    },
  });
}
