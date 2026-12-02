import { ChevronRight } from "lucide-react";
import { useId, useState } from "react";
import type { FactoriesFactoryStageRun } from "@/api-client";
import { Frame, FrameHeader, FramePanel } from "@/components/reui/frame";
import { cn } from "@/lib/utils";
import { stageRunTime } from "../../../lib/stageRunPresentation";
import { META_TEXT_CLASSNAME } from "../redesign/redesignFormat";
import { StageStatusGlyph } from "../redesign/redesignShared";
import { TaskRunFailure } from "./TaskRunFailure";
import { taskRunEventLabel, taskRunPhaseStatus, taskRunStatusLabel, type TaskRunVariant } from "./taskRuns";
import { useTaskRunsContext } from "./taskRunsContext";

const STATUS_TEXT_CLASSNAME: Record<string, string> = {
  queued: "text-blue-700 dark:text-blue-300",
  running: "text-blue-700 dark:text-blue-300",
  cancelling: "text-blue-700 dark:text-blue-300",
  completed: "text-emerald-700 dark:text-emerald-300",
  failed: "text-red-700 dark:text-red-300",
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
  const header = (
    <button
      type="button"
      className={cn(
        "flex w-full min-w-0 cursor-pointer items-center gap-2 text-left outline-none focus-visible:ring-2 focus-visible:ring-ring/50",
        variant === "timeline" ? "rounded-[inherit] px-3 py-2" : "rounded-md px-1 py-1.5 hover:bg-muted/60",
      )}
      aria-label={rowLabel(run, failed, open)}
      aria-expanded={failed ? open : undefined}
      aria-controls={failed ? panelId : undefined}
      onClick={() => (failed ? setOpen((current) => !current) : taskRuns?.openRun(runId))}
      data-testid={`task-run-row-${runId}`}
    >
      <StageStatusGlyph status={taskRunPhaseStatus(run.status)} />
      <span className="min-w-0 shrink truncate text-[13px] font-medium text-foreground">{run.automationName}</span>
      <span className={cn(META_TEXT_CLASSNAME, "min-w-0 shrink-[2] truncate")}>
        {taskRunEventLabel(run)} · {stageRunTime(run.run?.createdAt, true)}
      </span>
      <span
        className={cn("ml-auto shrink-0 text-[12px] font-medium", statusTextClassName(run.status))}
        data-testid="task-run-status"
      >
        {taskRunStatusLabel(run.status, variant)}
      </span>
      <ChevronRight
        className={cn("size-4 shrink-0 text-muted-foreground transition-transform duration-200", open && "rotate-90")}
        aria-hidden
      />
    </button>
  );
  const failure = failed && open ? <TaskRunFailure id={panelId} run={run} /> : null;
  if (variant === "chat") {
    return (
      <div data-testid="task-run-chat-row">
        {header}
        {failure ? <div className="mt-1 mb-2 pl-6">{failure}</div> : null}
      </div>
    );
  }
  return (
    <Frame variant="default" spacing="sm" stacked dense className="[--frame-radius:var(--radius-lg)]">
      <FrameHeader className="p-0">{header}</FrameHeader>
      {failure ? <FramePanel className="p-0">{failure}</FramePanel> : null}
    </Frame>
  );
}

export function TaskRunRows({ runs, variant }: { runs: FactoriesFactoryStageRun[]; variant: TaskRunVariant }) {
  if (runs.length === 0) return null;
  return (
    <div
      className={cn("flex flex-col", variant === "timeline" ? "gap-3" : "my-2 gap-0.5")}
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
