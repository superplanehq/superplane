import { FEATURE_CURSOR } from "@/lib/experimentalFeatures";
import { hasHostedDefaultModel } from "@/lib/hostedLLMModels";
import { useExperimentalFeature } from "./useExperimentalFeature";
import { useOrganizationId } from "./useOrganizationId";
import { useOrganizationWorkspaceUsage } from "./useOrganizationWorkspaceUsage";

export function useCursorSubscriptionAccess(organizationId?: string) {
  const routeOrganizationId = useOrganizationId();
  const id = organizationId || routeOrganizationId || "";
  const { has, isLoading, organizationReady, retryOrganization } = useExperimentalFeature(id);
  const usage = useOrganizationWorkspaceUsage(id);
  if (has(FEATURE_CURSOR) || (usage.isSuccess && !usage.isError && !hasHostedDefaultModel(usage.data))) {
    return { enabled: true };
  }
  if (isLoading || (id && usage.isPending)) return { isLoading: true, message: "Checking model access..." };
  if (!organizationReady) return { message: "Could not check model access.", retry: retryOrganization };
  if (usage.isError) return { message: "Could not check model access.", retry: () => void usage.refetch() };
  return { enabled: false };
}
