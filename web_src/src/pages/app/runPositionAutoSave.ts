import type { CanvasesCanvas, SuperplaneComponentsNode as ComponentsNode } from "@/api-client";
import { canvasKeys } from "@/hooks/useCanvasData";
import { getActiveNoteId, restoreActiveNoteFocus } from "@/ui/annotationComponent/noteFocus";
import type { QueryClient } from "@tanstack/react-query";
import type { MutableRefObject } from "react";
import type { CanvasSaveResult } from "./canvasSaveTypes";
import { resolveEditableWorkflowSnapshot } from "./lib/editable-workflow-snapshot";

function applyPositionUpdates(
  nodes: ComponentsNode[],
  positionUpdates: Map<string, { x: number; y: number }>,
): ComponentsNode[] {
  return nodes.map((node) => {
    if (!node.id) return node;

    const positionUpdate = positionUpdates.get(node.id);
    if (positionUpdate) {
      return {
        ...node,
        position: positionUpdate,
      };
    }
    return node;
  });
}

function mergePendingPositionUpdates(
  workflow: CanvasesCanvas,
  positionUpdates: Map<string, { x: number; y: number }>,
): CanvasesCanvas {
  if (!workflow.spec?.nodes) {
    return workflow;
  }

  return {
    ...workflow,
    spec: {
      ...workflow.spec,
      nodes: applyPositionUpdates(workflow.spec.nodes, positionUpdates),
    },
  };
}

export type RunPositionAutoSaveOptions = {
  setIsPositionAutoSaveQueued: (queued: boolean) => void;
  organizationId?: string;
  canvasId?: string;
  pendingPositionUpdatesRef: MutableRefObject<Map<string, { x: number; y: number }>>;
  isReadOnly: boolean;
  isEditing: boolean;
  canvasRef: MutableRefObject<CanvasesCanvas | null>;
  queryClient: QueryClient;
  activeCanvasVersionIdRef: MutableRefObject<string>;
  activeCanvasVersionId: string;
  canvasContentVersionIdRef: MutableRefObject<string>;
  enqueueCanvasSave: (workflow: CanvasesCanvas, savingVersionId?: string) => Promise<CanvasSaveResult>;
  applyLocalWorkflowUpdate: (workflow: CanvasesCanvas) => void;
};

export async function runPositionAutoSave({
  setIsPositionAutoSaveQueued,
  organizationId,
  canvasId,
  pendingPositionUpdatesRef,
  isReadOnly,
  isEditing,
  canvasRef,
  queryClient,
  activeCanvasVersionIdRef,
  activeCanvasVersionId,
  canvasContentVersionIdRef,
  enqueueCanvasSave,
  applyLocalWorkflowUpdate,
}: RunPositionAutoSaveOptions): Promise<void> {
  setIsPositionAutoSaveQueued(false);
  if (!organizationId || !canvasId) return;

  const positionUpdates = new Map(pendingPositionUpdatesRef.current);
  if (positionUpdates.size === 0) return;
  const focusedNoteId = getActiveNoteId();

  try {
    if (isReadOnly) {
      return;
    }

    const latestWorkflow = resolveEditableWorkflowSnapshot({
      isEditing,
      renderedWorkflow: canvasRef.current,
      detailWorkflow: queryClient.getQueryData<CanvasesCanvas>(canvasKeys.detail(organizationId, canvasId)),
    });

    if (!latestWorkflow?.spec?.nodes) return;

    const updatedWorkflow = mergePendingPositionUpdates(latestWorkflow, positionUpdates);

    const savingVersionID = activeCanvasVersionIdRef.current || activeCanvasVersionId || undefined;
    if (!savingVersionID || canvasContentVersionIdRef.current !== savingVersionID) {
      return;
    }

    applyLocalWorkflowUpdate(updatedWorkflow);
    const saveResult = await enqueueCanvasSave(updatedWorkflow, savingVersionID);
    if (saveResult.status !== "saved" || activeCanvasVersionIdRef.current !== savingVersionID) {
      return;
    }

    positionUpdates.forEach((savedPosition, nodeId) => {
      if (pendingPositionUpdatesRef.current.get(nodeId) === savedPosition) {
        pendingPositionUpdatesRef.current.delete(nodeId);
      }
    });
  } catch (error) {
    console.error("Failed to auto-save", error);
  } finally {
    if (focusedNoteId) {
      requestAnimationFrame(() => {
        restoreActiveNoteFocus();
      });
    }
  }
}
