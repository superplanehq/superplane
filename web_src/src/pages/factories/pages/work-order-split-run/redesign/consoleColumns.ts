const CONSOLE_COLUMNS = [
  { id: "backlog", title: "Backlog" },
  { id: "implement", title: "Implement" },
  { id: "verify", title: "Verify" },
  { id: "done", title: "Done" },
] as const;

/** The line's stage columns, or the fixed columns when the line has none. */
export function consoleColumnList(stageColumns?: Array<{ id: string; title: string }>) {
  return stageColumns?.length ? stageColumns : [...CONSOLE_COLUMNS];
}
