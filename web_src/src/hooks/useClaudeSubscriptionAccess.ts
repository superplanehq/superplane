import { FEATURE_CLAUDE_CODE_BYOS } from "@/lib/experimentalFeatures";
import { useExperimentalFeature } from "./useExperimentalFeature";

export function useClaudeSubscriptionAccess(organizationId?: string) {
  const { has, isLoading, organizationReady, retryOrganization } = useExperimentalFeature(organizationId);
  if (isLoading) return { message: "Checking model access..." };
  if (!organizationReady) return { message: "Could not check model access.", retry: retryOrganization };
  return { enabled: has(FEATURE_CLAUDE_CODE_BYOS) };
}
