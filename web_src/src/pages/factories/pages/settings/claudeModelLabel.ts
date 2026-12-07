const ALIAS_LABELS: Record<string, string> = {
  sonnet: "Claude Sonnet",
  opus: "Claude Opus",
  haiku: "Claude Haiku",
};

/** Claude Code aliases follow the newest model of each family. */
export function claudeModelLabel(id: string): string {
  const alias = ALIAS_LABELS[id];
  if (alias) return id === "sonnet" ? `${alias} (default)` : alias;
  return id;
}
