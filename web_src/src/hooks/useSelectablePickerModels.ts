import { preferredFactoryScope, useCanvasFactoryScope } from "./useCanvasFactoryScope";
import { useSelectableLLMModels } from "./useSelectableLLMModels";
import type { SelectableLLMSourceID } from "@/lib/selectableLLMModels";

export function useSelectablePickerModels(
  organizationId: string | undefined,
  sources: SelectableLLMSourceID[],
  explicitFactoryId?: string,
) {
  const canvasScope = useCanvasFactoryScope(organizationId);
  const { factoryId, waitingForCanvas, canvasLookupFailed } = preferredFactoryScope(explicitFactoryId, canvasScope);
  const scopeUnavailable = waitingForCanvas || canvasLookupFailed;
  const query = useSelectableLLMModels(organizationId, {
    factoryId,
    sources,
    enabled: Boolean(organizationId) && !scopeUnavailable,
  });
  return {
    isLoading: waitingForCanvas || query.isLoading,
    isError: canvasLookupFailed || query.isError,
    models: scopeUnavailable ? [] : (query.data ?? []),
    defaultThinkingLevels: scopeUnavailable ? undefined : query.defaultThinkingLevels,
    effectiveDefaultModelId: scopeUnavailable ? undefined : query.effectiveDefaultModelId,
    catalogStatus: scopeUnavailable ? undefined : query.catalogStatus,
  };
}
