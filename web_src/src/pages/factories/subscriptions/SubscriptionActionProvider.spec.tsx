import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, renderHook, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "bun:test";
import { useContext, useState } from "react";
import { MemoryRouter } from "react-router";

import {
  meDescribeClaudeConnection,
  meCancelCodexConnection,
  meDescribeCodexConnection,
  meStartCodexConnection,
  type FactoriesFactoryCodexConnection,
} from "@/api-client";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { getApiErrorMessage } from "@/lib/errors";
import { showErrorToast } from "@/lib/toast";
import { unmockedSrc } from "@/test/unmockedModule";
import { factoryCodexConnectionKey, useFactoryCodexConnection } from "../pages/onboarding/useFactoryCodexConnection";
import { SubscriptionActionProvider } from "./SubscriptionActionProvider";
import { CodexConnectionSetupDialog } from "../codex/CodexConnectionSetupDialog";
import {
  SubscriptionActionContext,
  isSubscriptionActionCancelled,
  useSubscriptionActionGuard,
} from "./subscriptionActionContext";

vi.mock("@/api-client", () => ({
  ...unmockedSrc<Record<string, unknown>>("api-client/index.ts"),
  meDescribeClaudeConnection: vi.fn(),
  meDescribeCodexConnection: vi.fn(),
  meCancelCodexConnection: vi.fn(),
  meStartCodexConnection: vi.fn(),
}));
vi.mock("@/lib/toast", () => ({ showErrorToast: vi.fn() }));
vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({ canAct: () => true, currentUserId: "me", isLoading: false }),
}));

let claudeEnabled = false;
let organizationReady = true;
const retryOrganization = vi.fn();
vi.mock("@/hooks/useExperimentalFeature", () => ({
  useExperimentalFeature: () => ({
    organizationReady,
    retryOrganization,
    has: (id: string) => id === "claude_code_byos" && claudeEnabled,
  }),
}));

const connectionRequired = { details: [{ domain: "superplane.com", reason: "CODEX_CONNECTION_REQUIRED" }] };
let connection: FactoriesFactoryCodexConnection;

function TaskDraft({ save }: { save: (title: string) => Promise<void> }) {
  const [title, setTitle] = useState("My task draft");
  const [status, setStatus] = useState("");
  const guard = useSubscriptionActionGuard("org", "factory");
  return (
    <>
      <Input aria-label="Title" value={title} onChange={(event) => setTitle(event.target.value)} />
      <Button
        onClick={() => {
          void guard(() => save(title))
            .then(() => setStatus("Saved"))
            .catch((error: unknown) => {
              if (!isSubscriptionActionCancelled(error)) setStatus(getApiErrorMessage(error));
            });
        }}
      >
        Create task
      </Button>
      <p role="status">{status}</p>
    </>
  );
}

function ReconnectButton() {
  const connect = useContext(SubscriptionActionContext);
  return <Button onClick={() => void connect?.("org", "factory", "codex", "setup")}>Reconnect ChatGPT</Button>;
}

function DismissibleCodexSetup({ onConnected }: { onConnected: () => void }) {
  const [open, setOpen] = useState(true);
  return (
    <CodexConnectionSetupDialog
      organizationId="org"
      factoryId="factory"
      open={open}
      onOpenChange={setOpen}
      onConnected={onConnected}
    />
  );
}

function mount(save: (title: string) => Promise<void>) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const workspace = () => (
    <QueryClientProvider client={client}>
      <SubscriptionActionProvider>
        <TaskDraft save={save} />
      </SubscriptionActionProvider>
    </QueryClientProvider>
  );
  const view = render(workspace());
  return { client, refresh: () => view.rerender(workspace()) };
}

