import { ArrowUpRight } from "lucide-react";
import type { CanvasesCanvasNodeExecutionRef, FactoriesFactoryStageRun } from "@/api-client";
import { Link } from "@/components/Link/link";
import { Button } from "@/components/ui/button";
import { useCanvasVersion } from "@/hooks/useCanvasData";
import { useComponent } from "@/hooks/useComponentData";
import { useRestartRun } from "@/hooks/useRestartRun";
import { stageRunTime } from "../../../lib/stageRunPresentation";
import { useTaskRunsContext } from "./taskRunsContext";

function failedExecution(run: FactoriesFactoryStageRun): CanvasesCanvasNodeExecutionRef | undefined {
  return [...(run.run?.executions ?? [])].reverse().find((execution) => execution.result === "RESULT_FAILED");
}

function failureMessage(run: FactoriesFactoryStageRun, execution?: CanvasesCanvasNodeExecutionRef) {
  return execution?.resultMessage || run.run?.errors?.join("\n") || "The run failed. No error message was recorded.";
}

function failureTime(run: FactoriesFactoryStageRun, execution?: CanvasesCanvasNodeExecutionRef) {
  return stageRunTime(execution?.updatedAt || execution?.createdAt || run.run?.finishedAt, true);
}

// A retry copies the root event. Only a run whose event names the task keeps
// the task link; a run attached to the task later would leave the task.
function canRetryRun(run: FactoriesFactoryStageRun, allowed?: boolean) {
  return Boolean(allowed && run.workOrderId && run.run?.rootEvent?.id && run.run.rootEvent.nodeId);
}

function useStepName(
  organizationId: string,
  run: FactoriesFactoryStageRun,
  execution?: CanvasesCanvasNodeExecutionRef,
) {
  const version = useCanvasVersion(organizationId, run.run?.canvasId ?? "", run.run?.versionId ?? "", !!execution);
  const node = version.data?.spec?.nodes?.find((entry) => entry.id === execution?.nodeId);
  return node?.name || execution?.nodeId || "Run";
}

function useFailedStep(organizationId: string, run: FactoriesFactoryStageRun) {
  const execution = failedExecution(run);
  const name = useStepName(organizationId, run, execution);
  const component = useComponent(organizationId, execution?.componentName ?? "");
  return {
    name,
    componentLabel: component.data?.label || execution?.componentName,
    time: failureTime(run, execution),
    message: failureMessage(run, execution),
  };
}

/** The failed step of one run, with a link to its logs and a retry. */
export function TaskRunFailure({ id, run }: { id: string; run: FactoriesFactoryStageRun }) {
  const taskRuns = useTaskRunsContext();
  const organizationId = taskRuns?.organizationId ?? "";
  const step = useFailedStep(organizationId, run);
  const restart = useRestartRun({
    canvasId: run.run?.canvasId ?? "",
    run: run.run,
    organizationId,
    refreshRunQueries: async () => {
      await taskRuns?.refresh();
    },
  });
  const detailsHref = taskRuns?.runDetailsHref(run);

  return (
    <div
      id={id}
      role="region"
      aria-label={`${run.automationName} failed step`}
      className="rounded-md border border-red-500/25 bg-red-500/[0.07] px-3 py-2.5 dark:border-red-400/25 dark:bg-red-400/10"
      data-testid="task-run-failure"
    >
      <p className="truncate text-[13px] font-medium text-foreground">
        {step.name}
        {step.componentLabel ? <span className="text-muted-foreground"> · {step.componentLabel}</span> : null}
      </p>
      <p className="mt-1 text-[12px] leading-5 break-words whitespace-pre-wrap text-red-800 dark:text-red-200">
        <span className="mr-2 tabular-nums text-muted-foreground">{step.time}</span>
        {step.message}
      </p>
      <div className="mt-2 flex items-center justify-between gap-3">
        {detailsHref ? (
          <Link
            href={detailsHref}
            target="_blank"
            rel="noreferrer"
            className="inline-flex items-center gap-1 text-[12px] font-medium text-foreground underline-offset-2 hover:underline"
          >
            Full run details
            <ArrowUpRight className="size-3" aria-hidden />
            <span className="sr-only">(opens in a new tab)</span>
          </Link>
        ) : (
          <span />
        )}
        {canRetryRun(run, taskRuns?.canRetry) ? (
          <Button size="xs" variant="outline" disabled={restart.isPending} onClick={restart.restart}>
            {restart.isPending ? "Retrying…" : "Retry run"}
          </Button>
        ) : null}
      </div>
    </div>
  );
}
