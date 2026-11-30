import type { FactoriesFactory } from "@/api-client";
import { FEATURE_FACTORY_AS_CODE } from "@/lib/experimentalFeatures";
import { useExperimentalFeature } from "./useExperimentalFeature";
import {
  useFactoryConfigurationSource,
  useRefreshManagedConfigurationRejections,
} from "./useFactoryConfigurationSource";

export function useWorkspaceConfigurationStatus(
  organizationId: string,
  factoryId: string,
  factory?: FactoriesFactory | null,
) {
  const { has } = useExperimentalFeature(organizationId || null);
  const { data } = useFactoryConfigurationSource(
    organizationId,
    factoryId,
    has(FEATURE_FACTORY_AS_CODE) || factory?.configurationSource?.enabled === true,
  );
  useRefreshManagedConfigurationRejections(organizationId, factoryId);
  return data ?? factory?.configurationSource;
}
