import type { FactoriesTaskLabel, FactoriesWorkOrderEvent } from "@/api-client";

export const MAX_TASK_LABELS = 20;

export function visibleTaskEvents(events: FactoriesWorkOrderEvent[], showLabels: boolean) {
  return showLabels ? events : events.filter((event) => event.type !== "order.labels.updated");
}

export function taskLabelNames(labels: FactoriesTaskLabel[] = []) {
  return labels.flatMap(({ name }) => (name ? [name] : []));
}

// Fold each character separately so final sigma and multi-character forms such as ß
// compare like the server's Unicode fold. Dotless i must stay distinct from ASCII i.
function labelKey(name: string) {
  return Array.from(name, (char) => (char === "ı" ? char : char.toLowerCase().toUpperCase().toLowerCase()))
    .join("")
    .normalize("NFC");
}

export function taskLabelOptions(search: string, selected: string[], catalog?: FactoriesTaskLabel[]) {
  const candidate = search.trim().replace(/\s+/gu, " ").normalize("NFC");
  const query = labelKey(candidate);
  const options = new Map<string, { id?: string; name: string }>();
  for (const { id, name } of catalog ?? []) {
    if (name) options.set(labelKey(name), { id, name });
  }
  for (const name of selected) {
    const key = labelKey(name);
    if (!options.has(key)) options.set(key, { name });
  }
  const matches = [...options].filter(([key]) => key.includes(query));
  const invalid = /\p{Cc}/u.test(search) || [...candidate].length > 64;
  const atLimit = selected.length >= MAX_TASK_LABELS;
  return {
    candidate,
    matches,
    atLimit,
    invalid,
    empty: !options.size && !query,
    canCreate: Boolean(query) && !invalid && !options.has(query) && !atLimit,
  };
}

function describeChanges(verb: string, labels: unknown) {
  if (!Array.isArray(labels)) return "";
  const names = labels.flatMap((item: FactoriesTaskLabel) => (item?.name ? [`“${item.name}”`] : []));
  if (!names.length) return "";
  return `${verb} ${names.length === 1 ? "label" : "labels"} ${names.join(", ")}`;
}

export function describeTaskLabelChange(added: unknown, removed: unknown) {
  return [describeChanges("added", added), describeChanges("removed", removed)].filter(Boolean).join(" and ");
}
