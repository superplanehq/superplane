import { MarkdownContent } from "@/pages/app/Markdown";
import { cn } from "@/lib/utils";

import {
  STAGE_RUN_ATTENTION_CHIP_CLASSNAME,
  WORK_ORDER_ATTENTION_CHIP_CLASSNAME,
  WORK_ORDER_ATTENTION_ICON,
  WORK_ORDER_ATTENTION_LABEL,
  workOrderChipStyle,
  type WorkOrderAttentionReason,
} from "../lib/workOrderAttention";

const CHIP_MARKDOWN_LINK =
  "pointer-events-auto relative z-10 font-semibold text-current !underline !decoration-current underline-offset-2";

export function WorkOrderAttentionChip({
  reason,
  label,
  className,
  stageRunDesign = false,
}: {
  reason: WorkOrderAttentionReason;
  label?: string;
  className?: string;
  stageRunDesign?: boolean;
}) {
  const Icon = WORK_ORDER_ATTENTION_ICON[reason];
  const text = label?.trim() || WORK_ORDER_ATTENTION_LABEL[reason];
  const inProgress = reason === "feedback" || reason === "checks";
  const tone = stageRunDesign ? STAGE_RUN_ATTENTION_CHIP_CLASSNAME : WORK_ORDER_ATTENTION_CHIP_CLASSNAME;
  return (
    <span className={cn(workOrderChipStyle(stageRunDesign).base, tone[reason], className)} title={plainChipLabel(text)}>
      {inProgress || !stageRunDesign ? (
        <Icon className={cn("size-3 shrink-0", inProgress && "animate-spin")} aria-hidden />
      ) : null}
      <MarkdownContent
        content={text}
        variant="workspace"
        openLinksInNewTab
        linkClassName={CHIP_MARKDOWN_LINK}
        className={cn(
          "min-w-0 truncate text-current [&_p]:m-0 [&_p]:inline",
          stageRunDesign ? "text-xs leading-5" : "text-[10px] leading-none",
        )}
      />
    </span>
  );
}

function plainChipLabel(value: string): string {
  return value
    .replace(/\[([^\]]+)\]\([^)]*\)/g, "$1")
    .replace(/\*\*([^*]+)\*\*/g, "$1")
    .replace(/`([^`]+)`/g, "$1")
    .trim();
}
