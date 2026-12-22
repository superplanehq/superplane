import { onlineManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "bun:test";
import { useState } from "react";
import {
  factoriesListFactoryOwnerEligibility,
  meDescribeCursorConnection,
  meStartCursorConnection,
  meCancelCursorConnection,
  organizationsListSelectableLlmModels,
} from "@/api-client";
import { unmockedSrc } from "@/test/unmockedModule";
import { cursorConnectionKey } from "@/hooks/useCursorConnection";
import { organizationKeys } from "@/hooks/useOrganizationData";
import { IntakeDefaultOwnerField } from "../pages/IntakeDefaultOwnerField";
import { SubscriptionConnectionSetupDialog } from "./SubscriptionConnectionSetupDialog";
import { CursorSubscriptionAccessContext } from "./subscriptionActionContext";

vi.mock("@/api-client", () => ({
  ...unmockedSrc<Record<string, unknown>>("api-client/index.ts"),
  factoriesListFactoryOwnerEligibility: vi.fn(),
  meDescribeCursorConnection: vi.fn(),
  meStartCursorConnection: vi.fn(),
  meCancelCursorConnection: vi.fn(),
  organizationsListSelectableLlmModels: vi.fn(),
}));
vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({ canAct: () => true, currentUserId: "me", isLoading: false }),
}));

function DismissibleCursorSetup({ onConnected }: { onConnected: () => void }) {
  const [open, setOpen] = useState(true);
  return (
    <SubscriptionConnectionSetupDialog
      provider="cursor"
      organizationId="org"
      factoryId="factory"
      open={open}
      onOpenChange={setOpen}
      onConnected={onConnected}
    />
  );
}

function deferred() {
  let resolve!: () => void;
  let reject!: (error: Error) => void;
  const promise = new Promise<void>((onResolve, onReject) => {
    resolve = onResolve;
    reject = onReject;
  });
  return { promise, resolve, reject };
}

