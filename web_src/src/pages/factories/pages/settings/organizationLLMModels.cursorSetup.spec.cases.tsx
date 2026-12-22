import { act, screen, waitFor } from "@testing-library/react";
import { onlineManager, QueryClient } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "bun:test";
import { meCancelCursorConnection, meDescribeCursorConnection, meStartCursorConnection } from "@/api-client";
import { cursorConnectionKey } from "@/hooks/useCursorConnection";
import { renderPage } from "./organizationLLMModels.spec.render";

const connectionKey = cursorConnectionKey("org-1", "me");

function deferred() {
  let resolve = () => {};
  const promise = new Promise<void>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

function mockFailedCancellation() {
  let attemptId: string | undefined;
  const status = () =>
    ({ data: { connection: { status: attemptId ? "pending" : "disconnected", available: true, attemptId } } }) as never;
  const cancel = deferred();
  const completeCancellation = () => {
    attemptId = undefined;
    return status();
  };
  vi.mocked(meDescribeCursorConnection).mockImplementation(async () => status());
  vi.mocked(meStartCursorConnection).mockImplementation(async (options) => {
    attemptId = options?.body?.attemptId;
    return {
      data: { connection: { status: "pending", available: true, attemptId, loginUrl: "https://cursor.com/login" } },
    } as never;
  });
  vi.mocked(meCancelCursorConnection)
    .mockReset()
    .mockImplementation(async () => completeCancellation())
    .mockImplementationOnce(async () => {
      await cancel.promise;
      throw new TypeError("Connection lost");
    });
  return { cancel, attemptId: () => attemptId };
}

function mockLostStart() {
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
  return () => attemptId;
}

async function openSetup(client = new QueryClient()) {
  const view = renderPage("AGENT_HARNESS_SUPERPLANE", false, client);
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: "Change model source" }));
  await user.click(screen.getByRole("button", { name: "Select Grok Build subscriptions" }));
  await user.click(await screen.findByRole("button", { name: "Connect Grok Build" }));
  return { client, view, user };
}

async function openSignIn() {
  const setup = await openSetup();
  await setup.user.click(await screen.findByRole("button", { name: "Sign in to Grok Build" }));
  return setup;
}

export function cursorSetupCases() {
  it("retries cleanup on unmount despite a stale disconnected snapshot", async () => {
    const { cancel, attemptId } = mockFailedCancellation();
    const { client, view, user } = await openSignIn();
    await screen.findByRole("button", { name: "Cancel sign-in" });
    const pendingId = attemptId();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(meCancelCursorConnection).toHaveBeenCalledTimes(1));
    await act(async () => cancel.resolve());
    await screen.findByRole("alert");
    act(() => client.setQueryData(connectionKey, { status: "disconnected", available: true }));
    view.unmount();
    await waitFor(() => expect(meCancelCursorConnection).toHaveBeenCalledTimes(2));
    expect(vi.mocked(meCancelCursorConnection).mock.calls[1][0]?.body?.attemptId).toBe(pendingId);
  });

  it.each(["CURSOR_ATTEMPT_ID_FUTURE", "CURSOR_ATTEMPT_ID_LIMIT", "CURSOR_ATTEMPT_ID_EXPIRED"])(
    "closes setup without sending Cancel when Start rejects the request with %s",
    async (reason) => {
      const message = "Cannot start sign-in.";
      vi.mocked(meDescribeCursorConnection).mockResolvedValue({
        data: { connection: { status: "disconnected", available: true } },
      } as never);
      vi.mocked(meStartCursorConnection).mockRejectedValue({
        message,
        details: [{ domain: "superplane.com", reason }],
      });
      vi.mocked(meCancelCursorConnection).mockReset().mockRejectedValue(new Error("Rejected ID"));
      const { view, user } = await openSignIn();
      await screen.findByText(message);
      await user.keyboard("{Escape}");
      await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
      view.unmount();
      expect(meCancelCursorConnection).not.toHaveBeenCalled();
    },
  );

  it.each(["unmount offline", "unmount after reconnect", "close without canceling"])(
    "handles a lost Start when offline on %s",
    async (action) => {
      const attemptId = mockLostStart();
      try {
        const { view, client, user } = await openSignIn();
        expect(await screen.findByRole("alert")).toBeVisible();
        const abandonedId = attemptId();
        if (action === "close without canceling") {
          await user.keyboard("{Escape}");
          await user.click(await screen.findByRole("button", { name: "Close without canceling" }));
          await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
          act(() => onlineManager.setOnline(true));
          view.unmount();
          expect(meCancelCursorConnection).not.toHaveBeenCalled();
          return;
        }
        if (action === "unmount after reconnect") act(() => onlineManager.setOnline(true));
        view.unmount();
        if (action === "unmount offline") {
          expect(meCancelCursorConnection).not.toHaveBeenCalled();
          act(() => onlineManager.setOnline(true));
          await openSetup(client);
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

export function cursorPendingSignInCases() {
  it.each(["Back", "Escape"])("leaves another view's pending sign-in alone on %s", async (action) => {
    vi.mocked(meDescribeCursorConnection).mockResolvedValue({
      data: { connection: { status: "pending", available: true, attemptId: "external-attempt" } },
    } as never);
    vi.mocked(meCancelCursorConnection).mockClear();
    renderPage("AGENT_HARNESS_SUPERPLANE");
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Change model source" }));
    await user.click(screen.getByRole("button", { name: "Select Grok Build subscriptions" }));
    await user.click(await screen.findByRole("button", { name: "Connect Grok Build" }));
    const back = await screen.findByRole("button", { name: /^Back$/ });
    expect(screen.queryByRole("button", { name: "Cancel sign-in" })).not.toBeInTheDocument();
    if (action === "Back") {
      await user.click(back);
      expect(await screen.findByRole("button", { name: "Connect Grok Build" })).toBeVisible();
    } else {
      await user.keyboard("{Escape}");
      await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    }
    expect(meCancelCursorConnection).not.toHaveBeenCalled();
  });

  it("goes back without cancellation when Start returns another view's pending sign-in", async () => {
    const external = { status: "pending", available: true, attemptId: "external-attempt" };
    vi.mocked(meDescribeCursorConnection).mockResolvedValue({
      data: { connection: { status: "disconnected", available: true } },
    } as never);
    vi.mocked(meStartCursorConnection).mockImplementation(async () => {
      const response = { data: { connection: external } } as never;
      vi.mocked(meDescribeCursorConnection).mockResolvedValue(response);
      return response;
    });
    vi.mocked(meCancelCursorConnection).mockReset().mockRejectedValue(new TypeError("Connection lost"));
    renderPage("AGENT_HARNESS_SUPERPLANE");
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Change model source" }));
    await user.click(screen.getByRole("button", { name: "Select Grok Build subscriptions" }));
    await user.click(await screen.findByRole("button", { name: "Connect Grok Build" }));
    await user.click(await screen.findByRole("button", { name: "Sign in to Grok Build" }));
    await user.click(await screen.findByRole("button", { name: /^Back$/ }));
    expect(await screen.findByRole("button", { name: "Connect Grok Build" })).toBeVisible();
    expect(meCancelCursorConnection).not.toHaveBeenCalled();
  });
}
