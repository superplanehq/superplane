import { FEATURE_CURSOR } from "@/lib/experimentalFeatures";
import { useExperimentalFeature } from "./useExperimentalFeature";

export function useCursorSubscriptionAccess(organizationId?: string) {
  const { has, isLoading, organizationReady, retryOrganization } = useExperimentalFeature(organizationId);
  if (isLoading) return { isLoading, message: "Checking model access..." };
  if (!organizationReady) return { message: "Could not check model access.", retry: retryOrganization };
  return { enabled: has(FEATURE_CURSOR) };
}
