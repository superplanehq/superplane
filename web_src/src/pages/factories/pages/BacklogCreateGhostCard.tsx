import { PermissionTooltip } from "@/components/PermissionGate";
import { cn } from "@/lib/utils";
import { Plus } from "lucide-react";

import { BACKLOG_CREATE_COPY } from "./backlogIntakeItems";

export function CreateGhostCard({
  canAdd,
  atCapacity,
  open = false,
}: {
  canAdd: boolean;
  atCapacity: boolean;
  open?: boolean;
}) {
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
          "flex h-[37px] border border-dashed border-[var(--stage-run-border,var(--border))] hover:border-foreground/40",
          open && "border-foreground/40 bg-muted/70 text-foreground",
        )}
      >
        <Plus className="size-3.5" aria-hidden />
        {BACKLOG_CREATE_COPY.createWorkOrder}
      </button>
    </PermissionTooltip>
  );
}
