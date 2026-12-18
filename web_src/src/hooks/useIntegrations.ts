import { isCancelledError, useQuery, useMutation, useQueryClient, type QueryClient } from "@tanstack/react-query";
import {
  integrationsListIntegrations,
  organizationsListIntegrations,
  organizationsDescribeIntegration,
  organizationsListIntegrationResources,
  organizationsCreateIntegration,
  organizationsUpdateIntegration,
  organizationsDeleteIntegration,
  organizationsNextIntegrationSetupStep,
  organizationsPreviousIntegrationSetupStep,
  organizationsUpdateIntegrationSecret,
  organizationsUpdateIntegrationProperty,
  organizationsUpdateIntegrationCapabilities,
  organizationsRetryIntegrationWebhook,
} from "@/api-client/sdk.gen";
import type {
  IntegrationCapabilityState,
  IntegrationsIntegrationDefinition,
  OrganizationsIntegration,
} from "@/api-client/types.gen";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { getIntegrationTypeDisplayName } from "@/lib/integrationDisplayName";
import { useOrganizationId } from "@/hooks/useOrganizationId";

export const integrationKeys = {
  all: ["integrations"] as const,
  available: (organizationId?: string) => [...integrationKeys.all, "available", organizationId ?? ""] as const,
  connected: (organizationId: string) => [...integrationKeys.all, "connected", organizationId] as const,
  workspaces: (organizationId: string) => [...integrationKeys.connected(organizationId), "workspace"] as const,
  workspace: (organizationId: string, factoryId: string) =>
    [...integrationKeys.workspaces(organizationId), factoryId] as const,
  integration: (organizationId: string, integrationId: string) =>
    [...integrationKeys.connected(organizationId), integrationId] as const,
  resources: (
    organizationId: string,
    integrationId: string,
    resourceType: string,
    parameters?: Record<string, string>,
  ) =>
    [
      ...integrationKeys.integration(organizationId, integrationId),
      "resources",
      resourceType,
      Object.entries(parameters ?? {})
        .map(([k, v]) => `${k}=${v}`)
        .join("&"),
    ] as const,
};

// Hook to fetch available integrations (catalog).
// Normalizes each integration's label (e.g. "github" -> "GitHub") so consumers get correct display names.
export const useAvailableIntegrations = (options?: { enabled?: boolean; organizationId?: string }) => {
  const organizationIdFromRoute = useOrganizationId();
  const organizationId = options?.organizationId ?? organizationIdFromRoute ?? undefined;
  const query = useQuery({
    queryKey: integrationKeys.available(organizationId),
    queryFn: async () => {
      const response = await integrationsListIntegrations(withOrganizationHeader({ organizationId }));
      const list: IntegrationsIntegrationDefinition[] = response.data?.integrations || [];
      return {
        integrations: list.map((integration: IntegrationsIntegrationDefinition) => {
          // Support both camelCase and PascalCase (API may send either)
          const rawLabel = integration.label;
          const rawName = integration.name;
          const displayLabel = getIntegrationTypeDisplayName(rawLabel, rawName) || rawLabel || rawName || "";
          return { ...integration, label: displayLabel } as IntegrationsIntegrationDefinition;
        }),
        githubAppConfigured: response.data?.githubAppConfigured === true,
      };
    },
    staleTime: 5 * 60 * 1000, // 5 minutes
    gcTime: 10 * 60 * 1000, // 10 minutes
    enabled: options?.enabled ?? true,
  });

  return {
    ...query,
    data: query.data?.integrations,
    githubAppConfigured: query.data?.githubAppConfigured === true,
  };
};

// Fetch organization connections, optionally scoped to workspace usage.
export const useConnectedIntegrations = (
  organizationId: string,
  options?: { enabled?: boolean; factoryId?: string },
) => {
  return useQuery({
    queryKey:
      options?.factoryId === undefined
        ? integrationKeys.connected(organizationId)
        : integrationKeys.workspace(organizationId, options.factoryId),
    queryFn: async () => {
      const response = await organizationsListIntegrations(
        withOrganizationHeader({
          organizationId,
          path: { id: organizationId },
          query: { factoryId: options?.factoryId },
        }),
      );
      return response.data?.integrations || [];
    },
    staleTime: 2 * 60 * 1000, // 2 minutes
    gcTime: 5 * 60 * 1000, // 5 minutes
    enabled:
      !!organizationId && (options?.factoryId === undefined || !!options.factoryId) && (options?.enabled ?? true),
  });
};

