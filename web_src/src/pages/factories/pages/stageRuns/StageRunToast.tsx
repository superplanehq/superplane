import { Ban, Check, TriangleAlert, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

export type StageRunToastTone = "success" | "failure" | "cancelled";

const TONES: Record<StageRunToastTone, { className: string; icon: typeof Check }> = {
  success: {
    className:
      "border-[#b6d3bf] bg-[#edf7f0] text-[#17251c] [--toast-icon:#2f7a4c] dark:border-[#56725d] dark:bg-[#25342a] dark:text-[#eff4f0] dark:[--toast-icon:#a5dfbd]",
    icon: Check,
  },
  failure: {
    className:
      "border-[#e8b9b4] bg-[#fdf0ef] text-[#2a1715] [--toast-icon:#b4392d] dark:border-[#6e4640] dark:bg-[#3a2a27] dark:text-[#f8eeec] dark:[--toast-icon:#f5b0a9]",
    icon: TriangleAlert,
  },
  cancelled: {
    className:
      "border-[#cfd6da] bg-[#f3f5f6] text-[#1d2427] [--toast-icon:#55636a] dark:border-[#4a555a] dark:bg-[#252c2f] dark:text-[#eef2f4] dark:[--toast-icon:#c3ccd1]",
    icon: Ban,
  },
};

export function StageRunToast({
  tone,
  title,
  description,
  action,
  onDismiss,
}: {
  tone: StageRunToastTone;
  title: string;
  description?: string;
  action?: { label: string; onClick: () => void };
  onDismiss: () => void;
}) {
  const { className, icon: Icon } = TONES[tone];
  return (
    <div
      role="status"
      className={cn(
        "flex w-[566px] max-w-[calc(100vw-2rem)] items-center gap-3 rounded-lg border py-[13px] pl-4 pr-3.5 shadow-lg",
        className,
      )}
    >
      <Icon className="size-3.5 shrink-0 text-[var(--toast-icon)]" strokeWidth={1.8} aria-hidden />
      <div className="min-w-0 flex-1">
        <p className="truncate text-[13px] font-semibold leading-[18px]">{title}</p>
        {description && <p className="truncate text-xs leading-4 opacity-75">{description}</p>}
      </div>
      {action && (
        <Button
          variant="outline"
          className="h-8 shrink-0 rounded-md border-current/25 bg-transparent px-2.5 text-[13px] font-medium text-inherit hover:bg-current/10 dark:border-[#4a5950] dark:bg-transparent"
          onClick={() => {
            action.onClick();
            onDismiss();
          }}
        >
          {action.label}
        </Button>
      )}
      <Button
        variant="ghost"
        size="icon-xs"
        aria-label="Dismiss"
        className="size-6 shrink-0 text-inherit opacity-75 hover:bg-current/10 hover:opacity-100"
        onClick={onDismiss}
      >
        <X className="size-3.5" aria-hidden />
      </Button>
    </div>
  );
}
