import { FEATURE_FACTORY_TASK_LABELS } from "@/lib/experimentalFeatures";
import { useExperimentalFeature } from "./useExperimentalFeature";

export function useTaskLabelsEnabled(organizationId?: string): boolean {
  const { has } = useExperimentalFeature(organizationId || null);
  return Boolean(organizationId) && has(FEATURE_FACTORY_TASK_LABELS);
}
