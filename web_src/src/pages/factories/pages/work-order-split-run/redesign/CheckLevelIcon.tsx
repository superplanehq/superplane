import { Check, Minus, TriangleAlert, X, type LucideIcon } from "lucide-react";

import { cn } from "@/lib/utils";

import { workOrderCheckLevelLabel, type WorkOrderCheckLevel } from "../../../lib/workOrderChecks";
import { CheckStatusIcon } from "../../../workOrders/CheckStatusIcon";
import { useStageBoardLayout } from "../taskRuns/taskRunsContext";
import { STAGE_TONE } from "./stageBoardTone";

const STAGE_CHECK_GLYPH: Record<WorkOrderCheckLevel, { Icon: LucideIcon; className: string }> = {
  positive: { Icon: Check, className: STAGE_TONE.passedIcon },
  neutral: { Icon: Minus, className: "text-muted-foreground" },
  caution: { Icon: TriangleAlert, className: STAGE_TONE.waiting },
  critical: { Icon: X, className: STAGE_TONE.failed },
};

/** The stage board marks checks with plain glyphs in the status tones, as its run rows do. */
export function CheckLevelIcon({ level, label }: { level: WorkOrderCheckLevel; label?: string }) {
  const name = label ?? workOrderCheckLevelLabel(level);
  if (!useStageBoardLayout()) return <CheckStatusIcon level={level} label={name} className="mt-0.5" />;
  const { Icon, className } = STAGE_CHECK_GLYPH[level];
  return (
    <span className="mt-0.5 flex size-4 shrink-0 items-center justify-center" role="img" aria-label={name}>
      <Icon className={cn("size-3.5 stroke-[2.25]", className)} aria-hidden />
    </span>
  );
}
