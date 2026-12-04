import { FEATURE_FACTORY_STAGE_RUNS } from "@/lib/experimentalFeatures";
import { useExperimentalFeature } from "./useExperimentalFeature";

export function useStageRunDesign(organizationId?: string) {
  return useExperimentalFeature(organizationId).has(FEATURE_FACTORY_STAGE_RUNS);
}
