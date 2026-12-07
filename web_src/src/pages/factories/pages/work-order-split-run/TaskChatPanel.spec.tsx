import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "bun:test";

import type * as ApiClient from "@/api-client";
import { unmockedSrc } from "@/test/unmockedModule";

import { TaskChatPanel } from "./TaskChatPanel";

const runningChat = {
  id: "chat-1",
  state: "running",
  actionsEnabled: true,
  readOnly: false,
  messages: [
    {
      id: "action-1",
      kind: "action",
      text: "Start Implement",
      dataJson: JSON.stringify({
        state: "running",
        type: "start_automation",
        run_id: "run-9",
        canvas_id: "canvas-implement",
      }),
    },
  ],
};

const { cancelRunMock, stopAssistantMock } = vi.hoisted(() => ({
  cancelRunMock: vi.fn(),
  stopAssistantMock: vi.fn(),
}));

vi.mock("@/api-client", () => {
  const actual = unmockedSrc<typeof ApiClient>("api-client");
  return {
    ...actual,
    canvasesCancelRun: (...args: unknown[]) => cancelRunMock(...args),
    factoriesStopTaskChatAssistant: (...args: unknown[]) => stopAssistantMock(...args),
    factoriesGetTaskChat: async () => ({
      data: {
        chat:
          cancelRunMock.mock.calls.length > 0
            ? {
                ...runningChat,
                messages: [
                  {
                    ...runningChat.messages[0],
                    dataJson: JSON.stringify({
                      state: "cancelled",
                      type: "start_automation",
                      run_id: "run-9",
                      canvas_id: "canvas-implement",
                    }),
                  },
                ],
              }
            : runningChat,
      },
    }),
  };
});

function renderPanel() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  );
  return render(
    <TaskChatPanel organizationId="org-1" factoryId="factory-1" workOrderId="order-1" canUpdate />,
    { wrapper },
  );
}

describe("TaskChatPanel", () => {
  beforeEach(() => {
    cancelRunMock.mockReset().mockResolvedValue({});
    stopAssistantMock.mockReset().mockResolvedValue({ data: { chat: { id: "chat-1", messages: [] } } });
  });

  it("stops the action run and leaves the assistant running", async () => {
    const user = userEvent.setup();
    renderPanel();

    await user.click(await screen.findByRole("button", { name: "Stop" }));

    await waitFor(() => {
      expect(cancelRunMock).toHaveBeenCalledWith(
        expect.objectContaining({
          path: { canvasId: "canvas-implement", runId: "run-9" },
        }),
      );
    });
    expect(stopAssistantMock).not.toHaveBeenCalled();
    expect(await screen.findByText("This action stopped.")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: "Stop the assistant" }));
    expect(stopAssistantMock).toHaveBeenCalledTimes(1);
  });
});
