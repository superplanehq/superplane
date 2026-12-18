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
  if (provider !== "claude") {
    void queryClient.invalidateQueries({ queryKey: ["factory-codex-connection", organizationId] });
    void queryClient.invalidateQueries({ queryKey: ["factories", organizationId, factoryId, "codex-usage"] });
    void queryClient.invalidateQueries({ queryKey: ["me", organizationId] });
  }
  if (provider !== "codex") {
    void queryClient.invalidateQueries({ queryKey: ["claude-connection", organizationId] });
    void queryClient.invalidateQueries({ queryKey: ["factories", organizationId, factoryId, "claude-usage"] });
  }
}
