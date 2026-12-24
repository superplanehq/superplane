import { TeamUpgradeAction } from "@/pages/organization/settings/TeamUpgradeAction";
import { cn } from "@/lib/utils";
import { WORK_ORDER_CHIP_CLASSNAME, WORK_ORDER_CHIP_TONE } from "../lib/workOrderAttention";

export function WorkOrderCardPlanningStatus({
  organizationId,
  state,
  blockedByParallelismLimit,
}: {
  organizationId: string;
  state?: string;
  blockedByParallelismLimit?: boolean;
}) {
  if (state !== "pending" && state !== "queued" && state !== "running") {
    return null;
  }
  const queued = state === "queued" || state === "pending";
  const atParallelismLimit = state === "pending" && blockedByParallelismLimit;

  return (
    <div className="mt-px space-y-1" role="status" aria-label="Planning status">
      <span className={cn(WORK_ORDER_CHIP_CLASSNAME, queued ? WORK_ORDER_CHIP_TONE.amber : WORK_ORDER_CHIP_TONE.blue)}>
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
          {atParallelismLimit && (
            <TeamUpgradeAction organizationId={organizationId} feature="parallelism" label="Increase task capacity" />
          )}
        </div>
      ) : null}
    </div>
  );
}

/** The task chat assistant works on its turn. The list sets it only with the task chat feature. */
export function WorkOrderAssistantWorkingChip({ entryId }: { entryId: string }) {
  return (
    <span
      className={cn(WORK_ORDER_CHIP_CLASSNAME, WORK_ORDER_CHIP_TONE.blue, "gap-1.5")}
      data-testid={`work-order-card-assistant-working-${entryId}`}
      role="status"
    >
      <span className="relative flex size-1.5 shrink-0" aria-hidden>
        <span className="absolute inline-flex size-full animate-ping rounded-full bg-current opacity-60" />
        <span className="relative inline-flex size-1.5 rounded-full bg-current" />
      </span>
      <span className="truncate">Assistant working</span>
    </span>
  );
}

export function WorkOrderAgentQuestionChip({ entryId }: { entryId: string }) {
  return (
    <span
      className={cn(WORK_ORDER_CHIP_CLASSNAME, WORK_ORDER_CHIP_TONE.blue)}
      data-testid={`work-order-card-agent-question-${entryId}`}
      title="Agent question"
    >
      <span className="truncate">Agent question</span>
    </span>
  );
}
