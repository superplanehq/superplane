import type { QueryClient } from "@tanstack/react-query";
import type { SubscriptionProvider } from "@/lib/subscriptionAssignment";
import type { CanvasesCanvas } from "@/api-client";

export function invalidateTaskModelQueries(queryClient: QueryClient, organizationId: string, factoryId: string) {
  return Promise.all([
    queryClient.invalidateQueries({ queryKey: ["factories", organizationId, factoryId, "line-runner-models"] }),
    queryClient.invalidateQueries({ queryKey: ["factories", organizationId, factoryId, "owner-eligibility"] }),
    queryClient.invalidateQueries({ queryKey: ["organizations", organizationId, "selectable-llm-models", factoryId] }),
  ]);
}

/** Refresh every model consumer after a workspace policy or source changes. */
export function invalidateWorkspaceModelQueries(queryClient: QueryClient, organizationId: string, factoryId: string) {
  return Promise.all([
    queryClient.invalidateQueries({ queryKey: ["factories", organizationId, factoryId, "llm-models"] }),
    invalidateTaskModelQueries(queryClient, organizationId, factoryId),
    queryClient.invalidateQueries({
      predicate: ({ queryKey }) =>
        queryKey[0] === "organizations" &&
        queryKey[1] === organizationId &&
        (queryKey[2] === "byok-models" || queryKey[2] === "hosted-llm-models") &&
        queryKey[4] === factoryId,
    }),
    queryClient.invalidateQueries({
      predicate: ({ queryKey, state }) =>
        queryKey[0] === "canvases" &&
        queryKey[1] === "detail" &&
        queryKey[2] === organizationId &&
        (state.data as CanvasesCanvas | undefined)?.metadata?.factoryId === factoryId,
    }),
  ]);
}

export function invalidateSubscriptionState(
  queryClient: QueryClient,
  organizationId: string,
  factoryId: string,
  provider?: SubscriptionProvider,
) {
  void invalidateWorkspaceModelQueries(queryClient, organizationId, factoryId);
  if (!provider || provider === "codex") {
    void queryClient.invalidateQueries({ queryKey: ["factory-codex-connection", organizationId] });
    void queryClient.invalidateQueries({ queryKey: ["factories", organizationId, factoryId, "codex-usage"] });
    void queryClient.invalidateQueries({ queryKey: ["me", organizationId] });
  }
  if (!provider || provider === "claude") {
    void queryClient.invalidateQueries({ queryKey: ["claude-connection", organizationId] });
    void queryClient.invalidateQueries({ queryKey: ["factories", organizationId, factoryId, "claude-usage"] });
  }
  if (!provider || provider === "cursor") {
    void queryClient.invalidateQueries({ queryKey: ["cursor-connection", organizationId] });
    void queryClient.invalidateQueries({ queryKey: ["factories", organizationId, factoryId, "cursor-usage"] });
  }
}

/** A member can use one Cursor catalog across the organization's workspaces. */
export function invalidateCursorModels(queryClient: QueryClient, organizationId: string) {
  return queryClient.invalidateQueries({
    predicate: ({ queryKey: [scope, organization, resource, query, provider] }) => {
      if (organization !== organizationId) return false;
      if (scope === "organizations") return resource === "selectable-llm-models";
      if (scope !== "factories") return false;
      return (
        query === "owner-eligibility" ||
        query === "cursor-usage" ||
        query === "line-runner-models" ||
        (query === "llm-models" && provider === "cursor")
      );
    },
  });
}