export class EmptyIntegrationDescribeError extends Error {
  constructor() {
    super("The integration description is empty.");
  }
}

export async function fetchIntegration(organizationId: string, integrationId: string, signal: AbortSignal) {
  const response = await organizationsDescribeIntegration(
    withOrganizationHeader({
      organizationId,
      path: { id: organizationId, integrationId },
      signal,
      throwOnError: true,
    }),
  );
  const integration = response.data?.integration;
  if (!integration) throw new EmptyIntegrationDescribeError();
  return integration;
}

export async function fetchRecoveryDescribe(
  queryClient: QueryClient,
  organizationId: string,
  integrationId: string,
  isActive?: { current: boolean },
) {
  const queryKey = integrationKeys.integration(organizationId, integrationId);
  const isInactive = () => isActive?.current === false;
  // Recovery must read again after any describe that started before the conflict.
  await queryClient.cancelQueries({ queryKey, exact: true });
  if (isInactive()) return;

  let request = queryClient.fetchQuery({
    queryKey,
    staleTime: 0,
    retry: false,
    networkMode: "always",
    queryFn: ({ signal }) => fetchIntegration(organizationId, integrationId, signal),
  });
  const cache = queryClient.getQueryCache();
  const findQuery = () => cache.find<OrganizationsIntegration>({ queryKey, exact: true });
  let activePromise = findQuery()?.promise;
  while (!isInactive()) {
    const query = findQuery();
    let unsubscribe: (() => void) | undefined;
    try {
      const paused = new Promise<never>((_, reject) => {
        const rejectIfPaused = () => {
          if (query?.state.fetchStatus === "paused") reject(new Error("Integration describe is paused"));
        };
        unsubscribe = cache.subscribe((event) => {
          if (event.type === "updated" && event.query === query) rejectIfPaused();
        });
        rejectIfPaused();
      });
      return await Promise.race([request, paused]);
    } catch (error) {
      if (!isCancelledError(error)) throw error;
      // An invalidation can replace this request with a later describe of the same integration.
      const replacement = findQuery()?.promise;
      if (!replacement || replacement === activePromise) throw error;
      activePromise = request = replacement;
    } finally {
      unsubscribe?.();
    }
  }
}

export const useIntegration = (
  organizationId: string,
  integrationId: string,
  refetchOnMountIf?: (integration: OrganizationsIntegration) => boolean,
) => {
  return useQuery({
    queryKey: integrationKeys.integration(organizationId, integrationId),
    queryFn: ({ signal }) => fetchIntegration(organizationId, integrationId, signal),
    staleTime: 2 * 60 * 1000, // 2 minutes
    refetchOnMount: refetchOnMountIf
      ? ({ state }) => (state.data && refetchOnMountIf(state.data) ? "always" : true)
      : undefined,
    gcTime: 5 * 60 * 1000, // 5 minutes
    enabled: !!organizationId && !!integrationId,
  });
};

export function useRetryIntegrationWebhook(organizationId: string, integrationId: string, webhookId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () =>
      organizationsRetryIntegrationWebhook(
        withOrganizationHeader({
          organizationId,
          path: { id: organizationId, integrationId, webhookId },
          body: {},
          throwOnError: true,
        }),
      ),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: integrationKeys.connected(organizationId) }),
  });
}

export function useRetryIntegrationWebhooks(organizationId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (webhooks: { integrationId: string; webhookId: string }[]) => {
      const results = await Promise.allSettled(
        webhooks.map(({ integrationId, webhookId }) =>
          organizationsRetryIntegrationWebhook(
            withOrganizationHeader({
              organizationId,
              path: { id: organizationId, integrationId, webhookId },
              body: {},
              throwOnError: true,
            }),
          ),
        ),
      );
      const failure = results.find((result) => result.status === "rejected");
      if (failure) throw failure.reason;
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey: integrationKeys.connected(organizationId) }),
  });
}

