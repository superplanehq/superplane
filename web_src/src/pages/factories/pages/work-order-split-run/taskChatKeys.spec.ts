import { describe, expect, it } from "bun:test";

import { isSubmitShortcut } from "./taskChatKeys";

const key = (overrides: Partial<Parameters<typeof isSubmitShortcut>[0]>) => ({
  key: "Enter",
  shiftKey: false,
  ...overrides,
});

describe("isSubmitShortcut", () => {
  it("sends on Enter", () => {
    expect(isSubmitShortcut(key({}))).toBe(true);
  });

  it("keeps Shift+Enter as a new line", () => {
    expect(isSubmitShortcut(key({ shiftKey: true }))).toBe(false);
    expect(isSubmitShortcut(key({ key: "a" }))).toBe(false);
  });

  it("does not send while an input method composes text", () => {
    expect(isSubmitShortcut(key({ nativeEvent: { isComposing: true } }))).toBe(false);
  });
});
