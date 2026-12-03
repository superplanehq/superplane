import { FrameTitle } from "@/components/reui/frame";
import { cn, resolveIcon } from "@/lib/utils";
import {
  Check,
  Circle,
  CircleDashed,
  Clock,
  FileText,
  LoaderCircle,
  Pencil,
  Search,
  SquareTerminal,
  Sparkles,
  Wrench,
  X,
  type LucideIcon,
} from "lucide-react";

import { PhaseGlyph } from "../../linePhaseGlyph";
import type { SplitRunPhaseStatus } from "../splitRunMocks";
import { STAGE_TONE } from "./stageBoardTone";
import { useStageBoardLayout } from "../taskRuns/taskRunsContext";

/** Small glyph components shared by the Automations tab redesign variants. */

const PLAIN_STATUS_MARK: Record<SplitRunPhaseStatus | "queued", { icon: LucideIcon; className: string }> = {
  passed: { icon: Check, className: STAGE_TONE.passedIcon },
  failed: { icon: X, className: STAGE_TONE.failed },
  cancelled: { icon: X, className: "text-muted-foreground" },
  running: { icon: LoaderCircle, className: cn("animate-spin", STAGE_TONE.running) },
  waiting: { icon: Clock, className: STAGE_TONE.waiting },
  queued: { icon: CircleDashed, className: "text-muted-foreground" },
  pending: { icon: Circle, className: "text-muted-foreground/40" },
};

/** A status icon without a disk, for rows on the stage board redesign. */
export function PlainStatusGlyph({
  status,
  className,
}: {
  status: SplitRunPhaseStatus | "queued";
  className?: string;
}) {
  const mark = PLAIN_STATUS_MARK[status] ?? PLAIN_STATUS_MARK.pending;
  const Icon = mark.icon;
  return <Icon className={cn("size-3.5 shrink-0", mark.className, className)} aria-hidden />;
}

/** Panel header: status glyph and label. The stage board uses the plain glyph in the status tone. */
export function PanelStatusTitle({ status, label }: { status: SplitRunPhaseStatus | "queued"; label: string }) {
  const stageBoard = useStageBoardLayout();
  return (
    <FrameTitle className={cn("flex items-center gap-2", stageBoard && "text-[15px]")}>
      {stageBoard ? <PlainStatusGlyph status={status} className="size-4" /> : <StaticStatusGlyph status={status} />}
      {label}
    </FrameTitle>
  );
}

export function StageStatusGlyph({
  status,
  className,
}: {
  status: SplitRunPhaseStatus | "queued";
  className?: string;
}) {
  return <PhaseGlyph kind={status} className={className} />;
}

/**
 * Status without motion. A running run reads as a steady dot: the card
 * header glyph is the one spinner on the console.
 */
export function StaticStatusGlyph({
  status,
  className,
}: {
  status: SplitRunPhaseStatus | "queued";
  className?: string;
}) {
  if (status === "running") {
    return (
      <span
        className={cn("size-2 shrink-0 rounded-full bg-[color:var(--status-running-dot)]", className)}
        aria-hidden
      />
    );
  }
  return <StageStatusGlyph status={status} className={className} />;
}

const TOOL_ICONS: Record<string, LucideIcon> = {
  bash: SquareTerminal,
  command_execution: SquareTerminal,
  read: FileText,
  edit: Pencil,
  write: Pencil,
  search: Search,
  grep: Search,
  glob: Search,
  prompt: Sparkles,
};

export function ToolKindIcon({ type, className }: { type: string; className?: string }) {
  const Icon = TOOL_ICONS[type.toLowerCase()] ?? Wrench;
  return <Icon className={cn("size-3.5 shrink-0 text-muted-foreground", className)} aria-hidden />;
}

export function NodeIcon({ iconSlug, className }: { iconSlug?: string; className?: string }) {
  const Icon = resolveIcon(iconSlug ?? "box");
  return <Icon className={cn("size-3.5 shrink-0 text-muted-foreground", className)} aria-hidden />;
}
