import { useSearchParams } from "react-router";
import { useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useState } from "react";
import type { CanvasesCanvasRun } from "@/api-client";
import { useDescribeRun } from "@/hooks/useCanvasData";
import { factoryQueryKeys } from "@/hooks/useFactoryData";
import { useRestartRun } from "@/hooks/useRestartRun";
import { ConsoleAutomationCard } from "./consoleAutomationCard";

type CardProps = Parameters<typeof ConsoleAutomationCard>[0];

export function ConsoleAutomationRunCard(props: CardProps) {
  const { phase, organizationId, factoryId, orderId } = props;
  const queryClient = useQueryClient();
  const [params] = useSearchParams();
  const reviewRun = params.get("reviewRun");
  const linkedPhase = reviewRun && props.phases.find((entry) => entry.runId === reviewRun);
  const linked = !!linkedPhase && props.automation.runs.some((run) => run.id === linkedPhase.id);
  const [pendingEventId, setPendingEventId] = useState<string>();
  const clearPendingEvent = useCallback(() => setPendingEventId(undefined), []);
  const canvasId = phase?.appId ?? "";
  const eligible = canRestartAutomation(props);
  const described = useDescribeRun(canvasId, phase?.runId ?? null, eligible);
  const run = described.data?.run;
  const restartable = eligible && !described.isError && hasFailedRootEvent(run);
  const restart = useRestartRun({
    canvasId,
    run,
    organizationId,
    onRerunCreated: setPendingEventId,
    refreshRunQueries: async () => {
      await queryClient.invalidateQueries({ queryKey: ["canvases"] });
      if (!organizationId || !factoryId || !orderId) return;
      await queryClient.invalidateQueries({
        queryKey: factoryQueryKeys.workOrderDetail(organizationId, factoryId, orderId),
      });
    },
  });
  const actionBusy = props.actionBusy || restart.isPending || Boolean(pendingEventId);
  return (
    <>
      {pendingEventId &&
        props.phases
          .filter((entry) => entry.appId === canvasId && entry.runId && entry.pullRequestActivity)
          .map((entry) => (
            <RestartAttemptProbe
              key={entry.runId}
              canvasId={entry.appId ?? ""}
              runId={entry.runId ?? null}
              eventId={pendingEventId}
              onLinked={clearPendingEvent}
            />
          ))}
      <ConsoleAutomationCard
        {...props}
        linked={linked}
        actionBusy={actionBusy}
        onRestartRun={
          restartable
            ? () => {
                if (!actionBusy) restart.restart();
              }
            : undefined
        }
      />
    </>
  );
}

function RestartAttemptProbe({
  canvasId,
  runId,
  eventId,
  onLinked,
}: {
  canvasId: string;
  runId: string | null;
  eventId: string;
  onLinked: () => void;
}) {
  const described = useDescribeRun(canvasId, runId);
  const linked = described.data?.run?.rootEvent?.id === eventId;
  useEffect(() => {
    if (linked) onLinked();
  }, [linked, onLinked]);
  return null;
}

function canRestartAutomation({ canStopRun, organizationId, phase, automation }: CardProps): boolean {
  return Boolean(
    canStopRun &&
      organizationId &&
      phase?.pullRequestActivity &&
      phase.status === "failed" &&
      !automation.runs.some((run) => run.status === "running" || run.status === "waiting" || run.status === "pending"),
  );
}

function hasFailedRootEvent(run?: CanvasesCanvasRun): boolean {
  return (
    run?.state === "STATE_FINISHED" &&
    run.result === "RESULT_FAILED" &&
    Boolean(run.rootEvent?.id && run.rootEvent.nodeId)
  );
}
