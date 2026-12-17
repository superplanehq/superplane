export const CURSOR_MODEL_GROUPS = { native: "Grok Build Models", other: "Other Models" } as const;

export function cursorModelGroup(id: string) {
  if (id === "auto-smart" || id === "default" || id === "auto") return "";
  return /^(grok|composer)([-.:]|$)/i.test(id) ? CURSOR_MODEL_GROUPS.native : CURSOR_MODEL_GROUPS.other;
}
