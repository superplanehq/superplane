import { useRef, useState } from "react";
import { useNavigate } from "react-router";
import { useRunFactoryCustomAutomation } from "./useFactoryCustomAutomationData";
import { useStageRunDesign } from "./useStageRunDesign";
import { getApiErrorMessage } from "@/lib/errors";
import { showErrorToast } from "@/lib/toast";
import { factoryCustomAutomationRunPath } from "@/pages/factories/lib/customAutomationPaths";
import type { ColumnAutomation } from "@/pages/factories/lib/columnAutomations";
import { customAutomationColumn } from "@/pages/factories/lib/customAutomation";
import { trackStageRunStart } from "@/pages/factories/lib/stageRunTracking";

export function useColumnAutomationRun(organizationId: string, factoryId: string, factoryKey: string, lineId?: string) {
  const navigate = useNavigate();
  const stageRuns = useStageRunDesign(organizationId);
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
      if (!started.runId) return;
      const stageKey = automation.displayColumnKey || automation.columnKey || "backlog";
      if (stageRuns) {
        trackStageRunStart(organizationId, factoryId, { runId: started.runId, stageKey });
        return;
      }
      navigate(
        factoryCustomAutomationRunPath(
          organizationId,
          factoryKey,
          id,
          started.runId,
          customAutomationColumn(automation.columnKey ?? "backlog"),
        ),
      );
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
    isRunPending: stageRuns ? (id: string) => pendingIds.has(id) : undefined,
  };
}
