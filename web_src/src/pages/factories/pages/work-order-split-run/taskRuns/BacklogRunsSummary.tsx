import { ChevronRight } from "lucide-react";
import { useId, useState, type ReactNode } from "react";
import { Frame, FrameHeader } from "@/components/reui/frame";
import { cn } from "@/lib/utils";
import { stageRunTime } from "../../../lib/stageRunPresentation";
import type { SplitRunPhaseStatus } from "../splitRunMocks";
import { META_TEXT_CLASSNAME } from "../redesign/redesignFormat";
import { StageStatusGlyph } from "../redesign/redesignShared";
import { otherRunsLabel } from "./taskRuns";

export type BacklogRunsLead = { name: string; startedAt?: string; status: SplitRunPhaseStatus | "queued" };

/** A finished Backlog as one row: its first run and a count of the rest. */
export function BacklogRunsSummary({
  lead,
  total,
  children,
}: {
  lead: BacklogRunsLead;
  total: number;
  children: ReactNode;
}) {
  const [open, setOpen] = useState(false);
  const listId = useId();
  const others = total - 1;
  return (
    <>
      <Frame variant="default" spacing="sm" stacked dense className="[--frame-radius:var(--radius-lg)]">
        <FrameHeader className="p-0">
          <button
            type="button"
            className="flex w-full min-w-0 cursor-pointer items-center gap-2 rounded-[inherit] px-3 py-2 text-left outline-none focus-visible:ring-2 focus-visible:ring-ring/50"
            aria-expanded={open}
            aria-controls={listId}
            onClick={() => setOpen((current) => !current)}
            data-testid="backlog-runs-summary"
          >
            <StageStatusGlyph status={lead.status} />
            <span className="min-w-0 truncate text-[13px] font-medium text-foreground">
              {lead.name}
              {others > 0 ? (
                <span className="font-normal text-muted-foreground"> · {otherRunsLabel(others)}</span>
              ) : null}
            </span>
            <span className={cn(META_TEXT_CLASSNAME, "ml-auto shrink-0")}>{stageRunTime(lead.startedAt)}</span>
            <ChevronRight
              className={cn(
                "size-4 shrink-0 text-muted-foreground transition-transform duration-200",
                open && "rotate-90",
              )}
              aria-hidden
            />
          </button>
        </FrameHeader>
      </Frame>
      <div id={listId} hidden={!open} className="flex flex-col gap-3">
        {open ? children : null}
      </div>
    </>
  );
}
