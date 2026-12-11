import type { FactoriesClaudeUsageWindow } from "@/api-client";
import { useTimeHasPassed } from "@/hooks/useTimeHasPassed";

function useClaudeWindowStatus(window: FactoriesClaudeUsageWindow) {
  const expired = useTimeHasPassed(window.resetsAt);
  const label = window.label || (window.id === "seven_day" ? "Weekly limit" : "5-hour limit");
  const remaining =
    window.usedPercent === undefined ? undefined : Math.max(0, Math.min(100, Math.round(100 - window.usedPercent)));
  const status = expired ? "Update needed" : remaining === undefined ? "Usage unavailable" : `${remaining}% remaining`;
  return { label, expired, status };
}

export function ClaudeQuotaRemaining({ window }: { window: FactoriesClaudeUsageWindow }) {
  const { label, status } = useClaudeWindowStatus(window);
  return (
    <div className="flex min-w-0 items-center justify-between gap-2">
      <span className="text-muted-foreground">{label}</span>
      <span className="shrink-0 font-medium">{status}</span>
    </div>
  );
}

export function ClaudeQuotaWindow({ window }: { window: FactoriesClaudeUsageWindow }) {
  const { label, expired, status } = useClaudeWindowStatus(window);
  return (
    <div className="space-y-1.5">
      <div className="flex justify-between gap-3">
        <span>{label}</span>
        <span className="font-medium">{status}</span>
      </div>
      {window.resetsAt ? (
        <p className="text-[12px] text-muted-foreground">
          {expired ? "Reset time passed" : "Resets"}: {new Date(window.resetsAt).toLocaleString()}
        </p>
      ) : null}
    </div>
  );
}
