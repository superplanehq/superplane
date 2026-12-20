import { useQuery } from "@tanstack/react-query";

import { factoriesListWorkspaceModelSources, type FactoriesWorkspaceModelSources } from "@/api-client";
import { usePermissions } from "@/contexts/usePermissions";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { AGENT_PROVIDER_IDS, type AgentProviderId, type OnboardingAgentPlan } from "./onboardingAgentReadiness";

// The integration types for Anthropic and custom providers predate the source IDs.
const providerSources: Record<AgentProviderId, string> = {
  claude: "anthropic",
  openai: "openai",
  openrouter: "openrouter",
  customLlm: "custom",
};

export function modelSourceId(plan: OnboardingAgentPlan) {
  if (plan.integrationName) return providerSources[plan.integrationName];
  if (plan.credentialsSource === "subscription") {
    return plan.component === "runnerCodex" ? "subscription" : "claude-subscription";
  }
  return "hosted";
}

export function onboardingModelOptions(sources: FactoriesWorkspaceModelSources) {
  const ready = new Set(sources.ready?.map((source) => source.id));
  const offered = new Set([...ready, ...(sources.connectable ?? []).map((source) => source.id)]);
  const unavailable = new Set(sources.unavailable?.map((source) => source.id));
  return {
    hosted: ready.has("hosted"),
    providers: AGENT_PROVIDER_IDS.filter(
      (id) => offered.has(providerSources[id]) || unavailable.has(providerSources[id]),
    ),
    readyProviders: AGENT_PROVIDER_IDS.filter((id) => ready.has(providerSources[id])),
    unavailableProviders: AGENT_PROVIDER_IDS.filter(
      (id) => unavailable.has(providerSources[id]) && !ready.has(providerSources[id]),
    ),
    codex: offered.has("subscription") ? { ready: ready.has("subscription") } : undefined,
    claude: offered.has("claude-subscription") ? { ready: ready.has("claude-subscription") } : undefined,
  };
}

export type OnboardingModelOptions = ReturnType<typeof onboardingModelOptions>;

export function useOnboardingModelSources(organizationId: string) {
  const { currentUserId } = usePermissions();
  const query = useQuery({
    queryKey: ["organizations", organizationId, "workspace-model-sources", currentUserId],
    enabled: Boolean(organizationId),
    queryFn: async ({ signal }) => {
      const response = await factoriesListWorkspaceModelSources(withOrganizationHeader({ organizationId, signal }));
      return response.data;
    },
  });
  async function verify() {
    const current = await query.refetch();
    if (current.error || !current.data) throw new Error("SuperPlane could not verify model access. Try again.");
    return current.data;
  }
  return {
    options: onboardingModelOptions(query.data ?? {}),
    verify,
    refresh: query.refetch,
    checking: query.isFetching,
    access: {
      showConnectAgent: query.data?.showConnectAgent === true,
      ready: query.isSuccess,
      error: query.error,
      verify,
    },
  };
}