/**
 * Reads the default branch a repository reports. Missing inputs and an empty
 * resource list return "". A failed request rejects so the caller can keep a
 * saved branch.
 */
export async function resolveRepositoryDefaultBranch(
  organizationId: string,
  integrationId: string,
  repository: string,
): Promise<string> {
  if (!organizationId || !integrationId || !repository) {
    return "";
  }

  const response = await organizationsListIntegrationResources(
    withOrganizationHeader({
      organizationId,
      path: { id: organizationId, integrationId },
      query: { type: "default_branch", repository },
    }),
  );
  return response.data?.resources?.[0]?.name?.trim() ?? "";
}

export const integrationResourcesQueryOptions = (
  organizationId: string,
  integrationId: string,
  resourceType: string,
  parameters?: Record<string, string>,
  options?: { enabled?: boolean },
) => {
  return {
    queryKey: integrationKeys.resources(organizationId, integrationId, resourceType, parameters),
    queryFn: async () => {
      const query: Record<string, string> = {
        type: resourceType,
      };

      for (const [k, v] of Object.entries(parameters ?? {})) {
        query[k] = v;
      }

      const response = await organizationsListIntegrationResources(
        withOrganizationHeader({
          organizationId,
          path: { id: organizationId, integrationId },
          query,
          throwOnError: true,
        }),
      );
      return response.data?.resources || [];
    },
    staleTime: 2 * 60 * 1000, // 2 minutes
    gcTime: 5 * 60 * 1000, // 5 minutes
    enabled: Boolean(organizationId && integrationId && resourceType) && (options?.enabled ?? true),
  };
};

export const useIntegrationResources = (
  organizationId: string,
  integrationId: string,
  resourceType: string,
  parameters?: Record<string, string>,
  options?: { enabled?: boolean },
) => useQuery(integrationResourcesQueryOptions(organizationId, integrationId, resourceType, parameters, options));

export type IntegrationSource = "integrations_page" | "node_configuration" | "install_wizard";

// Hook to create an integration
export const useCreateIntegration = (organizationId: string, _source: IntegrationSource) => {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (data: {
      integrationName: string;
      name: string;
      configuration?: Record<string, unknown>;
      capabilities?: string[];
    }) => {
      return await organizationsCreateIntegration(
        withOrganizationHeader({
          organizationId,
          path: { id: organizationId },
          body: {
            integrationName: data.integrationName,
            name: data.name,
            configuration: data.configuration,
            capabilities: data.capabilities,
          },
        }),
      );
    },
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: integrationKeys.connected(organizationId),
      });
    },
  });
};

async function publishSetupStep(
  queryClient: QueryClient,
  organizationId: string,
  integration: OrganizationsIntegration | undefined,
) {
  const integrationId = integration?.metadata?.id;
  if (integrationId) {
    const queryKey = integrationKeys.integration(organizationId, integrationId);
    await queryClient.cancelQueries({ queryKey, exact: true });
    queryClient.setQueryData(queryKey, integration);
  }

  void queryClient.invalidateQueries({ queryKey: integrationKeys.connected(organizationId) });
}

export const useNextIntegrationSetupStep = (organizationId: string) => {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (data: {
      integrationId: string;
      expectedStepRevision: string;
      inputs?: Record<string, unknown>;
      capabilities?: string[];
    }) => {
      return await organizationsNextIntegrationSetupStep(
        withOrganizationHeader({
          organizationId,
          path: { id: organizationId, integrationId: data.integrationId },
          body: {
            expectedStepRevision: data.expectedStepRevision,
            inputs: data.inputs,
            capabilities: data.capabilities,
          },
          throwOnError: true,
        }),
      );
    },
    onSuccess: (response) => publishSetupStep(queryClient, organizationId, response.data?.integration),
  });
};

export const usePreviousIntegrationSetupStep = (organizationId: string) => {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (data: { integrationId: string }) => {
      return await organizationsPreviousIntegrationSetupStep(
        withOrganizationHeader({
          organizationId,
          path: { id: organizationId, integrationId: data.integrationId },
          body: {},
        }),
      );
    },
    onSuccess: (response) => publishSetupStep(queryClient, organizationId, response.data?.integration),
  });
};

