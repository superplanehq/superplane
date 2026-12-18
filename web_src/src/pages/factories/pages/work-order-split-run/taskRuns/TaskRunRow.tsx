import { ChevronRight } from "lucide-react";
import { useId, useState } from "react";
import type { FactoriesFactoryStageRun } from "@/api-client";
import { cn } from "@/lib/utils";
import { stageRunTime } from "../../../lib/stageRunPresentation";
import { META_TEXT_CLASSNAME } from "../redesign/redesignFormat";
import { PlainStatusGlyph } from "../redesign/redesignShared";
import { STAGE_TONE } from "../redesign/stageBoardTone";
import { TaskRunFailure } from "./TaskRunFailure";
import { taskRunEventLabel, taskRunPhaseStatus, taskRunStatusLabel, type TaskRunVariant } from "./taskRuns";
import { useTaskRunsContext } from "./taskRunsContext";

const STATUS_TEXT_CLASSNAME: Record<string, string> = {
  queued: STAGE_TONE.running,
  running: STAGE_TONE.running,
  cancelling: STAGE_TONE.running,
  completed: STAGE_TONE.passed,
  failed: STAGE_TONE.failed,
};

function statusTextClassName(status?: string) {
  return STATUS_TEXT_CLASSNAME[status ?? ""] ?? "text-muted-foreground";
}

/**
 * One automation run on the task. A failed run opens its failed step in
 * place. Other runs open the run summary.
 */
function rowLabel(run: FactoriesFactoryStageRun, failed: boolean, open: boolean) {
  const label = `${run.automationName} · ${taskRunEventLabel(run)} · ${stageRunTime(run.run?.createdAt, true)}`;
  if (!failed) return `Open run ${label}`;
  return `${open ? "Hide" : "Show"} failed step for ${label}`;
}

export function TaskRunRow({ run, variant }: { run: FactoriesFactoryStageRun; variant: TaskRunVariant }) {
  const taskRuns = useTaskRunsContext();
  const [open, setOpen] = useState(false);
  const panelId = useId();
  const failed = run.status === "failed";
  const runId = run.run?.id ?? "";
  const timeline = variant === "timeline";
  return (
    <div className="scroll-mt-4" data-testid={`task-run-${variant}-row`} data-run-id={runId || undefined}>
      <button
        type="button"
        className={cn(
          "flex w-full min-w-0 cursor-pointer items-center gap-2 text-left outline-none hover:bg-muted/40 focus-visible:ring-2 focus-visible:ring-ring/50",
          timeline ? "border-b border-border px-3 py-[9px]" : "rounded-md px-1 py-1.5",
        )}
        aria-label={rowLabel(run, failed, open)}
        aria-expanded={failed ? open : undefined}
        aria-controls={failed ? panelId : undefined}
        onClick={() => (failed ? setOpen((current) => !current) : taskRuns?.openRun(runId))}
        data-testid={`task-run-row-${runId}`}
      >
        <PlainStatusGlyph status={taskRunPhaseStatus(run.status)} />
        <span
          className={cn(
            "min-w-0 shrink truncate font-medium text-foreground",
            timeline ? "text-[14px] leading-5" : "text-[13px]",
          )}
        >
          {run.automationName}
        </span>
        <span className={cn(META_TEXT_CLASSNAME, "min-w-0 shrink-[2] truncate")}>
          {taskRunEventLabel(run)} · {stageRunTime(run.run?.createdAt, true)}
        </span>
        <span
          className={cn("ml-auto shrink-0 text-[12px]", statusTextClassName(run.status))}
          data-testid="task-run-status"
        >
          {taskRunStatusLabel(run.status, variant)}
        </span>
        <ChevronRight
          className={cn("size-4 shrink-0 text-muted-foreground transition-transform duration-200", open && "rotate-90")}
          aria-hidden
        />
      </button>
      {failed && open ? (
        <div className={cn(timeline ? "mt-1.5 mb-1.5" : "mt-1 mb-2 pl-6")}>
          <TaskRunFailure id={panelId} run={run} />
        </div>
      ) : null}
    </div>
  );
}

export function TaskRunRows({
  runs,
  variant,
  belowCard = false,
}: {
  runs: FactoriesFactoryStageRun[];
  variant: TaskRunVariant;
  /** Timeline rows sit flush under the agent card above them. */
  belowCard?: boolean;
}) {
  if (runs.length === 0) return null;
  return (
    <div
      className={cn("flex flex-col", variant === "chat" && "my-2 gap-0.5", belowCard && "-mt-3")}
      aria-live="polite"
      aria-label="Automation runs"
      role="group"
      data-testid={`task-runs-${variant}`}
    >
      {runs.map((run) => (
        <TaskRunRow key={run.run?.id} run={run} variant={variant} />
      ))}
    </div>
  );
}