describe("Codex assignment continuation", () => {
  beforeEach(() => {
    claudeEnabled = false;
    organizationReady = true;
    retryOrganization.mockReset();
    connection = { status: "disconnected", eligible: true };
    vi.mocked(meStartCodexConnection).mockReset();
    vi.mocked(showErrorToast).mockClear();
    vi.mocked(meCancelCodexConnection)
      .mockReset()
      .mockResolvedValue({ data: {} } as never);
    vi.mocked(meDescribeCodexConnection)
      .mockReset()
      .mockImplementation(async () => ({ data: { connection } }) as never);
  });

  it("resumes a task after connecting the Claude subscription required by the workspace", async () => {
    claudeEnabled = true;
    vi.mocked(meDescribeClaudeConnection).mockResolvedValue({ data: { connection: { status: "ready" } } } as never);
    const save = vi
      .fn()
      .mockRejectedValueOnce({ details: [{ domain: "superplane.com", reason: "CLAUDE_CONNECTION_REQUIRED" }] })
      .mockResolvedValue(undefined);
    mount(save);
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Create task" }));
    await user.click(await screen.findByRole("button", { name: "Connect Claude" }));
    await waitFor(() => expect(save.mock.calls).toEqual([["My task draft"], ["My task draft"]]));
    expect(meDescribeCodexConnection).not.toHaveBeenCalled();
  });

  it.each(["before", "after"])(
    "recovers a Claude connection request when the access check fails %s the prompt opens",
    async (when) => {
      claudeEnabled = true;
      organizationReady = when === "after";
      vi.mocked(meDescribeClaudeConnection).mockResolvedValue({ data: { connection: { status: "ready" } } } as never);
      const save = vi
        .fn()
        .mockRejectedValueOnce({ details: [{ domain: "superplane.com", reason: "CLAUDE_CONNECTION_REQUIRED" }] })
        .mockResolvedValue(undefined);
      const { refresh } = mount(save);
      const user = userEvent.setup();
      await user.click(screen.getByRole("button", { name: "Create task" }));
      if (when === "after") {
        await screen.findByRole("button", { name: "Connect Claude" });
        organizationReady = false;
        refresh();
      }
      expect(screen.queryByRole("button", { name: "Connect Claude" })).not.toBeInTheDocument();
      retryOrganization.mockImplementation(() => {
        organizationReady = true;
        refresh();
      });
      await user.click(await screen.findByRole("button", { name: "Try again" }));
      await user.click(await screen.findByRole("button", { name: "Connect Claude" }));
      await waitFor(() => expect(save).toHaveBeenCalledTimes(2));
    },
  );

  it("shows the unavailable state when Claude access is revoked", async () => {
    const message = "This task requires a Claude subscription.";
    const save = vi.fn().mockRejectedValue({
      message,
      details: [{ domain: "superplane.com", reason: "CLAUDE_CONNECTION_REQUIRED" }],
    });
    mount(save);
    await userEvent.setup().click(screen.getByRole("button", { name: "Create task" }));
    expect(
      await screen.findByText("Select another model source in workspace settings to run tasks."),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Try again" })).not.toBeInTheDocument();
    expect(save).toHaveBeenCalledTimes(1);
  });

  it("opens connection setup directly for reconnection", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={client}>
        <SubscriptionActionProvider>
          <ReconnectButton />
        </SubscriptionActionProvider>
      </QueryClientProvider>,
    );

    await userEvent.setup().click(screen.getByRole("button", { name: "Reconnect ChatGPT" }));
    expect(await screen.findByRole("heading", { name: "Connect Codex" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Connect Codex to continue" })).not.toBeInTheDocument();
  });

  it.each([
    [
      "This organization has no hosted credit. Add hosted credit to continue.",
      "This organization has no hosted credit. Add hosted credit to continue.",
      true,
    ],
    ["internal error", "SuperPlane could not start ChatGPT sign-in. Try again.", false],
  ])("shows the sign-in failure and keeps setup available: %s", async (message, expected, offersBilling) => {
    vi.mocked(meStartCodexConnection).mockRejectedValue({ message });
    const onConnected = vi.fn();
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <MemoryRouter>
        <QueryClientProvider client={client}>
          <DismissibleCodexSetup onConnected={onConnected} />
        </QueryClientProvider>
      </MemoryRouter>,
    );

    const button = await screen.findByRole("button", { name: "Connect ChatGPT" });
    await waitFor(() => expect(button).toBeEnabled());
    await userEvent.setup().click(button);

    expect(await screen.findByRole("alert")).toHaveTextContent(expected);
    expect(showErrorToast).toHaveBeenCalledWith(expected);
    expect(screen.queryByRole("link", { name: "Open Billing" }) !== null).toBe(offersBilling);
    expect(button).toBeEnabled();
    expect(onConnected).not.toHaveBeenCalled();
  });

  it.each([
    ["This organization has no hosted credit. Add hosted credit to continue.", true, false],
    ["internal error", false, true],
  ])("shows the model catalog failure recovery: %s", async (message, offersBilling, offersRetry) => {
    connection = { status: "ready", eligible: true, availableModels: [] };
    vi.mocked(meStartCodexConnection).mockRejectedValue({ message });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <MemoryRouter>
        <QueryClientProvider client={client}>
          <DismissibleCodexSetup onConnected={vi.fn()} />
        </QueryClientProvider>
      </MemoryRouter>,
    );

    await screen.findByRole("alert");
    expect(screen.queryByRole("link", { name: "Open Billing" }) !== null).toBe(offersBilling);
    const retry = screen.queryByRole("button", { name: "Try again" });
    expect(retry !== null).toBe(offersRetry);
    if (!retry) return;
    const attempts = vi.mocked(meStartCodexConnection).mock.calls.length;
    await userEvent.setup().click(retry);
    await waitFor(() => expect(vi.mocked(meStartCodexConnection).mock.calls.length).toBe(attempts + 1));
    expect(vi.mocked(meStartCodexConnection).mock.calls.at(-1)?.[0]).toMatchObject({ body: { refreshCatalog: true } });
  });

  it("preserves the action input and resumes once after connection", async () => {
    const save = vi.fn().mockRejectedValueOnce(connectionRequired).mockResolvedValue(undefined);
    const { client } = mount(save);
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Create task" }));
    expect(await screen.findByRole("heading", { name: "Connect Codex to continue" })).toBeInTheDocument();
    expect(
      screen.getByText(
        "This workspace uses Codex subscriptions. Connect your Codex account to take ownership of this task.",
      ),
    ).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Connect Codex" }));
    connection = { status: "finishing", eligible: true, reservationHeld: true };
    await act(async () => client.setQueryData(factoryCodexConnectionKey("org", "factory", "me"), connection));
    expect(
      await screen.findByText("ChatGPT sign-in is saved. Wait for connection setup to finish."),
    ).toBeInTheDocument();
    expect(save).toHaveBeenCalledTimes(1);
    connection = { status: "ready", eligible: true, availableModels: ["gpt-5.4"] };
    await act(async () => client.setQueryData(factoryCodexConnectionKey("org", "factory", "me"), connection));
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("Saved"));
    expect(
      screen.queryByText("ChatGPT sign-in is saved. Wait for connection setup to finish."),
    ).not.toBeInTheDocument();
    expect(save.mock.calls).toEqual([["My task draft"], ["My task draft"]]);
    await act(async () => client.invalidateQueries({ queryKey: factoryCodexConnectionKey("org", "factory", "me") }));
    expect(save).toHaveBeenCalledTimes(2);
  });

  it.each(["prompt", "setup"] as const)("cancels from %s without losing the draft", async (stage) => {
    const save = vi.fn().mockRejectedValue(connectionRequired);
    mount(save);
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Create task" }));
    await screen.findByRole("heading", { name: "Connect Codex to continue" });
    if (stage === "setup") {
      await user.click(screen.getByRole("button", { name: "Connect Codex" }));
      await waitFor(() => expect(screen.getByRole("button", { name: "Cancel" })).toBeEnabled());
    }
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(screen.getByRole("textbox", { name: "Title" })).toHaveValue("My task draft");
    expect(save).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("status")).toBeEmptyDOMElement();
  });

  it.each(["close", "unmount"] as const)(
    "does not continue or cancel a ready connection after %s during the final refresh",
    async (dismissal) => {
      const onConnected = vi.fn();
      const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      const view = render(
        <QueryClientProvider client={client}>
          <DismissibleCodexSetup onConnected={onConnected} />
        </QueryClientProvider>,
      );
      // Another workspace keeps the shared status query active after this dialog closes.
      const observer = renderHook(() => useFactoryCodexConnection("org", "other-workspace", true), {
        wrapper: ({ children }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>,
      });
      const user = userEvent.setup();
      await waitFor(() => expect(screen.getByRole("button", { name: "Connect ChatGPT" })).toBeEnabled());
      connection = { status: "ready", eligible: true, availableModels: ["gpt-5.4"] };
      let completeRefresh!: (response: { data: { connection: FactoriesFactoryCodexConnection } }) => void;
      const refresh = new Promise<{ data: { connection: FactoriesFactoryCodexConnection } }>((resolve) => {
        completeRefresh = resolve;
      });
      vi.mocked(meDescribeCodexConnection).mockImplementation(() => refresh as never);
      await act(async () => client.setQueryData(factoryCodexConnectionKey("org", "factory", "me"), connection));
      await waitFor(() =>
        expect(client.getQueryState(factoryCodexConnectionKey("org", "factory", "me"))?.fetchStatus).toBe("fetching"),
      );
      if (dismissal === "unmount") view.unmount();
      else await user.click(screen.getByRole("button", { name: "Cancel" }));
      await act(async () => completeRefresh({ data: { connection } }));
      await waitFor(() => expect(client.isFetching()).toBe(0));
      expect(onConnected).not.toHaveBeenCalled();
      expect(meCancelCodexConnection).not.toHaveBeenCalled();
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      observer.unmount();
    },
  );

  it.each([
    ["Cancel", "without a device code"],
    ["Close", "with a device code"],
    ["Escape", "without a device code"],
  ] as const)("cancels pending sign-in through %s %s before closing setup", async (action, stage) => {
    connection = {
      status: "pending",
      eligible: true,
      reservationHeld: true,
      ...(stage === "with a device code"
        ? { verificationUrl: "https://auth.openai.com/codex/device", verificationCode: "ABCD-1234" }
        : {}),
    };
    let finishCancellation!: (response: { data: { connection: FactoriesFactoryCodexConnection } }) => void;
    const cancellation = new Promise<{ data: { connection: FactoriesFactoryCodexConnection } }>((resolve) => {
      finishCancellation = resolve;
    });
    vi.mocked(meCancelCodexConnection).mockImplementation(() => cancellation as never);
    const onConnected = vi.fn();
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={client}>
        <DismissibleCodexSetup onConnected={onConnected} />
      </QueryClientProvider>,
    );
    await screen.findByText(stage === "with a device code" ? "ABCD-1234" : "Wait for the ChatGPT sign-in code.");
    const button = screen.getByRole("button", { name: "Cancel" });
    await waitFor(() => expect(button).toBeEnabled());
    expect(screen.queryByRole("button", { name: "Cancel sign-in" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Close setup" })).not.toBeInTheDocument();
    const user = userEvent.setup();
    if (action === "Escape") await user.keyboard("{Escape}");
    else await user.click(action === "Cancel" ? button : screen.getByRole("button", { name: "Close" }));
    expect(meCancelCodexConnection).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("dialog", { name: "Connect Codex" })).toBeInTheDocument();
    if (action === "Cancel") {
      connection = { status: "ready", eligible: true, availableModels: ["gpt-5.4"] };
      await act(async () => client.setQueryData(factoryCodexConnectionKey("org", "factory", "me"), connection));
      await screen.findByText("ChatGPT is connected.");
      expect(onConnected).not.toHaveBeenCalled();
    }
    connection = { status: "disconnected", eligible: true };
    await act(async () => finishCancellation({ data: { connection } }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(onConnected).not.toHaveBeenCalled();
  });

  it("keeps setup open after cancellation fails and retries from Cancel", async () => {
    connection = { status: "pending", eligible: true, reservationHeld: true };
    vi.mocked(meCancelCodexConnection)
      .mockRejectedValueOnce(new Error("Could not cancel sign-in."))
      .mockImplementationOnce(async () => {
        connection = { status: "disconnected", eligible: true };
        return { data: { connection } } as never;
      });
    const onConnected = vi.fn();
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={client}>
        <DismissibleCodexSetup onConnected={onConnected} />
      </QueryClientProvider>,
    );
    const user = userEvent.setup();
    await screen.findByText("Wait for the ChatGPT sign-in code.");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/could not cancel/i);
    expect(screen.getByRole("dialog", { name: "Connect Codex" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(meCancelCodexConnection).toHaveBeenCalledTimes(2);
    expect(onConnected).not.toHaveBeenCalled();
  });

  it.each(["during", "after"] as const)(
    "resumes the action when sign-in finishes %s a failed cancellation",
    async (timing) => {
      connection = { status: "pending", eligible: true, reservationHeld: true };
      let failCancellation!: (error: Error) => void;
      const cancellation = new Promise<never>((_resolve, reject) => {
        failCancellation = reject;
      });
      vi.mocked(meCancelCodexConnection).mockImplementationOnce(() => cancellation as never);
      const save = vi.fn().mockRejectedValueOnce(connectionRequired).mockResolvedValue(undefined);
      const { client } = mount(save);
      const user = userEvent.setup();
      await user.click(screen.getByRole("button", { name: "Create task" }));
      await user.click(await screen.findByRole("button", { name: "Connect Codex" }));
      await screen.findByText("Wait for the ChatGPT sign-in code.");
      await waitFor(() => expect(screen.getByRole("button", { name: "Cancel" })).toBeEnabled());
      await user.click(screen.getByRole("button", { name: "Cancel" }));
      expect(meCancelCodexConnection).toHaveBeenCalledTimes(1);

      if (timing === "during") {
        connection = { status: "ready", eligible: true, availableModels: ["gpt-5.4"] };
        await act(async () => client.setQueryData(factoryCodexConnectionKey("org", "factory", "me"), connection));
        await screen.findByText("ChatGPT is connected.");
      }
      expect(save).toHaveBeenCalledTimes(1);
      expect(screen.getByRole("dialog", { name: "Connect Codex" })).toBeInTheDocument();

      await act(async () => failCancellation(new Error("Could not cancel sign-in.")));
      if (timing === "after") {
        expect(await screen.findByRole("alert")).toHaveTextContent(/could not cancel/i);
        connection = { status: "ready", eligible: true, availableModels: ["gpt-5.4"] };
        await act(async () => client.setQueryData(factoryCodexConnectionKey("org", "factory", "me"), connection));
      }

      await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("Saved"));
      expect(save.mock.calls).toEqual([["My task draft"], ["My task draft"]]);
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      await act(async () => client.invalidateQueries({ queryKey: factoryCodexConnectionKey("org", "factory", "me") }));
      expect(save).toHaveBeenCalledTimes(2);
    },
  );

  it("keeps an active-run ownership denial and does not offer a connection", async () => {
    mount(vi.fn().mockRejectedValue({ message: "Stop the active run before changing its owner." }));
    await userEvent.setup().click(screen.getByRole("button", { name: "Create task" }));
    await waitFor(() =>
      expect(screen.getByRole("status")).toHaveTextContent("Stop the active run before changing its owner."),
    );
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
});
