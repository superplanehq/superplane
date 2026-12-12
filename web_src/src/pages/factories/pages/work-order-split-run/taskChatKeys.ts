/** Cmd+Enter on a Mac, or Ctrl+Enter elsewhere, sends the message. */
export function isSubmitShortcut(event: {
  key: string;
  metaKey: boolean;
  ctrlKey: boolean;
  nativeEvent?: { isComposing?: boolean };
}): boolean {
  if (event.key !== "Enter" || event.nativeEvent?.isComposing) return false;
  return event.metaKey || event.ctrlKey;
}
