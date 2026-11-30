import {
  factoriesConfigureFactoryConfigurationSource,
  factoriesDescribeFactoryConfigurationSource,
  factoriesDisableFactoryConfigurationSource,
  factoriesSyncFactoryConfigurationNow,
  type FactoriesFactory,
  type FactoriesFactoryConfigurationSource,
} from "@/api-client";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { getApiErrorReason } from "@/lib/errors";
import { useEffect } from "react";
import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { factoryQueryKeys } from "./useFactoryData";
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
  const failure =
    source.status === "failed" || source.latestAttempt?.outcome === "failed" ? source : current?.unresolvedFailure;
  const failureResolved =
    !source.enabled ||
    source.status === "successful" ||
    (source.successfulAt && source.successfulAt !== failure?.successfulAt);
  // Keep a failed attempt visible while a retry is queued or running.
  const confirmed: FactoryConfigurationSourceState = {
    ...source,
    ...(!failureResolved && failure ? { unresolvedFailure: failure } : {}),
  };
  client.setQueryData(factoryQueryKeys.configurationSource(organizationId, factoryId), confirmed);
  client.setQueryData<FactoriesFactory>(factoryQueryKeys.detail(organizationId, factoryId), (factory) =>
    factory ? { ...factory, configurationSource: confirmed } : factory,
  );
  client.setQueryData<FactoriesFactory[]>(factoryQueryKeys.list(organizationId), (factories) =>
    factories?.map((factory) => (factory.id === factoryId ? { ...factory, configurationSource: confirmed } : factory)),
  );
  return confirmed;
}

function refreshAppliedConfiguration(client: QueryClient, organizationId: string, factoryId: string) {
  void client.invalidateQueries({ queryKey: factoryQueryKeys.list(organizationId), exact: true });
  void client.invalidateQueries({ queryKey: factoryQueryKeys.detail(organizationId, factoryId) });
  void client.invalidateQueries({ queryKey: integrationKeys.workspace(organizationId, factoryId) });
  void client.invalidateQueries({ queryKey: ["canvases"] });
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
      if (!source) throw new Error("Could not load GitHub sync status.");
      const previous = client.getQueryData<FactoryConfigurationSourceState>(
        factoryQueryKeys.configurationSource(organizationId, factoryId),
      );
      if (signal.aborted || Number(previous?.generation ?? 0) > Number(source.generation ?? 0)) {
        return previous ?? source;
      }
      const confirmed = storeSource(client, organizationId, factoryId, source);
      if (source.successfulAt && source.successfulAt !== previous?.successfulAt) {
        refreshAppliedConfiguration(client, organizationId, factoryId);
      }
      return confirmed;
    },
    enabled: enabled && Boolean(organizationId && factoryId),
    refetchInterval: 5_000,
    retry: false,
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
    mutationFn: async (input: { repositoryId: number; branch: string; manifestPath: string; lineId?: string }) => {
      const response = await factoriesConfigureFactoryConfigurationSource(
        withOrganizationHeader({
          organizationId,
          path: { factoryId },
          body: { ...input, repositoryId: String(input.repositoryId) },
        }),
      );
      if (!response.data?.source) throw new Error("Could not save the GitHub sync source.");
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
      if (!response.data?.source) throw new Error("Could not start GitHub sync.");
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
      if (!response.data?.source) throw new Error("Could not disable GitHub sync.");
      return response.data.source;
    },
  });
}

export function useRefreshManagedConfigurationRejections(organizationId: string, factoryId: string) {
  const client = useQueryClient();
  useEffect(
    () =>
      client.getMutationCache().subscribe((event) => {
        if (event.type !== "updated" || event.action.type !== "error") return;
        if (getApiErrorReason(event.mutation.state.error) !== "WORKSPACE_CONFIGURATION_MANAGED") return;
        void client.invalidateQueries({ queryKey: factoryQueryKeys.configurationSource(organizationId, factoryId) });
        void client.invalidateQueries({ queryKey: factoryQueryKeys.detail(organizationId, factoryId), exact: true });
      }),
    [client, organizationId, factoryId],
  );
}
