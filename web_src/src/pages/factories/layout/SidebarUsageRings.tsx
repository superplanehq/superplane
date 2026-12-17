import { useTimeHasPassed } from "@/hooks/useTimeHasPassed";
import { remainingPercent, usageWindowStatus } from "@/lib/subscriptionUsage";

export interface UsageRingWindow {
  standardLabel?: string;
  usedPercent?: number;
  resetsAt?: string;
}

function UsageRing({
  radius,
  windows = [],
  label,
  fallbackStatus = "Usage unavailable",
}: {
  radius: number;
  windows?: UsageRingWindow[];
  label?: string;
  fallbackStatus?: string;
}) {
  const now = Date.now();
  const hasReset = (window: UsageRingWindow) => Date.parse(window.resetsAt ?? "") <= now;
  // If several accounts report the same window, show the lowest remaining limit.
  const current = windows
    .filter((window) => Number.isFinite(window.usedPercent) && !hasReset(window))
    .sort((a, b) => (b.usedPercent ?? 0) - (a.usedPercent ?? 0))[0];
  const expired = useTimeHasPassed(current?.resetsAt);
  const remaining = expired ? undefined : remainingPercent(current?.usedPercent);
  const status = current
    ? usageWindowStatus(expired, remaining === undefined ? undefined : Math.round(remaining))
    : windows.some(hasReset)
      ? usageWindowStatus(true, undefined)
      : fallbackStatus;

  return (
    <>
      <svg aria-hidden="true" className="absolute inset-0 size-full" viewBox="0 0 36 36" fill="none">
        <circle
          cx="18"
          cy="18"
          r={radius}
          strokeWidth="2"
          strokeDasharray={remaining === undefined ? "3 4" : undefined}
          className="stroke-foreground/20"
        />
        {remaining !== undefined && remaining > 0 ? (
          <circle
            cx="18"
            cy="18"
            r={radius}
            pathLength="100"
            transform="rotate(-90 18 18)"
            strokeWidth="2"
            strokeLinecap="round"
            strokeDasharray={`${remaining} 100`}
            className="stroke-emerald-600 dark:stroke-emerald-400"
          />
        ) : null}
      </svg>
      <span className="sr-only">{label ? `${label} ${status}` : status}</span>
    </>
  );
}

export function SidebarUsageRings({
  descriptionId,
  windows,
  fallbackStatus,
}: {
  descriptionId: string;
  windows: UsageRingWindow[];
  fallbackStatus: string;
}) {
  const weekly = windows.filter((window) => window.standardLabel === "Weekly");
  const fiveHour = windows.filter((window) => window.standardLabel === "5-hour");
  const plan = windows.filter((window) => window.standardLabel === "Plan");

  return (
    <span id={descriptionId} className="pointer-events-none absolute inset-0">
      {weekly.length > 0 && <UsageRing radius={16} windows={weekly} label="Weekly" />}{" "}
      {fiveHour.length > 0 && <UsageRing radius={weekly.length > 0 ? 12 : 16} windows={fiveHour} label="5-hour" />}
      {weekly.length === 0 && fiveHour.length === 0 && (
        <UsageRing
          radius={16}
          windows={plan}
          label={plan.length ? "Plan" : undefined}
          fallbackStatus={fallbackStatus}
        />
      )}
    </span>
  );
}
