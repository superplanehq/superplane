import { MarkdownContent } from "@/pages/app/Markdown";
import { cn } from "@/lib/utils";

import {
  WORK_ORDER_ATTENTION_CHIP_CLASSNAME,
  WORK_ORDER_ATTENTION_ICON,
  WORK_ORDER_ATTENTION_LABEL,
  WORK_ORDER_CHIP_CLASSNAME,
  type WorkOrderAttentionReason,
} from "../lib/workOrderAttention";

const CHIP_MARKDOWN_LINK =
  "pointer-events-auto relative z-10 font-semibold text-current !underline !decoration-current underline-offset-2";

export function WorkOrderAttentionChip({
  reason,
  label,
  className,
}: {
  reason: WorkOrderAttentionReason;
  label?: string;
  className?: string;
}) {
  const Icon = WORK_ORDER_ATTENTION_ICON[reason];
  const text = label?.trim() || WORK_ORDER_ATTENTION_LABEL[reason];
  const inProgress = reason === "feedback" || reason === "checks";
  return (
    <span
      className={cn(WORK_ORDER_CHIP_CLASSNAME, WORK_ORDER_ATTENTION_CHIP_CLASSNAME[reason], className)}
      title={plainChipLabel(text)}
    >
      {inProgress ? <Icon className="size-3 shrink-0 animate-spin" aria-hidden /> : null}
      <MarkdownContent
        content={text}
        variant="workspace"
        openLinksInNewTab
        linkClassName={CHIP_MARKDOWN_LINK}
        className="min-w-0 truncate text-xs leading-5 text-current [&_p]:m-0 [&_p]:inline"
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
