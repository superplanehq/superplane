import { isSubscriptionActionCancelled } from "@/pages/factories/subscriptions/subscriptionActionContext";
import { canvasesCancelRun, type FactoriesWorkOrderResult } from "@/api-client";
import { useContinueFactoryPullRequestFixes } from "@/hooks/useFactoryPullRequestFixes";
import { useCloseWorkOrder, useDispatchWorkOrder, useUpdateWorkOrderStatus } from "@/hooks/useFactoryData";
import { invalidateFactoryWorkOrderQueries } from "@/hooks/useFactoryWebsocket";
import { getApiErrorMessage } from "@/lib/errors";
import { showErrorToast, showSuccessToast } from "@/lib/toast";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useCallback } from "react";

import type { SplitRunContinueFixesTarget, SplitRunFooter, SplitRunStopChoice } from "./splitRunFooter";
import { isSplitRunRerunChoice, rerunStartStepIndex } from "./splitRunFooter";
import { applySplitRunStop, stopSplitRunAutomation, type SplitRunStopRun } from "./splitRunStop";

type StopFooter = Pick<SplitRunFooter, "kind" | "run" | "status"> & {
  lineName?: string;
  stepIndex?: number;
};

type RejectedCloseCopy = {
  success: string;
  error: string;
};

const REJECT_COPY: RejectedCloseCopy = {
  success: "Task closed as rejected.",
  error: "Failed to close task",
};

const ARCHIVE_COPY: RejectedCloseCopy = {
  success: "Task archived.",
  error: "Failed to archive task",
};

function closeToast(choice: SplitRunStopChoice): string {
  if (choice === "completed") {
    return "Task closed as completed.";
  }
  if (choice === "canceled") {
    return "Task closed as rejected.";
  }
  if (choice === "reopen") {
    return "Task reopened.";
  }
  if (choice === "rerun-start") {
    return "Task started from the first step.";
  }
  if (choice === "rerun-step") {
    return "Task step started again.";
  }
  return "Task closed as failed.";
}

function stopErrorFallback(choice: SplitRunStopChoice, footer: StopFooter): string {
  if (choice === "reopen") {
    return "Failed to reopen task";
  }
  if (isSplitRunRerunChoice(choice)) {
    return "Failed to start the task";
  }
  if (footer.kind === "running" && footer.run) {
    return "Failed to stop the run";
  }
  return "Failed to close task";
}

function useSplitRunCancelRun(organizationId?: string, factoryId?: string, orderId?: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (run: SplitRunStopRun) => {
      await canvasesCancelRun(
        withOrganizationHeader({
          organizationId,
          path: { canvasId: run.appId, runId: run.runId },
        }),
      );
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ["canvases"] });
      if (!organizationId || !factoryId) {
        return;
      }
      invalidateFactoryWorkOrderQueries(queryClient, organizationId, factoryId, orderId);
    },
  });
}

export function useSplitRunFooterActions(organizationId?: string, factoryId?: string, orderId?: string) {
  const closeWorkOrder = useCloseWorkOrder(organizationId ?? "", factoryId ?? "");
  const updateStatus = useUpdateWorkOrderStatus(organizationId ?? "", factoryId ?? "");
  const dispatchWorkOrder = useDispatchWorkOrder(organizationId ?? "", factoryId ?? "");
  const live = Boolean(organizationId && factoryId && orderId);
  const cancelRun = useSplitRunCancelRun(organizationId, factoryId, orderId);
  const continueFixes = useContinueFactoryPullRequestFixes(organizationId ?? "", factoryId ?? "", orderId);

  const busy =
    cancelRun.isPending ||
    closeWorkOrder.isPending ||
    updateStatus.isPending ||
    dispatchWorkOrder.isPending ||
    continueFixes.isPending;

  const closeWorkOrderWithToast = useCallback(
    async (copy: RejectedCloseCopy, result: FactoriesWorkOrderResult) => {
      if (!live || !orderId || busy) {
        return false;
      }
      try {
        await closeWorkOrder.mutateAsync({ orderId, result });
        showSuccessToast(copy.success);
        return true;
      } catch (error) {
        if (isSubscriptionActionCancelled(error)) return;
        showErrorToast(getApiErrorMessage(error, copy.error));
        return false;
      }
    },
    [busy, closeWorkOrder, live, orderId],
  );

  const handleReject = useCallback(
    () => closeWorkOrderWithToast(REJECT_COPY, "RESULT_REJECTED"),
    [closeWorkOrderWithToast],
  );
  const handleArchive = useCallback(
    () => closeWorkOrderWithToast(ARCHIVE_COPY, "RESULT_ARCHIVED"),
    [closeWorkOrderWithToast],
  );

  const handleContinueFixes = useCallback(
    async (target: SplitRunContinueFixesTarget) => {
      if (!live || busy) {
        return;
      }
      try {
        await continueFixes.mutateAsync(target);
        showSuccessToast("Automatic fixes started again.");
      } catch (error) {
        if (isSubscriptionActionCancelled(error)) return;
        showErrorToast(getApiErrorMessage(error, "Failed to continue fixes"));
      }
    },
    [busy, continueFixes, live],
  );

  const handleStop = useCallback(
    async (choice: SplitRunStopChoice, footer: StopFooter) => {
      if (!live || !orderId || busy) {
        return;
      }
      try {
        await applySplitRunStop(choice, {
          kind: footer.kind,
          run: footer.run,
          status: footer.status,
          cancelRun: (run) => cancelRun.mutateAsync(run),
          onClose: async (result) => {
            await closeWorkOrder.mutateAsync({ orderId, result });
            showSuccessToast(closeToast(choice));
          },
          onStatusChange: async (state) => {
            await updateStatus.mutateAsync({ orderId, state });
            showSuccessToast(closeToast(choice));
          },
          onRerun: async (rerunChoice) => {
            const lineName = footer.lineName?.trim();
            if (!lineName) {
              throw new Error("A factory line is required to rerun this task");
            }
            await dispatchWorkOrder.mutateAsync({
              orderId,
              lineName,
              startStepIndex: rerunStartStepIndex(rerunChoice, footer.stepIndex),
              replaceActive: true,
            });
            showSuccessToast(closeToast(rerunChoice));
          },
        });
      } catch (error) {
        if (isSubscriptionActionCancelled(error)) return;
        showErrorToast(getApiErrorMessage(error, stopErrorFallback(choice, footer)));
      }
    },
    [busy, cancelRun, closeWorkOrder, dispatchWorkOrder, live, orderId, updateStatus],
  );

  const handleStopAutomation = useCallback(
    async (run: SplitRunStopRun) => {
      if (!live || busy) {
        return;
      }
      try {
        await stopSplitRunAutomation(run, (next) => cancelRun.mutateAsync(next));
        showSuccessToast("Automation stopped.");
      } catch (error) {
        if (isSubscriptionActionCancelled(error)) return;
        showErrorToast(getApiErrorMessage(error, "Failed to stop the run"));
      }
    },
    [busy, cancelRun, live],
  );

  return {
    handleStop,
    handleStopAutomation,
    handleReject,
    handleArchive,
    handleContinueFixes,
    busy,
  };
}

export type SplitRunFooterActions = ReturnType<typeof useSplitRunFooterActions>;
