import type { FactoriesFactory } from "@/api-client";
import { useFactoryConfigurationSource } from "./useFactoryConfigurationSource";

export function useWorkspaceConfigurationStatus(
  organizationId: string,
  factoryId: string,
  factory?: FactoriesFactory | null,
) {
  const { data } = useFactoryConfigurationSource(organizationId, factoryId);
  return data ?? factory?.configurationSource;
}
