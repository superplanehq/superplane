import { FEATURE_CLAUDE_CODE_BYOS } from "@/lib/experimentalFeatures";
import { hasHostedDefaultModel } from "@/lib/hostedLLMModels";
import { useExperimentalFeature } from "./useExperimentalFeature";
import { useOrganizationWorkspaceUsage } from "./useOrganizationWorkspaceUsage";
import { useOrganizationId } from "./useOrganizationId";

export function useClaudeSubscriptionOptIn(organizationId?: string) {
  const { has, isLoading, organizationReady, retryOrganization } = useExperimentalFeature(organizationId);
  if (isLoading) return { message: "Checking model access..." };
  if (!organizationReady) return { message: "Could not check model access.", retry: retryOrganization };
  return { enabled: has(FEATURE_CLAUDE_CODE_BYOS) };
}

export function useClaudeSubscriptionAccess(organizationId?: string) {
  const routeOrganizationId = useOrganizationId();
  const id = organizationId || routeOrganizationId || "";
  const optIn = useClaudeSubscriptionOptIn(id);
  const usage = useOrganizationWorkspaceUsage(id);
  if (usage.isSuccess && !usage.isError && usage.data && !hasHostedDefaultModel(usage.data)) {
    return { enabled: true };
  }
  if (optIn.enabled !== false) return optIn;
  if (id && usage.isPending) return { message: "Checking model access..." };
  if (usage.isError) {
    return { message: "Could not check model access.", retry: () => void usage.refetch() };
  }
  return optIn;
}
