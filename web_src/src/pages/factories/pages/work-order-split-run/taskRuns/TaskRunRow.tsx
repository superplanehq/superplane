import { ChevronRight } from "lucide-react";
import { useId, useState } from "react";
import type { FactoriesFactoryStageRun } from "@/api-client";
import { Frame } from "@/components/reui/frame";
import { useTickingNow } from "@/hooks/useTickingNow";
import { cn } from "@/lib/utils";
import { stageRunDuration, stageRunTime } from "../../../lib/stageRunPresentation";
import { META_TEXT_CLASSNAME } from "../redesign/redesignFormat";
import { PlainStatusGlyph } from "../redesign/redesignShared";
import { STAGE_CARD, STAGE_TITLE, STAGE_TONE } from "../redesign/stageBoardTone";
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

function TaskRunDuration({ run }: { run: FactoriesFactoryStageRun }) {
  const active = run.status === "running" || run.status === "cancelling";
  const now = useTickingNow(active && Boolean(run.run?.createdAt && !run.run.finishedAt));
  if (!active && !run.run?.finishedAt) return null;
  const duration = stageRunDuration(run, now);
  if (!duration || duration === "—") return null;
  return <span aria-live="off"> · {duration}</span>;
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

function TaskRunRow({ run, variant }: { run: FactoriesFactoryStageRun; variant: TaskRunVariant }) {
  const taskRuns = useTaskRunsContext();
  const [open, setOpen] = useState(false);
  const panelId = useId();
  const statusId = useId();
  const failed = run.status === "failed";
  const runId = run.run?.id ?? "";
  const timeline = variant === "timeline";
  const content = (
    <>
      <button
        type="button"
        className={cn(
          "flex w-full min-w-0 cursor-pointer items-center gap-2 text-left outline-none hover:bg-muted/40 focus-visible:ring-2 focus-visible:ring-ring/50",
          timeline ? "rounded-[inherit] px-3 py-[9px]" : "rounded-md px-1 py-1.5",
        )}
        aria-label={rowLabel(run, failed, open)}
        aria-describedby={timeline ? statusId : undefined}
        aria-expanded={failed ? open : undefined}
        aria-controls={failed ? panelId : undefined}
        onClick={() => (failed ? setOpen((current) => !current) : taskRuns?.openRun(runId))}
        data-testid={`task-run-row-${runId}`}
      >
        <PlainStatusGlyph status={taskRunPhaseStatus(run.status)} />
        <span
          className={cn("min-w-0 shrink truncate font-medium text-foreground", timeline ? STAGE_TITLE : "text-[13px]")}
        >
          {run.automationName}
        </span>
        <span className={cn(META_TEXT_CLASSNAME, "min-w-0 shrink-[2] truncate")}>
          {taskRunEventLabel(run)} · {stageRunTime(run.run?.createdAt, true)}
        </span>
        <span
          id={statusId}
          className={cn(META_TEXT_CLASSNAME, "ml-auto shrink-0", statusTextClassName(run.status))}
          data-testid="task-run-status"
        >
          {taskRunStatusLabel(run.status, variant)}
          {timeline ? <TaskRunDuration run={run} /> : null}
        </span>
        <ChevronRight
          className={cn("size-4 shrink-0 text-muted-foreground transition-transform duration-200", open && "rotate-90")}
          aria-hidden
        />
      </button>
      {failed && open ? (
        <div className={cn(timeline ? "px-3 pb-2" : "mt-1 mb-2 pl-6")}>
          <TaskRunFailure id={panelId} run={run} />
        </div>
      ) : null}
    </>
  );
  return timeline ? (
    <Frame variant="default" spacing="sm" stacked dense className={STAGE_CARD} data-testid="task-run-timeline-row">
      {content}
    </Frame>
  ) : (
    <div data-testid="task-run-chat-row">{content}</div>
  );
}

export function TaskRunRows({ runs, variant }: { runs: FactoriesFactoryStageRun[]; variant: TaskRunVariant }) {
  if (runs.length === 0) return null;
  return (
    <div
      className={cn("flex flex-col", variant === "chat" ? "my-2 gap-0.5" : "gap-3")}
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
