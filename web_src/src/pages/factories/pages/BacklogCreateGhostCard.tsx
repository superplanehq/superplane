import { PermissionTooltip } from "@/components/PermissionGate";
import { cn } from "@/lib/utils";
import { Plus } from "lucide-react";

import { BACKLOG_CREATE_COPY } from "./backlogIntakeItems";
import { useStageRuns } from "./stageRuns/stageRunsContext";

function GhostCardOutline() {
  return (
    <svg
      className="pointer-events-none absolute inset-0 size-full text-border transition-colors group-hover/create-ghost:text-foreground/40 group-data-[open]/create-ghost:text-foreground/40"
      aria-hidden
    >
      <rect
        x="1"
        y="1"
        width="calc(100% - 2px)"
        height="calc(100% - 2px)"
        rx="6"
        fill="none"
        stroke="currentColor"
        strokeWidth="2"
        strokeDasharray="12 8"
        strokeLinecap="round"
        vectorEffect="non-scaling-stroke"
      />
    </svg>
  );
}

export function CreateGhostCard({
  canAdd,
  atCapacity,
  open = false,
}: {
  canAdd: boolean;
  atCapacity: boolean;
  open?: boolean;
}) {
  const stageRuns = useStageRuns();
  return (
    <PermissionTooltip allowed={canAdd} message="You do not have permission to create tasks." className="w-full">
      <button
        type="button"
        disabled={!canAdd}
        aria-label={BACKLOG_CREATE_COPY.createWorkOrder}
        title={atCapacity ? "The backlog is full." : BACKLOG_CREATE_COPY.createWorkOrder}
        data-testid="lines-backlog-create-ghost"
        data-open={open ? "true" : undefined}
        className={cn(
          "w-full items-center justify-center gap-1.5 rounded-md px-2.5 text-[13px] text-muted-foreground transition-colors hover:bg-muted/70 hover:text-foreground disabled:pointer-events-none disabled:opacity-60",
          stageRuns
            ? "flex h-[37px] border border-dashed border-[var(--stage-run-border,var(--border))] hover:border-foreground/40"
            : "group/create-ghost relative flex min-h-[4.5rem] flex-col bg-muted/40 py-5 font-medium tracking-[-0.01em]",
          open && "bg-muted/70 text-foreground",
          open && stageRuns && "border-foreground/40",
        )}
      >
        {stageRuns ? null : <GhostCardOutline />}
        <Plus className={stageRuns ? "size-3.5" : "size-4"} aria-hidden />
        {BACKLOG_CREATE_COPY.createWorkOrder}
      </button>
    </PermissionTooltip>
  );
}
