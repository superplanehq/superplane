import { formatCompactDuration } from "@/lib/duration";

const dayMs = 86_400_000;
export function offsetDay(day: string, shift: number) {
  return new Date(Date.parse(day) + shift * dayMs).toISOString().slice(0, 10);
}

export const formatCount = new Intl.NumberFormat("en-US").format;
export const formatRate = new Intl.NumberFormat("en-US", { style: "percent", maximumFractionDigits: 1 }).format;
const dollars = new Intl.NumberFormat("en-US", { style: "currency", currency: "USD" });

export function formatSpend(cents: number) {
  return dollars.format(cents / 100);
}

export function mergeDuration(minutes: number) {
  return formatCompactDuration(minutes * 60_000) || "<1m";
}

export function dateLabel(day: string, year = false) {
  return new Date(day).toLocaleDateString("en-US", {
    timeZone: "UTC",
    month: "short",
    day: "numeric",
    year: year ? "numeric" : undefined,
  });
}

export function rangeLabel(start: string, end: string) {
  if (start === end) return dateLabel(start, true);
  return `${dateLabel(start, start.slice(0, 4) !== end.slice(0, 4))} – ${dateLabel(end, true)}`;
}