describe("Grok Build connection setup", () => {
  afterEach(() => vi.restoreAllMocks());

  it("checks owner eligibility once after the default owner picker connects Grok Build", async () => {
    const client = new QueryClient();
    client.setQueryData(organizationKeys.users("org"), { users: [] });
    vi.mocked(factoriesListFactoryOwnerEligibility)
      .mockReset()
      .mockResolvedValueOnce({ data: { members: [] } } as never)
      .mockResolvedValue({ data: { members: [{ userId: "me", eligible: true }] } } as never);
    vi.mocked(meDescribeCursorConnection).mockResolvedValue({ data: { connection: { status: "ready" } } } as never);
    vi.mocked(organizationsListSelectableLlmModels).mockResolvedValue({
      data: { catalogStatus: "ready", models: [{ model: { id: "composer" } }] },
    } as never);

    const onChange = vi.fn();
    render(
      <QueryClientProvider client={client}>
        <CursorSubscriptionAccessContext.Provider value={{ enabled: true }}>
          <IntakeDefaultOwnerField
            organizationId="org"
            factoryId="factory"
            subscriptionProvider="cursor"
            value=""
            required
            onChange={onChange}
          />
        </CursorSubscriptionAccessContext.Provider>
      </QueryClientProvider>,
    );

    const connect = await screen.findByRole("button", { name: "Connect Grok Build" });
    expect(factoriesListFactoryOwnerEligibility).toHaveBeenCalledTimes(1);
    await userEvent.setup().click(connect);
    await waitFor(() => expect(onChange).toHaveBeenCalledWith("me"));
    expect(factoriesListFactoryOwnerEligibility).toHaveBeenCalledTimes(2);
  });

  it.each(["Close", "outside click", "Escape during Start", "Escape before a ready response"])(
    "cancels its attempt before dismissing with %s",
    async (action) => {
      const connection = { status: "disconnected", available: true };
      const pending = { ...connection, status: "pending", loginUrl: "https://cursor.com/login", attemptId: "existing" };
      const readyOnDismissal = action === "Escape before a ready response";
      const duringStart = action.startsWith("Escape");
      const start = deferred();
      const cancel = deferred();
      const onConnected = vi.fn();
      const openTab = vi.spyOn(window, "open").mockImplementation(() => null);
      const client = new QueryClient();
      vi.mocked(meDescribeCursorConnection).mockResolvedValue({
        data: { connection: duringStart ? connection : pending },
      } as never);
      vi.mocked(meStartCursorConnection)
        .mockReset()
        .mockImplementation(async (options) => {
          await start.promise;
          const startedConnection = readyOnDismissal
            ? { ...connection, status: "ready" }
            : { ...pending, attemptId: options?.body?.attemptId };
          vi.mocked(meDescribeCursorConnection).mockResolvedValue({ data: { connection: startedConnection } } as never);
          return { data: { connection: startedConnection } } as never;
        });
      vi.mocked(meCancelCursorConnection)
        .mockReset()
        .mockImplementation(async () => {
          await cancel.promise;
          return { data: { connection } } as never;
        });
      vi.mocked(organizationsListSelectableLlmModels).mockResolvedValue({
        data: { catalogStatus: "refresh_required" },
      } as never);
      render(
        <QueryClientProvider client={client}>
          <DismissibleCursorSetup onConnected={onConnected} />
        </QueryClientProvider>,
      );
      const user = userEvent.setup();
      if (duringStart) {
        await user.click(await screen.findByRole("button", { name: "Sign in to Grok Build" }));
        await waitFor(() => expect(meStartCursorConnection).toHaveBeenCalled());
        await user.keyboard("{Escape}");
        expect(meCancelCursorConnection).not.toHaveBeenCalled();
        expect(screen.getByRole("dialog")).toBeVisible();
        await act(async () => start.resolve());
      } else {
        await screen.findByRole("button", { name: "Cancel sign-in" });
        if (action === "Close") await user.click(screen.getByRole("button", { name: "Close" }));
        else {
          const overlay = document.querySelector('[data-slot="dialog-overlay"]')!;
          fireEvent.pointerDown(overlay, { button: 0, pointerType: "mouse" });
          fireEvent.click(overlay);
        }
      }
      if (!readyOnDismissal) {
        await waitFor(() => expect(meCancelCursorConnection).toHaveBeenCalledTimes(1));
        const attemptId = duringStart
          ? vi.mocked(meStartCursorConnection).mock.calls.at(-1)?.[0]?.body?.attemptId
          : "existing";
        expect(vi.mocked(meCancelCursorConnection).mock.calls[0][0]?.body?.attemptId).toBe(attemptId);
        expect(screen.getByRole("dialog")).toBeVisible();
        await act(async () => cancel.resolve());
      }
      await waitFor(() => expect(Boolean(screen.queryByRole("dialog"))).toBe(false));
      expect(meCancelCursorConnection).toHaveBeenCalledTimes(readyOnDismissal ? 0 : 1);
      expect(openTab).not.toHaveBeenCalled();
      expect(onConnected).not.toHaveBeenCalled();
    },
  );

  it("dismisses offline without starting sign-in after reconnect", async () => {
    const client = new QueryClient();
    const connection = { status: "disconnected", available: true };
    vi.mocked(meDescribeCursorConnection).mockResolvedValue({ data: { connection } } as never);
    vi.mocked(meStartCursorConnection)
      .mockReset()
      .mockResolvedValue({ data: { connection } } as never);
    vi.mocked(meCancelCursorConnection)
      .mockReset()
      .mockResolvedValue({ data: { connection } } as never);
    render(
      <QueryClientProvider client={client}>
        <DismissibleCursorSetup onConnected={vi.fn()} />
      </QueryClientProvider>,
    );
    const user = userEvent.setup();
    const signIn = await screen.findByRole("button", { name: "Sign in to Grok Build" });
    act(() => onlineManager.setOnline(false));
    try {
      await user.click(signIn);
      await user.keyboard("{Escape}");
      await waitFor(() => expect(Boolean(screen.queryByRole("dialog"))).toBe(false));
    } finally {
      await act(async () => {
        onlineManager.setOnline(true);
        await client.resumePausedMutations();
      });
    }
    expect(meStartCursorConnection).not.toHaveBeenCalled();
    expect(meCancelCursorConnection).not.toHaveBeenCalled();
  });

  it("lets the user close setup after an offline cancellation fails", async () => {
    const client = new QueryClient();
    vi.mocked(meDescribeCursorConnection).mockResolvedValue({
      data: { connection: { status: "pending", available: true, attemptId: "existing" } },
    } as never);
    vi.mocked(meCancelCursorConnection).mockReset();
    render(
      <QueryClientProvider client={client}>
        <DismissibleCursorSetup onConnected={vi.fn()} />
      </QueryClientProvider>,
    );
    const user = userEvent.setup();
    const cancel = await screen.findByRole("button", { name: "Cancel sign-in" });
    act(() => onlineManager.setOnline(false));
    try {
      await user.click(cancel);
      await user.click(await screen.findByRole("button", { name: "Close without canceling" }));
      await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
      expect(meCancelCursorConnection).not.toHaveBeenCalled();
    } finally {
      act(() => onlineManager.setOnline(true));
    }
  });

  it("releases dismissal if the status read loses connectivity after a failed cancellation", async () => {
    const client = new QueryClient();
    const pending = { data: { connection: { status: "pending", available: true, attemptId: "existing" } } };
    const statusRead = deferred();
    vi.mocked(meDescribeCursorConnection)
      .mockReset()
      .mockResolvedValueOnce(pending as never);
    vi.mocked(meDescribeCursorConnection).mockImplementation(async () => {
      await statusRead.promise;
      return pending as never;
    });
    vi.mocked(meCancelCursorConnection).mockReset().mockRejectedValueOnce(new Error("Connection lost"));
    render(
      <QueryClientProvider client={client}>
        <DismissibleCursorSetup onConnected={vi.fn()} />
      </QueryClientProvider>,
    );
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Cancel sign-in" }));
    await waitFor(() => expect(meDescribeCursorConnection).toHaveBeenCalledTimes(2));
    act(() => onlineManager.setOnline(false));
    try {
      await act(async () => statusRead.reject(new Error("Connection lost")));
      await user.click(await screen.findByRole("button", { name: "Close without canceling" }));
      await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    } finally {
      act(() => onlineManager.setOnline(true));
    }
  });

  it.each([true, false])("cleans up after unmount only if Start owns the returned attempt (%s)", async (owned) => {
    const client = new QueryClient();
    const start = deferred();
    const openTab = vi.spyOn(window, "open").mockImplementation(() => null);
    const connection = { status: "disconnected", available: true };
    vi.mocked(meDescribeCursorConnection).mockResolvedValue({ data: { connection } } as never);
    vi.mocked(meStartCursorConnection)
      .mockReset()
      .mockImplementation(async (options) => {
        await start.promise;
        return {
          data: {
            connection: {
              ...connection,
              status: "pending",
              loginUrl: "https://cursor.com/login",
              attemptId: owned ? options?.body?.attemptId : "another-attempt",
            },
          },
        } as never;
      });
    vi.mocked(meCancelCursorConnection)
      .mockReset()
      .mockResolvedValue({ data: { connection } } as never);
    const view = render(
      <QueryClientProvider client={client}>
        <DismissibleCursorSetup onConnected={vi.fn()} />
      </QueryClientProvider>,
    );
    await userEvent.setup().click(await screen.findByRole("button", { name: "Sign in to Grok Build" }));
    await waitFor(() => expect(meStartCursorConnection).toHaveBeenCalled());
    view.rerender(<QueryClientProvider client={client}>{null}</QueryClientProvider>);
    await act(async () => start.resolve());
    await waitFor(() => expect(client.isMutating()).toBe(0));
    expect(openTab).not.toHaveBeenCalled();
    if (owned) {
      await waitFor(() => expect(meCancelCursorConnection).toHaveBeenCalledTimes(1));
      const attemptId = vi.mocked(meStartCursorConnection).mock.calls[0][0]?.body?.attemptId;
      expect(vi.mocked(meCancelCursorConnection).mock.calls[0][0]?.body?.attemptId).toBe(attemptId);
    } else {
      expect(meCancelCursorConnection).not.toHaveBeenCalled();
    }
  });

  it.each(["pending", "completed", "canceling"])("handles a %s sign-in when setup unmounts", async (status) => {
    const client = new QueryClient();
    const openTab = vi.spyOn(window, "open").mockImplementation(() => null);
    const disconnected = { status: "disconnected", available: true };
    const cancellation = deferred();
    vi.mocked(meDescribeCursorConnection).mockResolvedValue({ data: { connection: disconnected } } as never);
    vi.mocked(meStartCursorConnection)
      .mockReset()
      .mockImplementation(async (options) => {
        const connection = {
          status: "pending",
          available: true,
          loginUrl: "https://cursor.com/login",
          attemptId: options?.body?.attemptId,
        };
        vi.mocked(meDescribeCursorConnection).mockResolvedValue({ data: { connection } } as never);
        return { data: { connection } } as never;
      });
    vi.mocked(meCancelCursorConnection)
      .mockReset()
      .mockImplementation(async () => {
        await cancellation.promise;
        return { data: { connection: disconnected } } as never;
      });
    vi.mocked(organizationsListSelectableLlmModels).mockResolvedValue({
      data: { catalogStatus: "refresh_required" },
    } as never);

    const view = render(
      <QueryClientProvider client={client}>
        <DismissibleCursorSetup onConnected={vi.fn()} />
      </QueryClientProvider>,
    );
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Sign in to Grok Build" }));
    const cancel = await screen.findByRole("button", { name: "Cancel sign-in" });
    expect(openTab).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(cancel).toBeEnabled());

    if (status === "completed") {
      vi.mocked(meDescribeCursorConnection).mockResolvedValue({ data: { connection: { status: "ready" } } } as never);
      await act(async () => client.invalidateQueries({ queryKey: cursorConnectionKey("org", "me") }));
      await screen.findByRole("button", { name: "Refresh models" });
      vi.mocked(meDescribeCursorConnection).mockResolvedValue({ data: { connection: disconnected } } as never);
      await act(async () => client.invalidateQueries({ queryKey: cursorConnectionKey("org", "me") }));
      await screen.findByRole("button", { name: "Sign in to Grok Build" });
    }
    if (status === "canceling") {
      await user.click(cancel);
      await waitFor(() => expect(meCancelCursorConnection).toHaveBeenCalledTimes(1));
    }
    view.unmount();
    await act(async () => cancellation.resolve());
    await waitFor(() => expect(client.isMutating()).toBe(0));

    if (status === "completed") {
      expect(meCancelCursorConnection).not.toHaveBeenCalled();
      return;
    }
    expect(meCancelCursorConnection).toHaveBeenCalledTimes(1);
    const attemptId = vi.mocked(meStartCursorConnection).mock.calls[0][0]?.body?.attemptId;
    expect(vi.mocked(meCancelCursorConnection).mock.calls[0][0]?.body?.attemptId).toBe(attemptId);
  });

  it("keeps the confirmed attempt when unmount cleanup cannot reach the API", async () => {
    const client = new QueryClient();
    const start = deferred();
    const queryKey = cursorConnectionKey("org", "me");
    vi.mocked(meDescribeCursorConnection).mockResolvedValue({
      data: { connection: { status: "disconnected", available: true } },
    } as never);
    vi.mocked(meStartCursorConnection)
      .mockReset()
      .mockImplementation(async (options) => {
        await start.promise;
        return {
          data: { connection: { status: "pending", attemptId: options?.body?.attemptId, available: true } },
        } as never;
      });
    vi.mocked(meCancelCursorConnection).mockClear();
    const view = render(
      <QueryClientProvider client={client}>
        <DismissibleCursorSetup onConnected={vi.fn()} />
      </QueryClientProvider>,
    );
    await userEvent.setup().click(await screen.findByRole("button", { name: "Sign in to Grok Build" }));
    await waitFor(() => expect(meStartCursorConnection).toHaveBeenCalled());
    const attemptId = vi.mocked(meStartCursorConnection).mock.calls[0][0]?.body?.attemptId;
    act(() => onlineManager.setOnline(false));
    try {
      view.unmount();
      await act(async () => start.resolve());
      await waitFor(() => expect(client.isMutating()).toBe(0));
      expect(client.getQueryData(queryKey)).toMatchObject({ status: "pending", attemptId });
      expect(meCancelCursorConnection).not.toHaveBeenCalled();
    } finally {
      act(() => onlineManager.setOnline(true));
    }
  });

  it("closes after a failed cancellation if sign-in finished in the meantime", async () => {
    const client = new QueryClient();
    const cancellation = deferred();
    const onConnected = vi.fn();
    const ready = { status: "ready", available: true };
    vi.mocked(meDescribeCursorConnection).mockResolvedValue({
      data: { connection: { status: "pending", attemptId: "existing", available: true } },
    } as never);
    vi.mocked(meCancelCursorConnection)
      .mockReset()
      .mockReturnValueOnce(cancellation.promise as never);
    vi.mocked(organizationsListSelectableLlmModels).mockResolvedValue({
      data: { catalogStatus: "refresh_required" },
    } as never);
    render(
      <QueryClientProvider client={client}>
        <DismissibleCursorSetup onConnected={onConnected} />
      </QueryClientProvider>,
    );
    const cancel = await screen.findByRole("button", { name: "Cancel sign-in" });
    const close = screen.getByRole("button", { name: "Close" });
    act(() => {
      fireEvent.click(cancel);
      fireEvent.click(close);
    });
    await waitFor(() => expect(meCancelCursorConnection).toHaveBeenCalledTimes(1));
    vi.mocked(meDescribeCursorConnection).mockResolvedValue({ data: { connection: ready } } as never);
    await act(async () => client.setQueryData(cursorConnectionKey("org", "me"), ready));
    await act(async () => cancellation.reject(new Error("Connection lost")));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(meCancelCursorConnection).toHaveBeenCalledTimes(1);
    expect(onConnected).not.toHaveBeenCalled();
  });

  it.each(["reopened setup", "replacement credential"])("polls for models after %s", async (scenario) => {
    const client = new QueryClient();
    const replacing = scenario === "replacement credential";
    for (let i = 0; i < 3; i++) {
      client.setQueryData(["organizations", "org", "selectable-llm-models", "factory", "cursor-preview", "me"], {
        catalogStatus: "refresh_required",
      });
    }
    vi.mocked(meDescribeCursorConnection).mockResolvedValue({ data: { connection: { status: "ready" } } } as never);
    vi.mocked(organizationsListSelectableLlmModels)
      .mockReset()
      .mockResolvedValueOnce({ data: { catalogStatus: "refresh_required" } } as never)
      .mockResolvedValue({ data: { catalogStatus: "ready", models: [{ model: { id: "composer" } }] } } as never);
    const onConnected = vi.fn();
    if (replacing) {
      vi.mocked(organizationsListSelectableLlmModels)
        .mockReset()
        .mockResolvedValue({ data: { catalogStatus: "refresh_required" } } as never);
    }
    render(
      <QueryClientProvider client={client}>
        <DismissibleCursorSetup onConnected={onConnected} />
      </QueryClientProvider>,
    );
    if (replacing) {
      await screen.findByRole("button", { name: "Refresh models" });
      vi.mocked(organizationsListSelectableLlmModels)
        .mockReset()
        .mockResolvedValueOnce({ data: { catalogStatus: "refresh_required" } } as never)
        .mockResolvedValue({ data: { catalogStatus: "ready", models: [{ model: { id: "composer" } }] } } as never);
      await act(async () =>
        client.setQueryData(cursorConnectionKey("org", "me"), {
          status: "ready",
          credentialRevision: "replacement",
        }),
      );
    }
    await waitFor(() => expect(onConnected).toHaveBeenCalledTimes(1), { timeout: 3000 });
  });
});