export const useUpdateIntegration = (organizationId: string, integrationId: string) => {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (data: { name?: string; configuration?: Record<string, unknown> }) => {
      return await organizationsUpdateIntegration(
        withOrganizationHeader({
          organizationId,
          path: { id: organizationId, integrationId },
          body: {
            name: data.name,
            configuration: data.configuration,
          },
        }),
      );
    },
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: integrationKeys.connected(organizationId),
      });
      queryClient.invalidateQueries({
        queryKey: integrationKeys.integration(organizationId, integrationId),
      });
    },
  });
};

export const useUpdateIntegrationCapabilities = (organizationId: string, integrationId: string) => {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (capabilities: IntegrationCapabilityState[]) => {
      return await organizationsUpdateIntegrationCapabilities(
        withOrganizationHeader({
          organizationId,
          path: { id: organizationId, integrationId },
          body: { capabilities },
        }),
      );
    },
    onSuccess: (response) => {
      queryClient.invalidateQueries({
        queryKey: integrationKeys.connected(organizationId),
      });
      const integration = response.data?.integration;
      if (integration) {
        queryClient.setQueryData(integrationKeys.integration(organizationId, integrationId), integration);
        return;
      }

      queryClient.invalidateQueries({
        queryKey: integrationKeys.integration(organizationId, integrationId),
      });
    },
  });
};

function applyIntegrationDescribeCache(
  queryClient: ReturnType<typeof useQueryClient>,
  organizationId: string,
  integrationId: string,
  integration: OrganizationsIntegration | null,
) {
  queryClient.invalidateQueries({
    queryKey: integrationKeys.connected(organizationId),
  });
  if (integration?.metadata?.id) {
    queryClient.setQueryData(integrationKeys.integration(organizationId, integration.metadata.id), integration);
    return;
  }

  queryClient.invalidateQueries({
    queryKey: integrationKeys.integration(organizationId, integrationId),
  });
}

export const useUpdateIntegrationProperty = (organizationId: string, integrationId: string) => {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (body: { propertyName: string; value: string }) => {
      const response = await organizationsUpdateIntegrationProperty(
        withOrganizationHeader({
          organizationId,
          path: { id: organizationId, integrationId },
          body: { propertyName: body.propertyName, value: body.value },
        }),
      );
      return response.data?.integration ?? null;
    },
    onSuccess: (integration) => {
      applyIntegrationDescribeCache(queryClient, organizationId, integrationId, integration);
    },
  });
};

export const useUpdateIntegrationSecret = (organizationId: string, integrationId: string) => {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (body: { secretName: string; value: string }) => {
      const response = await organizationsUpdateIntegrationSecret(
        withOrganizationHeader({
          organizationId,
          path: { id: organizationId, integrationId },
          body: { secretName: body.secretName, value: body.value },
        }),
      );
      return response.data?.integration ?? null;
    },
    onSuccess: (integration) => {
      applyIntegrationDescribeCache(queryClient, organizationId, integrationId, integration);
    },
  });
};

export const useIntegrationMutations = (organizationId: string, integrationId: string) => {
  const deleteMutation = useDeleteIntegration(organizationId, integrationId);
  const updateCapabilitiesMutation = useUpdateIntegrationCapabilities(organizationId, integrationId);
  const updatePropertyMutation = useUpdateIntegrationProperty(organizationId, integrationId);
  const updateSecretMutation = useUpdateIntegrationSecret(organizationId, integrationId);

  return {
    deleteMutation,
    updateCapabilitiesMutation,
    updatePropertyMutation,
    updateSecretMutation,
    settingsMutationBusy: updatePropertyMutation.isPending || updateSecretMutation.isPending,
  };
};

// Hook to delete an integration
export const useDeleteIntegration = (organizationId: string, integrationId: string) => {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (data: { integrationName: string }) => {
      await organizationsDeleteIntegration(
        withOrganizationHeader({
          organizationId,
          path: { id: organizationId, integrationId },
        }),
      );
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: integrationKeys.connected(organizationId),
      });
      queryClient.removeQueries({
        queryKey: integrationKeys.integration(organizationId, integrationId),
      });
    },
  });
};
