import type { ConfigurationCursorVariant } from "@/api-client";

const labels = new Map([
  ["fast", "Fast"],
  ["context", "Context"],
  ["effort", "Effort"],
  ["reasoning", "Effort"],
  ["reasoning_effort", "Effort"],
  ["thinking", "Thinking"],
  ["optimize_for", "Optimize For"],
]);

function settingLabel(key: string, value: string) {
  if (key === "context") return value.toUpperCase();
  if (value === "true") return "On";
  if (value === "false") return "Off";
  if (value === "balanced") return "Balance";
  if (value === "xhigh" || value === "extra-high") return "Extra High";
  return value.charAt(0).toUpperCase() + value.slice(1);
}

// Fall back to the native variant list if single-setting changes would hide a choice.
function allReachable(choices: URLSearchParams[], keys: string[]) {
  const reached = new Set([choices[0]]);
  for (const current of reached) {
    for (const next of choices) {
      if (reached.has(next)) continue;
      if (keys.filter((key) => current.get(key) !== next.get(key)).length === 1) reached.add(next);
    }
  }
  return reached.size === choices.length;
}

export function cursorModelSettings(variants: ConfigurationCursorVariant[] | undefined, selected?: string) {
  const value = selected || variants?.find((variant) => variant.isDefault)?.id;
  if (!value || !variants) return;
  const choices = variants.map(({ id = "" }) => {
    const params = new URLSearchParams(id);
    // Cursor adds maxMode to some context and speed combinations. Keep
    // it in the request ID, but do not treat it as a separate control.
    params.delete("maxMode");
    params.sort();
    return { id, params };
  });
  const active = choices.find((choice) => choice.id === value)?.params;
  if (!active) return;
  const keys = [...active.keys()];
  if (!keys.length || keys.some((key) => !labels.has(key))) return;
  const sameSettings = choices.every(
    ({ params }) => params.size === keys.length && keys.every((key) => params.get(key)),
  );
  const distinct = new Set(choices.map(({ params }) => params.toString()));
  const combinations = choices.map(({ params }) => params);
  if (!sameSettings || distinct.size !== choices.length || !allReachable(combinations, keys)) return;

  return [...labels].flatMap(([key, label]) => {
    if (!active.has(key)) return [];
    const options = choices
      .filter(({ params }) => keys.every((other) => other === key || active.get(other) === params.get(other)))
      .map(({ id, params }) => ({ value: id, label: settingLabel(key, params.get(key)!) }));
    return options.length > 1 ? [{ key, label, value, options }] : [];
  });
}

export function cursorModelSuffix(value?: string) {
  if (!value) return "";
  const active = new URLSearchParams(value);
  const mode = [...active.keys()].find((key) => labels.get(key) === "Effort" || key === "optimize_for");
  return [mode && settingLabel(mode, active.get(mode)!), active.get("fast") === "true" && "Fast"]
    .filter(Boolean)
    .join(" ");
}
