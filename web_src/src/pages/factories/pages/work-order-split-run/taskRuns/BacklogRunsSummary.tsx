import { ChevronRight } from "lucide-react";
import { useEffect, useId, useState, type ReactNode } from "react";
import { Frame, FrameHeader } from "@/components/reui/frame";
import { cn } from "@/lib/utils";
import { stageRunTime } from "../../../lib/stageRunPresentation";
import type { SplitRunPhaseStatus } from "../splitRunMocks";
import { META_TEXT_CLASSNAME } from "../redesign/redesignFormat";
import { PlainStatusGlyph } from "../redesign/redesignShared";
import { STAGE_CARD, STAGE_TITLE } from "../redesign/stageBoardTone";
import { otherRunsLabel } from "./taskRuns";

export type BacklogRunsLead = { name: string; startedAt?: string; status: SplitRunPhaseStatus | "queued" };

/** A finished Backlog as one row: its first run and a count of the rest. */
export function BacklogRunsSummary({
  lead,
  total,
  children,
  reveal,
}: {
  lead: BacklogRunsLead;
  total: number;
  children: ReactNode;
  reveal?: boolean;
}) {
  const [open, setOpen] = useState(false);
  useEffect(() => {
    if (reveal) setOpen(true);
  }, [reveal]);
  const expanded = open || reveal === true;
  const listId = useId();
  const others = total - 1;
  return (
    <>
      <Frame variant="default" spacing="sm" stacked dense className={STAGE_CARD}>
        <FrameHeader className="p-0">
          <button
            type="button"
            className="flex w-full min-w-0 cursor-pointer items-center gap-2 rounded-[inherit] px-3 py-[9px] text-left outline-none focus-visible:ring-2 focus-visible:ring-ring/50"
            aria-expanded={expanded}
            aria-controls={listId}
            onClick={() => setOpen((current) => !current)}
            data-testid="backlog-runs-summary"
          >
            <PlainStatusGlyph status={lead.status} />
            <span className={cn("min-w-0 truncate font-medium text-foreground", STAGE_TITLE)}>
              {lead.name}
              {others > 0 ? (
                <>
                  <span className="mx-2">·</span>
                  {otherRunsLabel(others)}
                </>
              ) : null}
            </span>
            <span className={cn(META_TEXT_CLASSNAME, "ml-auto shrink-0")}>{stageRunTime(lead.startedAt)}</span>
            <ChevronRight
              className={cn(
                "size-4 shrink-0 text-muted-foreground transition-transform duration-200",
                expanded && "rotate-90",
              )}
              aria-hidden
            />
          </button>
        </FrameHeader>
      </Frame>
      <div id={listId} hidden={!expanded} className="flex flex-col gap-3">
        {expanded ? children : null}
      </div>
    </>
  );
}
