import { useMutation } from "@tanstack/react-query";
import { useRef } from "react";
import { canvasesReemitTriggerEvent, type CanvasesCanvasRun } from "@/api-client";
import { showErrorToast, showSuccessToast } from "@/lib/toast";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";

export function useRestartRun({
  canvasId,
  run,
  organizationId,
  refreshRunQueries,
  onRerunCreated,
}: {
  canvasId: string;
  run?: CanvasesCanvasRun;
  organizationId?: string;
  refreshRunQueries: () => Promise<void>;
  onRerunCreated?: (eventId: string) => void | Promise<void>;
}) {
  const submitting = useRef(false);
  const mutation = useMutation({
    mutationFn: async () => {
      if (!canvasId || !run?.rootEvent?.nodeId || !run.rootEvent.id) {
        throw new Error("Run root event is missing");
      }
      const response = await canvasesReemitTriggerEvent(
        withOrganizationHeader({
          organizationId,
          path: { canvasId, nodeId: run.rootEvent.nodeId, eventId: run.rootEvent.id },
        }),
      );
      return response.data?.eventId;
    },
    onSuccess: async (eventId) => {
      // Keep the accepted event even if the refresh fails or the attempt is not linked yet.
      if (eventId) await onRerunCreated?.(eventId);
      await refreshRunQueries();
      showSuccessToast("Run restarted");
    },
    onError: (error) => {
      console.error("Failed to restart run", error);
      showErrorToast("Failed to restart run");
    },
    onSettled: () => {
      submitting.current = false;
    },
  });
  return {
    isPending: mutation.isPending,
    restart: () => {
      if (submitting.current) return;
      submitting.current = true;
      mutation.mutate();
    },
  };
}
