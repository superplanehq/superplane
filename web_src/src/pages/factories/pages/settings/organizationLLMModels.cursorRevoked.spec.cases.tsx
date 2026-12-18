import { act, screen, waitFor } from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "bun:test";
import { meCancelCursorConnection, meDescribeCursorConnection, meStartCursorConnection } from "@/api-client";
import { cursorConnectionKey } from "@/hooks/useCursorConnection";
import { modelsPage, renderPage } from "./organizationLLMModels.spec.render";

const connectionKey = cursorConnectionKey("org-1", "me");

function deferred() {
  let resolve = () => {};
  const promise = new Promise<void>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

function mockSignIn(hiddenStart: boolean) {
  let attemptId: string | undefined;
  const status = () =>
    ({ data: { connection: { status: attemptId ? "pending" : "disconnected", available: true, attemptId } } }) as never;
  const start = deferred();
  const cancel = deferred();
  const completeCancellation = () => {
    attemptId = undefined;
    return status();
  };
  vi.mocked(meDescribeCursorConnection).mockImplementation(async () => status());
  vi.mocked(meStartCursorConnection).mockImplementation(async (options) => {
    attemptId = options?.body?.attemptId;
    if (hiddenStart) await start.promise;
    return {
      data: { connection: { status: "pending", available: true, attemptId, loginUrl: "https://cursor.com/login" } },
    } as never;
  });
  vi.mocked(meCancelCursorConnection)
    .mockReset()
    .mockImplementation(async () => completeCancellation())
    .mockImplementationOnce(async () => {
      await cancel.promise;
      if (hiddenStart) throw new TypeError("Connection lost");
      return completeCancellation();
    });
  return { start, cancel, attemptId: () => attemptId };
}

async function openSignIn() {
  const client = new QueryClient();
  const view = renderPage("AGENT_HARNESS_SUPERPLANE", false, client);
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: "Change model source" }));
  await user.click(screen.getByRole("button", { name: "Select Grok Build subscriptions" }));
  await user.click(await screen.findByRole("button", { name: "Connect Grok Build" }));
  await user.click(await screen.findByRole("button", { name: "Sign in to Grok Build" }));
  const rerender = () => view.rerender(modelsPage("AGENT_HARNESS_SUPERPLANE", false, client));
  return { client, view, user, rerender };
}

export function cursorRevokedCleanupCases(enableCursor: () => void, setCursorEnabled: (enabled: boolean) => void) {
  it.each(["Back", "Escape"])("keeps the newer dialog after %s cancellation finishes", async (action) => {
    enableCursor();
    const { cancel } = mockSignIn(false);
    const { client, user, rerender } = await openSignIn();
    await screen.findByRole("button", { name: "Cancel sign-in" });
    if (action === "Back") await user.click(screen.getByRole("button", { name: "Back to owner selection" }));
    else await user.keyboard("{Escape}");
    await waitFor(() => expect(meCancelCursorConnection).toHaveBeenCalledTimes(1));
    setCursorEnabled(false);
    rerender();
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    await user.click(screen.getByRole("button", { name: "Change model source" }));
    await user.click(screen.getByRole("button", { name: "Select ChatGPT subscriptions" }));
    await act(async () => cancel.resolve());
    await waitFor(() => expect(client.isMutating({ mutationKey: connectionKey })).toBe(0));
    expect(screen.getByRole("heading", { name: "Switch to Codex" })).toBeVisible();
  });

  it("retries cleanup on unmount despite a stale disconnected snapshot", async () => {
    enableCursor();
    const { start, cancel, attemptId } = mockSignIn(true);
    const { client, view, rerender } = await openSignIn();
    await waitFor(() => expect(attemptId()).toBeDefined());
    const pendingId = attemptId();
    setCursorEnabled(false);
    rerender();
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    await act(async () => start.resolve());
    await waitFor(() => expect(meCancelCursorConnection).toHaveBeenCalledTimes(1));
    await act(async () => cancel.resolve());
    await screen.findByRole("button", { name: "Retry cancellation" });
    act(() => client.setQueryData(connectionKey, { status: "disconnected", available: true }));
    view.unmount();
    await waitFor(() => expect(meCancelCursorConnection).toHaveBeenCalledTimes(2));
    expect(vi.mocked(meCancelCursorConnection).mock.calls[1][0]?.body?.attemptId).toBe(pendingId);
  });
}
