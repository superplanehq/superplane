import { ArrowUpRight, Check } from "lucide-react";
import { cn } from "@/lib/utils";
import { stageRunTime } from "../../../lib/stageRunPresentation";
import { STAGE_TONE } from "../redesign/stageBoardTone";
import { useTaskRunsContext } from "./taskRunsContext";

/** The GitHub comment that a Backlog automation posted on the source issue. */
export function TaskRunAcknowledgment() {
  const run = useTaskRunsContext()?.acknowledgment;
  if (!run?.githubCommentUrl) return null;
  return (
    <div
      className="mb-3 flex min-w-0 items-center gap-1.5 px-1 text-[12px] text-muted-foreground"
      data-testid="task-run-acknowledgment"
    >
      <Check className={cn("size-3.5 shrink-0 stroke-[2.5]", STAGE_TONE.passedIcon)} aria-hidden />
      <span className="truncate font-medium text-foreground">Posted comment on GitHub</span>
      <span className="shrink-0 tabular-nums">{stageRunTime(run.githubCommentAt)}</span>
      <a
        href={run.githubCommentUrl}
        target="_blank"
        rel="noreferrer"
        className={cn(
          "ml-auto inline-flex shrink-0 items-center gap-0.5 font-medium underline-offset-2 hover:underline",
          STAGE_TONE.link,
        )}
      >
        View comment
        <ArrowUpRight className="size-3" aria-hidden />
        <span className="sr-only">(opens GitHub in a new tab)</span>
      </a>
    </div>
  );
}
