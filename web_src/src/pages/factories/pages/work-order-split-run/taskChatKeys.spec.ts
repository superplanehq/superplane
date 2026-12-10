import { describe, expect, it } from "bun:test";

import { isSubmitShortcut } from "./taskChatKeys";

const key = (overrides: Partial<Parameters<typeof isSubmitShortcut>[0]>) => ({
  key: "Enter",
  metaKey: false,
  ctrlKey: false,
  ...overrides,
});

describe("isSubmitShortcut", () => {
  it("sends on Cmd+Enter and Ctrl+Enter", () => {
    expect(isSubmitShortcut(key({ metaKey: true }))).toBe(true);
    expect(isSubmitShortcut(key({ ctrlKey: true }))).toBe(true);
  });

  it("keeps a plain Enter as a new line", () => {
    expect(isSubmitShortcut(key({}))).toBe(false);
    expect(isSubmitShortcut(key({ key: "a", metaKey: true }))).toBe(false);
  });

  it("does not send while an input method composes text", () => {
    expect(isSubmitShortcut(key({ metaKey: true, nativeEvent: { isComposing: true } }))).toBe(false);
  });
});
