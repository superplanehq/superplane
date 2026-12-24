import {
  factoriesConfigureFactoryConfigurationSource,
  factoriesDescribeFactoryConfigurationSource,
  factoriesDisableFactoryConfigurationSource,
  factoriesSyncFactoryConfigurationNow,
  type FactoriesFactory,
  type FactoriesFactoryConfigurationSource,
} from "@/api-client";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { factoryQueryKeys } from "./useFactoryData";
import { factoryIntakesKey } from "./useFactoryIntakeData";
import { factoryPRFeedbackHandlersKey } from "./useFactoryPRFeedbackData";
import { integrationKeys } from "./useIntegrations";
import type { FactoryConfigurationSourceState } from "@/pages/factories/lib/factoryConfigurationSource";

function storeSource(
  client: QueryClient,
  organizationId: string,
  factoryId: string,
  source: FactoriesFactoryConfigurationSource,
) {
  const current = client.getQueryData<FactoryConfigurationSourceState>(
    factoryQueryKeys.configurationSource(organizationId, factoryId),
  );
  if (current && Number(current.generation ?? 0) > Number(source.generation ?? 0)) return current;
  const confirmed = preserveSyncFailure(source, current);
  client.setQueryData(factoryQueryKeys.configurationSource(organizationId, factoryId), confirmed);
  client.setQueryData<FactoriesFactory>(factoryQueryKeys.detail(organizationId, factoryId), (factory) =>
    factory ? { ...factory, configurationSource: confirmed } : factory,
  );
  client.setQueryData<FactoriesFactory[]>(factoryQueryKeys.list(organizationId), (factories) =>
    factories?.map((factory) => (factory.id === factoryId ? { ...factory, configurationSource: confirmed } : factory)),
  );
  if (source.successfulAt && source.successfulAt !== current?.successfulAt) {
    refreshAppliedConfiguration(client, organizationId, factoryId);
  }
  return confirmed;
}

function preserveSyncFailure(
  source: FactoriesFactoryConfigurationSource,
  current?: FactoryConfigurationSourceState,
): FactoryConfigurationSourceState {
  const failure =
    source.status === "failed" || source.latestAttempt?.outcome === "failed" ? source : current?.unresolvedFailure;
  const failureResolved =
    !source.enabled ||
    source.status === "successful" ||
    (source.successfulAt && source.successfulAt !== failure?.successfulAt);
  // Keep a failed attempt visible while a retry is queued or running.
  return {
    ...source,
    ...(!failureResolved && failure ? { unresolvedFailure: failure } : {}),
  };
}

function refreshAppliedConfiguration(client: QueryClient, organizationId: string, factoryId: string) {
  void client
    .invalidateQueries({ queryKey: factoryQueryKeys.detail(organizationId, factoryId), exact: true })
    .then(() => {
      const factory = client.getQueryData<FactoriesFactory>(factoryQueryKeys.detail(organizationId, factoryId));
      if (!factory) return;
      client.setQueryData<FactoriesFactory[]>(factoryQueryKeys.list(organizationId), (factories) =>
        factories?.map((current) => (current.id === factoryId ? { ...current, ...factory } : current)),
      );
    });
  void client.invalidateQueries({ queryKey: factoryQueryKeys.apps(organizationId, factoryId) });
  void client.invalidateQueries({ queryKey: factoryIntakesKey(organizationId, factoryId), exact: true });
  void client.invalidateQueries({ queryKey: factoryPRFeedbackHandlersKey(organizationId, factoryId), exact: true });
  void client.invalidateQueries({ queryKey: integrationKeys.workspace(organizationId, factoryId) });
  void client.invalidateQueries({ queryKey: ["automation-source", organizationId, factoryId] });
  const apps = client.getQueryData<{ id?: string }[]>(factoryQueryKeys.apps(organizationId, factoryId)) ?? [];
  const canvasIds = new Set(apps.flatMap((app) => (app.id ? [app.id] : [])));
  void client.invalidateQueries({
    predicate: (query) =>
      query.queryKey[0] === "canvases" &&
      query.queryKey.some((part) => typeof part === "string" && canvasIds.has(part)),
  });
}

