import type { MeDescribeCursorUsageResponse } from "@/api-client";

const FIVE_HOUR_MINUTES = 300;
const WEEKLY_MINUTES = 10080;

/** Percent of a limit window that is left, from 0 to 100. */
export function remainingPercent(usedPercent: number | undefined): number | undefined {
  return usedPercent === undefined ? undefined : Math.max(0, Math.min(100, 100 - usedPercent));
}

/** Status text for one limit window. */
export function usageWindowStatus(expired: boolean, remaining: number | undefined): string {
  if (expired) return "Update needed";
  return remaining === undefined ? "Usage unavailable" : `${remaining}% remaining`;
}

/** Existing label for a Codex window of a given length, for example "2-day window". */
export function windowDurationLabel(minutes: number): string | undefined {
  if (!(minutes > 0)) return undefined;
  if (minutes % 1440 === 0) return `${minutes / 1440}-day window`;
  if (minutes % 60 === 0) return `${minutes / 60}-hour window`;
  return `${minutes}-minute window`;
}

/** Short label for the two standard windows. Other windows have no short label. */
export function standardWindowLabel({ id, minutes }: { id?: string; minutes?: number }): string | undefined {
  if (id === "five_hour" || minutes === FIVE_HOUR_MINUTES) return "5-hour";
  if (id === "seven_day" || minutes === WEEKLY_MINUTES) return "Weekly";
  return undefined;
}

/** Time left until a reset, for example "2h 15m". */
export function formatTimeUntil(resetsAt: string | undefined, now = Date.now()): string | undefined {
  if (!resetsAt) return undefined;
  const deadline = new Date(resetsAt).getTime();
  if (!Number.isFinite(deadline)) return undefined;
  const totalMinutes = Math.max(0, Math.ceil((deadline - now) / 60_000));
  const days = Math.floor(totalMinutes / 1440);
  const hours = Math.floor((totalMinutes % 1440) / 60);
  const minutes = totalMinutes % 60;
  if (days > 0) return `${days}d ${hours}h`;
  if (hours > 0) return `${hours}h ${minutes}m`;
  return `${minutes}m`;
}

/**
 * The icon shows only for a connection that loaded without error and is ready.
 * Unknown, loading, failed, pending, reconnect, ineligible, and held connections hide it.
 */
export function subscriptionUsageVisible(
  query: { isSuccess: boolean; isError: boolean },
  connectionReady: boolean,
): boolean {
  return query.isSuccess && !query.isError && connectionReady;
}

export function cursorUsageRows(usage: MeDescribeCursorUsageResponse) {
  const { planPeriodEnd: resetsAt, grokModelsUsedPercent, otherModelsUsedPercent, planUsedPercent } = usage;
  if (!resetsAt) return [];

  const modelRows = [
    { key: "grok", label: "Grok Models", usedPercent: grokModelsUsedPercent },
    { key: "other", label: "Other Models", usedPercent: otherModelsUsedPercent },
  ].flatMap(({ usedPercent, ...row }) => (usedPercent == null ? [] : [{ ...row, usedPercent, resetsAt }]));
  if (modelRows.length) return modelRows;

  // Older snapshots and some plans only have an overall reading.
  if (planUsedPercent == null) return [];
  return [{ key: "plan", label: "Grok Build plan", usedPercent: planUsedPercent, resetsAt }];
}
