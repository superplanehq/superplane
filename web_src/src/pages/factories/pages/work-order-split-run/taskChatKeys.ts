/** Enter sends the message, as in the planning composer. Shift+Enter adds a new line. */
export function isSubmitShortcut(event: {
  key: string;
  shiftKey?: boolean;
  nativeEvent?: { isComposing?: boolean };
}): boolean {
  if (event.key !== "Enter" || event.nativeEvent?.isComposing) return false;
  return !event.shiftKey;
}
