import { useMemo } from "react";
import type { ActionsAction, IntegrationsIntegrationDefinition, TriggersTrigger } from "@/api-client";
import { FEATURE_CURSOR_AGENT } from "@/lib/experimentalFeatures";
import { buildBuildingBlockCategories } from "@/ui/buildingBlocks";
import { useExperimentalFeature } from "./useExperimentalFeature";

export function useCanvasBuildingBlocks(
  organizationId: string | undefined,
  triggers: TriggersTrigger[],
  components: ActionsAction[],
  integrations: IntegrationsIntegrationDefinition[],
  factoryId?: string,
) {
  const cursorAgentEnabled = useExperimentalFeature(organizationId).has(FEATURE_CURSOR_AGENT);
  return useMemo(
    () =>
      buildBuildingBlockCategories(triggers, components, integrations, {
        isFactoryApp: Boolean(factoryId),
        cursorAgentEnabled,
      }),
    [triggers, components, integrations, factoryId, cursorAgentEnabled],
  );
}
