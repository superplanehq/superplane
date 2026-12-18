/** Short time for a chat line: the time today, or the date and time on other days. */
export function taskChatShortTime(createdAt?: string): string {
  const date = parseTime(createdAt);
  if (!date) return "";
  const sameDay = date.toDateString() === new Date().toDateString();
  return sameDay
    ? date.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })
    : date.toLocaleString([], { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
}

/** Full date and time, for a title or a datetime attribute. */
export function taskChatFullTime(createdAt?: string): string | undefined {
  return parseTime(createdAt)?.toLocaleString();
}

function parseTime(createdAt?: string): Date | null {
  if (!createdAt) return null;
  const date = new Date(createdAt);
  return Number.isNaN(date.getTime()) ? null : date;
}
