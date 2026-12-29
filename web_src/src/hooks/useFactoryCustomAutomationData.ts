import { integrationKeys } from "./useIntegrations";
import {
  factoriesCreateFactoryCustomAutomation,
  factoriesDescribeFactoryCustomAutomation,
  factoriesRunFactoryCustomAutomation,
  factoriesUpdateFactoryCustomAutomation,
  type FactoriesFactoryCustomAutomation,
  type FactoriesFactoryCustomAutomationSettings,
} from "@/api-client";
import { getApiErrorReason } from "@/lib/errors";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { useMutation, useQueries, useQuery, useQueryClient } from "@tanstack/react-query";

import { factoryAppsKey, factoryQueryKeys } from "./useFactoryData";
import type { CustomAutomationColumn } from "@/pages/factories/lib/customAutomation";

export const factoryCustomAutomationKey = (organizationId: string, factoryId: string, automationId: string) =>
  ["factories", organizationId, factoryId, "custom-automations", automationId] as const;

async function fetchFactoryCustomAutomation(
  organizationId: string,
  factoryId: string,
  automationId: string,
): Promise<FactoriesFactoryCustomAutomation> {
  const response = await factoriesDescribeFactoryCustomAutomation(
    withOrganizationHeader({
      organizationId,
      path: { factoryId, automationId },
    }),
  );
  if (!response.data?.customAutomation) {
    throw new Error("Automation settings are unavailable.");
  }
  return response.data.customAutomation;
}

function factoryCustomAutomationOptions(organizationId: string, factoryId: string, automationId: string) {
  return {
    queryKey: factoryCustomAutomationKey(organizationId, factoryId, automationId),
    queryFn: () => fetchFactoryCustomAutomation(organizationId, factoryId, automationId),
    enabled: Boolean(organizationId && factoryId && automationId),
    retry: (failures: number, error: unknown) =>
      failures < 1 && getApiErrorReason(error) !== "UNSUPPORTED_AUTOMATION_GRAPH",
  };
}

export function useFactoryCustomAutomation(
  organizationId: string,
  factoryId: string,
  automationId: string | undefined,
) {
  return useQuery({
    ...factoryCustomAutomationOptions(organizationId, factoryId, automationId ?? ""),
    refetchOnMount: "always",
  });
}

function cachedFactoryCustomAutomationOptions(organizationId: string, factoryId: string, automationId: string) {
  return { ...factoryCustomAutomationOptions(organizationId, factoryId, automationId), staleTime: 30_000 };
}

export function useCachedFactoryCustomAutomation(organizationId: string, factoryId: string, automationId: string) {
  return useQuery(cachedFactoryCustomAutomationOptions(organizationId, factoryId, automationId));
}

export function useFactoryCustomAutomations(
  organizationId: string,
  factoryId: string,
  automationIds: readonly string[],
) {
  const queries = useQueries({
    queries: automationIds.map((automationId) =>
      cachedFactoryCustomAutomationOptions(organizationId, factoryId, automationId),
    ),
  });

  return automationIds.flatMap((automationId, index) => {
    const automation = queries[index]?.data;
    return automation ? [{ automationId, automation }] : [];
  });
}

type CustomAutomationInput = {
  name: string;
  columnKey?: CustomAutomationColumn;
  settings: FactoriesFactoryCustomAutomationSettings;
};

export function useCreateFactoryCustomAutomation(organizationId: string, factoryId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (input: CustomAutomationInput) => {
      const response = await factoriesCreateFactoryCustomAutomation(
        withOrganizationHeader({
          organizationId,
          path: { factoryId },
          body: input,
        }),
      );
      if (!response.data?.customAutomation) {
        throw new Error("SuperPlane could not create the automation.");
      }
      return response.data.customAutomation;
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: factoryAppsKey(organizationId, factoryId) });
      void queryClient.invalidateQueries({ queryKey: integrationKeys.workspace(organizationId, factoryId) });
    },
  });
}

export function useUpdateFactoryCustomAutomation(organizationId: string, factoryId: string, automationId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (input: CustomAutomationInput & { expectedLiveVersionId?: string }) => {
      const response = await factoriesUpdateFactoryCustomAutomation(
        withOrganizationHeader({
          organizationId,
          path: { factoryId, automationId },
          body: input,
        }),
      );
      if (!response.data?.customAutomation) {
        throw new Error("SuperPlane could not update the automation.");
      }
      return response.data.customAutomation;
    },
    onSuccess: (automation) => {
      queryClient.setQueryData(factoryCustomAutomationKey(organizationId, factoryId, automationId), automation);
      void queryClient.invalidateQueries({ queryKey: factoryAppsKey(organizationId, factoryId) });
      void queryClient.invalidateQueries({ queryKey: integrationKeys.workspace(organizationId, factoryId) });
    },
  });
}

type AutomationStart = { automationId: string } & (
  | { workOrderId: string; reviewRunId?: never }
  | { reviewRunId: string; workOrderId?: never }
);

export function useRunFactoryCustomAutomation(organizationId: string, factoryId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ automationId, workOrderId, reviewRunId }: AutomationStart) => {
      const response = await factoriesRunFactoryCustomAutomation(
        withOrganizationHeader({
          organizationId,
          path: { factoryId, automationId },
          body: reviewRunId ? { reviewRunId } : workOrderId ? { workOrderId } : {},
        }),
      );
      if (!response.data?.runId && !response.data?.queueItemId) {
        throw new Error("SuperPlane could not start the automation.");
      }
      return response.data;
    },
    onSuccess: (_data, variables) => {
      void queryClient.invalidateQueries({ queryKey: ["canvases", "runs"] });
      if (variables.workOrderId) {
        void queryClient.invalidateQueries({
          queryKey: factoryQueryKeys.workOrderDetail(organizationId, factoryId, variables.workOrderId),
        });
      }
      void queryClient.invalidateQueries({ queryKey: factoryQueryKeys.workOrders(organizationId, factoryId) });
      void queryClient.invalidateQueries({
        queryKey: factoryQueryKeys.workOrdersPagePrefix(organizationId, factoryId),
      });
    },
  });
}