export function useFactoryConfigurationSource(organizationId: string, factoryId: string, enabled = true) {
  const client = useQueryClient();
  return useQuery({
    queryKey: factoryQueryKeys.configurationSource(organizationId, factoryId),
    queryFn: async ({ signal }): Promise<FactoryConfigurationSourceState> => {
      const response = await factoriesDescribeFactoryConfigurationSource(
        withOrganizationHeader({ organizationId, path: { factoryId }, signal }),
      );
      const source = response.data?.source;
      if (!source) throw new Error("Could not load configuration sync status.");
      const previous = client.getQueryData<FactoryConfigurationSourceState>(
        factoryQueryKeys.configurationSource(organizationId, factoryId),
      );
      if (signal.aborted || Number(previous?.generation ?? 0) > Number(source.generation ?? 0)) {
        return previous ?? source;
      }
      return storeSource(client, organizationId, factoryId, source);
    },
    enabled: enabled && Boolean(organizationId && factoryId),
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    retry: 1,
  });
}

function useSourceMutationOptions(organizationId: string, factoryId: string) {
  const client = useQueryClient();
  return {
    // Cancel old reads without changing the last confirmed state.
    onMutate: () => client.cancelQueries({ queryKey: factoryQueryKeys.configurationSource(organizationId, factoryId) }),
    onSuccess: async (source: FactoriesFactoryConfigurationSource) => {
      await client.cancelQueries({ queryKey: factoryQueryKeys.configurationSource(organizationId, factoryId) });
      storeSource(client, organizationId, factoryId, source);
      // The worker can commit another update before the mutation response arrives.
      void client.invalidateQueries({ queryKey: factoryQueryKeys.configurationSource(organizationId, factoryId) });
    },
    onError: () => {
      void client.invalidateQueries({ queryKey: factoryQueryKeys.configurationSource(organizationId, factoryId) });
      void client.invalidateQueries({ queryKey: factoryQueryKeys.detail(organizationId, factoryId), exact: true });
    },
  };
}

export function useConfigureFactoryConfigurationSource(organizationId: string, factoryId: string) {
  const options = useSourceMutationOptions(organizationId, factoryId);
  return useMutation({
    ...options,
    mutationFn: async (input: {
      repositoryId: number;
      provider?: string;
      repository?: string;
      branch: string;
      manifestPath: string;
      lineId?: string;
    }) => {
      const response = await factoriesConfigureFactoryConfigurationSource(
        withOrganizationHeader({
          organizationId,
          path: { factoryId },
          body: { ...input, repositoryId: String(input.repositoryId) },
        }),
      );
      if (!response.data?.source) throw new Error("Could not save the configuration sync source.");
      return response.data.source;
    },
  });
}

export function useSyncFactoryConfigurationNow(organizationId: string, factoryId: string) {
  const options = useSourceMutationOptions(organizationId, factoryId);
  return useMutation({
    ...options,
    mutationFn: async () => {
      const response = await factoriesSyncFactoryConfigurationNow(
        withOrganizationHeader({ organizationId, path: { factoryId } }),
      );
      if (!response.data?.source) throw new Error("Could not start configuration sync.");
      return response.data.source;
    },
  });
}

export function useDisableFactoryConfigurationSource(organizationId: string, factoryId: string) {
  const options = useSourceMutationOptions(organizationId, factoryId);
  return useMutation({
    ...options,
    mutationFn: async () => {
      const response = await factoriesDisableFactoryConfigurationSource(
        withOrganizationHeader({ organizationId, path: { factoryId } }),
      );
      if (!response.data?.source) throw new Error("Could not disable configuration sync.");
      return response.data.source;
    },
  });
}
