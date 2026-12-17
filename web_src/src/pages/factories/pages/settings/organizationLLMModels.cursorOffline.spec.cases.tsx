import { act, screen, waitFor } from "@testing-library/react";
import { onlineManager, QueryClient } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "bun:test";
import { meCancelCursorConnection, meDescribeCursorConnection, meStartCursorConnection } from "@/api-client";
import { renderPage } from "./organizationLLMModels.spec.render";

export function cursorOfflineCleanupCases(enableCursor: () => void) {
  it.each([true, false])(
    "cleans up a lost Start after going offline (reconnected before unmount: %s)",
    async (reconnect) => {
      enableCursor();
      let attemptId: string | undefined;
      const status = () =>
        ({
          data: { connection: { status: attemptId ? "pending" : "disconnected", available: true, attemptId } },
        }) as never;
      vi.mocked(meDescribeCursorConnection).mockImplementation(async () => status());
      vi.mocked(meStartCursorConnection).mockImplementation(async (options) => {
        attemptId = options?.body?.attemptId;
        onlineManager.setOnline(false);
        throw new TypeError("Connection lost");
      });
      vi.mocked(meCancelCursorConnection)
        .mockReset()
        .mockImplementation(async () => {
          attemptId = undefined;
          return status();
        });
      const client = new QueryClient();
      const user = userEvent.setup();
      const openSetup = async () => {
        const view = renderPage("AGENT_HARNESS_SUPERPLANE", false, client);
        await user.click(await screen.findByRole("button", { name: "Change model source" }));
        await user.click(screen.getByRole("button", { name: "Select Grok Build subscriptions" }));
        await user.click(await screen.findByRole("button", { name: "Connect Grok Build" }));
        return view;
      };
      try {
        const view = await openSetup();
        await user.click(await screen.findByRole("button", { name: "Sign in to Grok Build" }));
        expect(await screen.findByRole("alert")).toBeVisible();
        const abandonedId = attemptId;
        if (reconnect) act(() => onlineManager.setOnline(true));
        view.unmount();
        if (!reconnect) {
          expect(meCancelCursorConnection).not.toHaveBeenCalled();
          act(() => onlineManager.setOnline(true));
          await openSetup();
          await user.click(await screen.findByRole("button", { name: "Cancel sign-in" }));
        }
        await waitFor(() => expect(meCancelCursorConnection).toHaveBeenCalledTimes(1));
        expect(vi.mocked(meCancelCursorConnection).mock.calls[0][0]?.body?.attemptId).toBe(abandonedId);
      } finally {
        act(() => onlineManager.setOnline(true));
      }
    },
  );
}
