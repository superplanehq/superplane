import { useTaskModelCatalogContext, type TaskModelCatalogContext } from "./useTaskModelCatalogContext";
import { useQuery } from "@tanstack/react-query";

import {
  factoriesListFactoryLineRunnerModels,
  type FactoriesFactoryLlmModel,
  type FactoriesListFactoryLineRunnerModelsResponse,
} from "@/api-client";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";

export type FactoryLineRunnerModels = FactoriesListFactoryLineRunnerModelsResponse & {
  models: FactoriesFactoryLlmModel[];
};

export function factoryLineRunnerModelsQueryKey(
  organizationId: string,
  factoryId: string,
  lineName: string,
  context: TaskModelCatalogContext = {},
  implementHandoff = false,
) {
  return [
    "factories",
    organizationId,
    factoryId,
    "line-runner-models",
    lineName,
    context.orderId ?? "",
    context.ownerId ?? "",
    context.memberId ?? "",
    ...(implementHandoff ? ["implement"] : []),
  ] as const;
}

export function useFactoryLineRunnerModels(
  organizationId: string | undefined,
  factoryId: string | undefined,
  lineName: string | undefined,
  enabled = true,
  {
    orderId,
    initialOwnerIds,
    implementHandoff,
  }: { orderId?: string; initialOwnerIds?: string[]; implementHandoff?: boolean } = {},
) {
  const context = useTaskModelCatalogContext(organizationId, factoryId, orderId, initialOwnerIds);
  const org = organizationId ?? "";
  const factory = factoryId ?? "";
  const line = lineName?.trim() ?? "";

  return useQuery({
    queryKey: factoryLineRunnerModelsQueryKey(org, factory, line, context, implementHandoff),
    queryFn: async (): Promise<FactoryLineRunnerModels> => {
      const response = await factoriesListFactoryLineRunnerModels(
        withOrganizationHeader({
          organizationId: org,
          path: { factoryId: factory },
          query: { lineName: line, ...(orderId ? { orderId } : {}) },
          throwOnError: true as const,
        }),
      );
      return { ...response.data, models: response.data?.models ?? [] };
    },
    enabled: Boolean(org && factory && line && enabled),
    staleTime: 30 * 1000,
  });
}
