import { useRef, useState } from "react";
import { useRunFactoryCustomAutomation } from "./useFactoryCustomAutomationData";
import { getApiErrorMessage } from "@/lib/errors";
import { showErrorToast } from "@/lib/toast";
import type { ColumnAutomation } from "@/pages/factories/lib/columnAutomations";
import { trackStageRunStart } from "@/pages/factories/lib/stageRunTracking";

export function useColumnAutomationRun(
  organizationId: string,
  factoryId: string,
  _factoryKey: string,
  lineId?: string,
) {
  const runAutomation = useRunFactoryCustomAutomation(organizationId, factoryId);
  const [pendingIds, setPendingIds] = useState<ReadonlySet<string>>(new Set());
  const running = useRef(new Set<string>());
  const onRun = async (automation: ColumnAutomation) => {
    const id = automation.canvasId;
    if (!id || !lineId || running.current.has(id)) return;
    running.current.add(id);
    setPendingIds(new Set(running.current));
    try {
      const started = await runAutomation.mutateAsync({ automationId: id, workOrderId: "" });
      if (started.runId)
        trackStageRunStart(organizationId, factoryId, {
          runId: started.runId,
          stageKey: automation.displayColumnKey || automation.columnKey || "backlog",
        });
    } catch (error) {
      showErrorToast(getApiErrorMessage(error, "SuperPlane could not start the automation."));
    } finally {
      running.current.delete(id);
      setPendingIds(new Set(running.current));
    }
  };
  return {
    onRun,
    runPending: pendingIds.size > 0,
    runningAutomationId: pendingIds.values().next().value,
    isRunPending: (id: string) => pendingIds.has(id),
  };
}
