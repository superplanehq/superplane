import { useQueryClient } from "@tanstack/react-query";
import type { CanvasesCanvasRun } from "@/api-client";
import { useDescribeRun } from "@/hooks/useCanvasData";
import { factoryQueryKeys } from "@/hooks/useFactoryData";
import { useRestartRun } from "@/hooks/useRestartRun";
import { ConsoleAutomationCard } from "./consoleAutomationCard";

type CardProps = Parameters<typeof ConsoleAutomationCard>[0];

export function ConsoleAutomationRunCard(props: CardProps) {
  const { phase, organizationId, factoryId, orderId } = props;
  const queryClient = useQueryClient();
  const eligible = canRestartAutomation(props);
  const described = useDescribeRun(phase?.appId ?? "", phase?.runId ?? null, eligible);
  const run = described.data?.run;
  const restartable = eligible && !described.isError && hasFailedRootEvent(run);
  const restart = useRestartRun({
    canvasId: run?.canvasId ?? phase?.appId ?? "",
    run,
    organizationId,
    refreshRunQueries: async () => {
      await queryClient.invalidateQueries({ queryKey: ["canvases"] });
      if (!organizationId || !factoryId || !orderId) return;
      await queryClient.invalidateQueries({
        queryKey: factoryQueryKeys.workOrderDetail(organizationId, factoryId, orderId),
      });
    },
  });
  return (
    <ConsoleAutomationCard
      {...props}
      actionBusy={props.actionBusy || restart.isPending}
      onRestartRun={
        restartable
          ? () => {
              if (!props.actionBusy) restart.restart();
            }
          : undefined
      }
    />
  );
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
