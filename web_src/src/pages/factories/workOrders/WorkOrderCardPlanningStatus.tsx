import { cn } from "@/lib/utils";
import { Bot, Clock } from "lucide-react";
import { workOrderChipStyle } from "../lib/workOrderAttention";

export function WorkOrderCardPlanningStatus({
  state,
  blockedByParallelismLimit,
  stageRunDesign,
}: {
  state?: string;
  blockedByParallelismLimit?: boolean;
  stageRunDesign: boolean;
}) {
  if (state !== "pending" && state !== "queued" && state !== "running") {
    return null;
  }
  const queued = state === "queued" || state === "pending";
  const atParallelismLimit = state === "pending" && blockedByParallelismLimit;
  const chip = workOrderChipStyle(stageRunDesign);
  const Icon = queued ? Clock : Bot;

  return (
    <div className={cn("space-y-1", stageRunDesign ? "mt-px" : "mt-1.5")} role="status" aria-label="Planning status">
      <span className={cn(chip.base, queued ? chip.tone.amber : chip.tone.blue)}>
        {stageRunDesign ? null : <Icon className="size-3 shrink-0" aria-hidden />}
        {queued ? "Queued for planning" : "Planning"}
      </span>
      {queued ? (
        <div className="text-[11px] leading-4 text-muted-foreground">
          {atParallelismLimit ? <p>Parallelism limit reached.</p> : null}
          <p>
            {atParallelismLimit
              ? "Starts automatically when a slot is free."
              : state === "pending"
                ? "Waiting for scheduling."
                : "Starts automatically when a runner is available."}
          </p>
        </div>
      ) : null}
    </div>
  );
}

export function WorkOrderAgentQuestionChip({ entryId, stageRunDesign }: { entryId: string; stageRunDesign: boolean }) {
  const chip = workOrderChipStyle(stageRunDesign);
  return (
    <span
      className={cn(chip.base, chip.tone.blue)}
      data-testid={`work-order-card-agent-question-${entryId}`}
      title="Agent question"
    >
      {stageRunDesign ? null : <Bot className="size-3 shrink-0" aria-hidden />}
      <span className="truncate">Agent question</span>
    </span>
  );
}
