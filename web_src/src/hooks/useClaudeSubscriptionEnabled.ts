import { FEATURE_CLAUDE_CODE_BYOS } from "@/lib/experimentalFeatures";
import { useExperimentalFeature } from "./useExperimentalFeature";

export function useClaudeSubscriptionEnabled(organizationId?: string) {
  return useExperimentalFeature(organizationId).has(FEATURE_CLAUDE_CODE_BYOS);
}
