import { useParams } from "react-router";

import { useCanvas } from "@/hooks/useCanvasData";

export type FactoryModelScope = {
  factoryId: string | undefined;
  waitingForCanvas: boolean;
  canvasLookupFailed: boolean;
};

/** Use a known workspace id. Otherwise wait for the canvas route. */
export function preferredFactoryScope(
  explicitFactoryId: string | undefined,
  canvasScope: FactoryModelScope,
): FactoryModelScope {
  const factoryId = explicitFactoryId?.trim() ?? "";
  if (factoryId === "") {
    return canvasScope;
  }
  return { factoryId, waitingForCanvas: false, canvasLookupFailed: false };
}

/** Factory that owns the open canvas, so model lists follow that factory allowlist. */
export function useCanvasFactoryScope(organizationId: string | undefined) {
  const { appId } = useParams<{ appId?: string }>();
  const canvasQuery = useCanvas(organizationId ?? "", appId ?? "", {
    enabled: Boolean(organizationId && appId),
    staleTime: Infinity,
  });
  const factoryId = canvasQuery.data?.metadata?.factoryId;
  return {
    factoryId,
    waitingForCanvas: Boolean(appId) && canvasQuery.isPending,
    canvasLookupFailed: Boolean(appId && !factoryId && canvasQuery.isError),
  };
}
