import { vi } from "bun:test";

/** A `useTaskChat` module mock for an idle chat with no messages. */
export function idleTaskChatModule() {
  return {
    useTaskChat: () => ({
      chat: { state: "idle", messages: [], actionsEnabled: true, readOnly: false },
      isLoading: false,
      errorMessage: "",
      busy: false,
      send: vi.fn(),
      answer: vi.fn(),
      confirm: vi.fn(),
      reject: vi.fn(),
    }),
  };
}
