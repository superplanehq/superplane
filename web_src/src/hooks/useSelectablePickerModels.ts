import { preferredFactoryScope, useCanvasFactoryScope } from "./useCanvasFactoryScope";
import { useSelectableLLMModels } from "./useSelectableLLMModels";
import type { SelectableLLMSourceID } from "@/lib/selectableLLMModels";

export function useSelectablePickerModels(
  organizationId: string | undefined,
  sources: SelectableLLMSourceID[],
  explicitFactoryId?: string,
) {
  const canvasScope = useCanvasFactoryScope(organizationId);
  const { factoryId, waitingForCanvas } = preferredFactoryScope(explicitFactoryId, canvasScope);
  const query = useSelectableLLMModels(organizationId, {
    factoryId,
    sources,
    enabled: Boolean(organizationId) && !waitingForCanvas,
  });
  return {
    isLoading: waitingForCanvas || query.isLoading,
    isError: Boolean(query.isError),
    models: query.data ?? [],
    defaultThinkingLevels: query.defaultThinkingLevels,
    effectiveDefaultModelId: query.effectiveDefaultModelId,
    catalogStatus: query.catalogStatus,
  };
}
