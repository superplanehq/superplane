import type { FactoriesCodexUsageWindow } from "@/api-client";
import { useTimeHasPassed } from "@/hooks/useTimeHasPassed";
import { remainingPercent, usageWindowStatus, windowDurationLabel } from "@/lib/subscriptionUsage";

function useQuotaWindowStatus(window: FactoriesCodexUsageWindow, fallbackLabel: string) {
  const expired = useTimeHasPassed(window.resetsAt);
  const windowLabel = windowDurationLabel(Number(window.windowDurationMins)) ?? fallbackLabel;
  const status = usageWindowStatus(expired, remainingPercent(window.usedPercent));

  return { windowLabel, expired, status };
}

export function CodexQuotaRemaining({ window, label }: { window: FactoriesCodexUsageWindow; label: string }) {
  const { windowLabel, status } = useQuotaWindowStatus(window, label);
  return (
    <div className="flex min-w-0 items-center justify-between gap-2">
      <span className="text-muted-foreground">{windowLabel}</span>
      <span className="shrink-0 font-medium">{status}</span>
    </div>
  );
}

export function CodexQuotaWindow({ window, label }: { window: FactoriesCodexUsageWindow; label: string }) {
  const { windowLabel, expired, status } = useQuotaWindowStatus(window, label);

  return (
    <div className="space-y-1.5">
      <div className="flex justify-between gap-3">
        <span>{windowLabel}</span>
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
