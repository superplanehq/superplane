import { act, screen, waitFor, within } from "@testing-library/react";
import { focusManager, QueryClient } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "bun:test";
import {
  meCancelCursorConnection,
  meDescribeCursorConnection,
  meStartCursorConnection,
  meRefreshCursorModels,
  organizationsListSelectableLlmModels,
  organizationsDescribeOrganizationWorkspaceUsage,
  factoriesListFactoryCursorUsage,
  factoriesListFactoryOwnerEligibility,
  type FactoriesListFactoryLlmModelsResponse,
} from "@/api-client";
import { usersListUsers } from "@/api-client/sdk.gen";
import { modelsPage, renderPage } from "./organizationLLMModels.spec.render";
import { organizationKeys } from "@/hooks/useOrganizationData";
import { cursorOfflineCleanupCases } from "./organizationLLMModels.cursorOffline.spec.cases";
import { cursorRevokedCleanupCases } from "./organizationLLMModels.cursorRevoked.spec.cases";

export function mockWorkspaceMembers() {
  vi.mocked(usersListUsers)
    .mockReset()
    .mockResolvedValue({
      data: {
        users: [
          { metadata: { id: "me" }, spec: { displayName: "Current member" } },
          { metadata: { id: "other" }, spec: { displayName: "Other member" } },
        ],
      },
    } as never);
}

async function retryRevokedCancellation(
  releaseStart: () => void,
  user: ReturnType<typeof userEvent.setup>,
  recoverAccess: () => void,
) {
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  expect(meCancelCursorConnection).not.toHaveBeenCalled();
  releaseStart();
  const retry = await screen.findByRole("button", { name: "Retry cancellation" });
  expect(meCancelCursorConnection).toHaveBeenCalledTimes(1);
  recoverAccess();
  await user.click(screen.getByRole("button", { name: "Change model source" }));
  expect(screen.getByRole("button", { name: "Select Grok Build subscriptions" })).toBeDisabled();
  await user.click(screen.getByRole("button", { name: "Select ChatGPT subscriptions" }));
  expect(screen.getByRole("button", { name: "Switch to Codex" })).toBeVisible();
  await user.keyboard("{Escape}");
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  await user.click(retry);
  await waitFor(() => expect(retry).not.toBeInTheDocument());
}

export function cursorPolicyCases(
  saveModels: ReturnType<typeof vi.fn>,
  policies: Record<string, FactoriesListFactoryLlmModelsResponse>,
  enableCursor: () => void,
) {
  it("groups Grok Build models and saves each Auto permission independently", async () => {
    enableCursor();
    const parent = [
      { id: "auto-smart", name: "Auto" },
      { id: "claude-opus-5", name: "Claude Opus 5" },
      { id: "default", name: "Auto" },
      { id: "composer-2.5", name: "Composer 2.5" },
    ];
    policies["subscription:cursor"] = { parent, configuredModels: [parent[2]], inheritParent: false };
    renderPage("AGENT_HARNESS_CURSOR", true, undefined, { subscriptionProvider: "cursor" });
    const user = userEvent.setup();
    const cursor = within(await screen.findByRole("group", { name: "Grok Build Models" }));
    const other = within(screen.getByRole("group", { name: "Other Models" }));
    expect(cursor.getByRole("checkbox", { name: "Composer 2.5" })).toBeVisible();
    expect(other.getByRole("checkbox", { name: "Claude Opus 5" })).toBeVisible();
    const classic = screen.getByRole("checkbox", { name: "Auto Cost" });
    expect(classic).toBeChecked();
    await user.click(classic);
    await user.click(screen.getByRole("checkbox", { name: "Auto (configurable)" }));
    await user.click(screen.getByRole("button", { name: "Save models" }));
    expect(saveModels).toHaveBeenCalledWith({
      provider: "cursor",
      fundingSource: "subscription",
      allowedModels: ["auto-smart"],
      inheritParent: false,
    });
  });
}

export function cursorSourceCases(
  switchSource: ReturnType<typeof vi.fn>,
  saveAssignment: ReturnType<typeof vi.fn>,
  setCursorEnabled: (enabled: boolean) => void,
) {
  const enableCursor = () => setCursorEnabled(true);
  it("identifies a configured default owner without a ready connection", async () => {
    enableCursor();
    renderPage("AGENT_HARNESS_CURSOR", true, undefined, {
      subscriptionProvider: "cursor",
      codexDefaultOwnerId: "other",
    });
    expect(await screen.findByText("This owner does not have a ready Grok Build connection.")).toBeVisible();
    expect(await screen.findByText("Other member")).toBeVisible();
  });

  it("asks for a replacement when the default owner has left", async () => {
    enableCursor();
    renderPage("AGENT_HARNESS_CURSOR", true, undefined, {
      subscriptionProvider: "cursor",
      codexDefaultOwnerId: "former",
    });
    expect(await screen.findByText("This owner is no longer a member. Select a different owner.")).toBeVisible();
  });

  it("warns when the connected default owner has no usable models", async () => {
    enableCursor();
    vi.mocked(factoriesListFactoryCursorUsage).mockResolvedValueOnce({
      data: { members: [{ userId: "me", displayName: "Current member" }] },
    } as never);
    vi.mocked(factoriesListFactoryOwnerEligibility).mockResolvedValue({
      data: { subscription: true, members: [{ userId: "me", eligible: false }] },
    } as never);
    renderPage("AGENT_HARNESS_CURSOR", true, undefined, { subscriptionProvider: "cursor", codexDefaultOwnerId: "me" });
    expect(await screen.findByText(/this owner has no usable grok build models/i)).toBeVisible();
    expect(screen.queryByText(/does not have a ready grok build connection/i)).not.toBeInTheDocument();
    vi.mocked(factoriesListFactoryCursorUsage).mockResolvedValueOnce({
      data: { members: [{ userId: "me", displayName: "Current member" }] },
    } as never);
    vi.mocked(factoriesListFactoryOwnerEligibility).mockResolvedValue({
      data: { subscription: true, members: [{ userId: "me", eligible: true }] },
    } as never);
    const refresh = screen.getByRole("button", { name: "Refresh owner status" });
    await userEvent.setup().click(refresh);
    await waitFor(() => expect(refresh).toBeEnabled());
    expect(screen.queryByText(/this owner has no usable grok build models/i)).not.toBeInTheDocument();
  });

  it("refreshes the owner connection and eligibility after changes in another session", async () => {
    enableCursor();
    let connected = true;
    focusManager.setFocused(false);
    vi.mocked(factoriesListFactoryCursorUsage).mockImplementation(
      async () =>
        ({
          data: { members: connected ? [{ userId: "other", displayName: "Other member" }] : [] },
        }) as never,
    );
    vi.mocked(factoriesListFactoryOwnerEligibility).mockImplementation(
      async () =>
        ({
          data: { subscription: true, members: [{ userId: "other", eligible: connected }] },
        }) as never,
    );
    const client = new QueryClient();
    try {
      renderPage("AGENT_HARNESS_CURSOR", true, client, {
        subscriptionProvider: "cursor",
        codexDefaultOwnerId: "other",
      });
      await screen.findByRole("row", { name: /Other member/ });
      connected = false;
      act(() => focusManager.setFocused(true));
      expect(await screen.findByText(/this owner does not have a ready grok build connection/i)).toBeVisible();
      connected = true;
      act(() => {
        focusManager.setFocused(false);
        focusManager.setFocused(true);
      });
      expect(await screen.findByRole("row", { name: /Other member/ })).toBeVisible();
      await waitFor(() => expect(screen.getByRole("button", { name: "Refresh owner status" })).toBeEnabled());
      expect(screen.queryByText(/this owner has no usable grok build models/i)).not.toBeInTheDocument();
    } finally {
      focusManager.setFocused(undefined);
      vi.mocked(factoriesListFactoryCursorUsage)
        .mockReset()
        .mockResolvedValue({ data: { members: [] } } as never);
    }
  });

  it("checks the roster again before saying a default owner has left", async () => {
    enableCursor();
    const client = new QueryClient();
    client.setQueryData(organizationKeys.users("org-1"), { users: [] });
    let releaseRoster = () => {};
    vi.mocked(usersListUsers).mockImplementation(
      () =>
        new Promise<never>((resolve) => {
          releaseRoster = () =>
            resolve({
              data: { users: [{ metadata: { id: "new-owner" }, spec: { displayName: "New owner" } }] },
            } as never);
        }),
    );
    renderPage("AGENT_HARNESS_CURSOR", true, client, {
      subscriptionProvider: "cursor",
      codexDefaultOwnerId: "new-owner",
    });
    await waitFor(() => expect(usersListUsers).toHaveBeenCalled());
    expect(screen.getByText("This owner does not have a ready Grok Build connection.")).toBeVisible();
    expect(screen.queryByText(/This owner is no longer a member/)).not.toBeInTheDocument();
    releaseRoster();
    expect(await screen.findByText("New owner")).toBeVisible();
    expect(screen.queryByText(/This owner is no longer a member/)).not.toBeInTheDocument();
    const calls = vi.mocked(usersListUsers).mock.calls.length;
    await act(() =>
      client.refetchQueries({
        queryKey: ["factories", "org-1"],
        predicate: (query) => query.queryKey[3] === "cursor-usage",
      }),
    );
    expect(screen.getByText("New owner")).toBeVisible();
    expect(usersListUsers).toHaveBeenCalledTimes(calls);
  });

  it("shows the current plan balance for each connected Grok Build member with round robin off", async () => {
    enableCursor();
    const planPeriodEnd = new Date(Date.now() + 3600000).toISOString();
    const expired = new Date(Date.now() - 3600000).toISOString();
    vi.mocked(factoriesListFactoryCursorUsage).mockResolvedValueOnce({
      data: {
        members: [
          { userId: "me", displayName: "Current member", planUsedPercent: 0, planPeriodEnd },
          {
            userId: "other",
            displayName: "Other member",
            grokModelsUsedPercent: 2,
            otherModelsUsedPercent: 1,
            planPeriodEnd,
          },
          { userId: "new", displayName: "New member" },
          { userId: "expired", displayName: "Expired plan", planUsedPercent: 30, planPeriodEnd: expired },
        ],
      },
    } as never);
    renderPage("AGENT_HARNESS_CURSOR", true, undefined, { subscriptionProvider: "cursor", codexDefaultOwnerId: "me" });
    const other = await screen.findByRole("row", { name: /Other member/ });
    expect(other).toHaveTextContent(/Grok Models.*2% used.*Other Models.*1% used/);
    expect(screen.getByRole("row", { name: /Current member/ })).toHaveTextContent("100% remaining");
    expect(screen.getByRole("row", { name: /New member/ })).toHaveTextContent(/usage unavailable/i);
    expect(screen.getByRole("row", { name: /Expired plan/ })).toHaveTextContent(/usage unavailable/i);
    const user = userEvent.setup();
    await user.click(within(other).getByRole("button", { name: "Options for Other member" }));
    const menu = screen.getByRole("menu");
    expect(within(menu).getByRole("time")).toHaveAttribute("datetime", planPeriodEnd);
    await user.click(within(menu).getByRole("menuitem", { name: "Set as default task owner" }));
    const save = await screen.findByRole("button", { name: "Save default owner" });
    await waitFor(() => expect(save).toBeEnabled());
    await user.click(save);
    expect(switchSource).toHaveBeenCalledWith(
      expect.objectContaining({ source: "cursor-subscription", defaultOwnerId: "other" }),
    );
  });

  it("saves a rotation of eligible Grok Build members without changing the default owner", async () => {
    enableCursor();
    renderPage("AGENT_HARNESS_CURSOR", true, undefined, {
      subscriptionProvider: "cursor",
      codexDefaultOwnerId: "other",
    });
    const user = userEvent.setup();
    const rotation = await screen.findByRole("switch", { name: "Round robin" });
    await waitFor(() => expect(rotation).toBeEnabled());
    await user.click(rotation);
    expect(screen.queryByRole("checkbox", { name: "Include Current member" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("checkbox", { name: "Include Other member" }));
    await user.click(screen.getByRole("button", { name: "Save assignment" }));
    await waitFor(() =>
      expect(saveAssignment).toHaveBeenCalledWith({
        codexAssignmentMode: "round_robin",
        codexAssignmentMemberIds: ["other"],
      }),
    );
    expect(switchSource).not.toHaveBeenCalled();
  });

  it("switches to Grok Build without opt-in when there is no hosted default", async () => {
    vi.mocked(organizationsDescribeOrganizationWorkspaceUsage).mockResolvedValue({
      data: { selfHosted: true },
    } as never);
    vi.mocked(factoriesListFactoryOwnerEligibility).mockImplementation(
      async (options) =>
        ({
          data: {
            members:
              options?.query?.prospectiveSubscriptionProvider === "cursor" ? [{ userId: "other", eligible: true }] : [],
            affectedAutomations: ["Fix failing tests"],
          },
        }) as never,
    );
    renderPage("AGENT_HARNESS_SUPERPLANE");
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Change model source" }));
    await user.click(await screen.findByRole("button", { name: "Select Grok Build subscriptions" }));
    expect(await screen.findByText("Fix failing tests")).toBeVisible();
    expect(screen.getByRole("button", { name: "Switch to Grok Build" })).toBeDisabled();
    await user.click(screen.getByRole("combobox", { name: "Default task owner (required)" }));
    await user.click(await screen.findByRole("option", { name: "Other member" }));
    expect(switchSource).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Switch to Grok Build" }));
    expect(switchSource).toHaveBeenCalledWith({
      source: "cursor-subscription",
      defaultOwnerId: "other",
      apiKey: undefined,
    });
    expect(await screen.findByRole("group", { name: "Grok Build subscription models" })).toBeVisible();
  });

  it("refreshes a connected member’s missing catalog and still waits for switch confirmation", async () => {
    enableCursor();
    let refreshed = false;
    vi.mocked(meDescribeCursorConnection).mockResolvedValue({
      data: { connection: { status: "ready", available: true } },
    } as never);
    vi.mocked(organizationsListSelectableLlmModels).mockImplementation(
      async () =>
        ({
          data: refreshed
            ? { catalogStatus: "ready", models: [{ model: { id: "composer" } }] }
            : { catalogStatus: "refresh_required" },
        }) as never,
    );
    vi.mocked(meRefreshCursorModels).mockImplementation(async () => {
      refreshed = true;
      return { data: { status: "refreshed" } } as never;
    });
    vi.mocked(factoriesListFactoryOwnerEligibility).mockImplementation(
      async () =>
        ({
          data: { members: [{ userId: "me", eligible: refreshed }] },
        }) as never,
    );
    renderPage("AGENT_HARNESS_SUPERPLANE");
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Change model source" }));
    await user.click(screen.getByRole("button", { name: "Select Grok Build subscriptions" }));
    await user.click(await screen.findByRole("button", { name: "Connect Grok Build" }));
    await user.click(await screen.findByRole("button", { name: "Refresh models" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Switch to Grok Build" })).toBeEnabled());
    expect(switchSource).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.getByRole("status", { name: "SuperPlane is active" })).toBeVisible();
  });

  it.each(["back", "close", "revocation", "lost response", "unmount", "unmount during reconciliation"])(
    "cancels a Grok Build sign-in started by the switch on %s",
    async (action) => {
      enableCursor();
      const openTab = vi
        .spyOn(window, "open")
        .mockImplementation(() => null)
        .mockClear();
      let attemptId: string | undefined;
      const response = () =>
        ({
          data: {
            connection: {
              status: attemptId ? "pending" : "disconnected",
              available: true,
              attemptId,
              loginUrl: attemptId ? "https://cursor.com/login" : undefined,
            },
          },
        }) as never;
      let releaseStart = () => {};
      const client = new QueryClient();
      const startGate = new Promise<void>((resolve) => {
        releaseStart = resolve;
      });
      let reconciling = false;
      vi.mocked(meDescribeCursorConnection).mockImplementation(async (options) => {
        if (attemptId && action === "unmount during reconciliation") {
          reconciling = true;
          const signal = options?.signal;
          await new Promise<void>((resolve) => signal?.addEventListener("abort", () => resolve(), { once: true }));
        }
        return response();
      });
      vi.mocked(meStartCursorConnection).mockImplementation(async (options) => {
        attemptId = options?.body?.attemptId;
        if (action === "revocation" || action === "unmount") await startGate;
        if (action === "lost response" || action === "unmount during reconciliation") {
          throw new TypeError("Connection lost");
        }
        return response();
      });
      vi.mocked(meCancelCursorConnection)
        .mockReset()
        .mockImplementation(async () => {
          attemptId = undefined;
          return response();
        });
      const view = renderPage("AGENT_HARNESS_SUPERPLANE", false, client);
      const user = userEvent.setup();
      await user.click(await screen.findByRole("button", { name: "Change model source" }));
      await user.click(screen.getByRole("button", { name: "Select Grok Build subscriptions" }));
      await user.click(await screen.findByRole("button", { name: "Connect Grok Build" }));
      await user.click(await screen.findByRole("button", { name: "Sign in to Grok Build" }));
      await waitFor(() => expect(attemptId).toBeDefined());
      const cancelCalls = action === "revocation" ? [attemptId, attemptId] : [attemptId];
      if (action === "revocation") {
        vi.mocked(organizationsListSelectableLlmModels).mockResolvedValue({
          data: { catalogStatus: "ready", models: [{ model: { id: "composer" } }] },
        } as never);
        act(() => client.setQueryData(["cursor-connection", "org-1", "me"], { status: "ready", available: true }));
        await screen.findByText("Waiting for Grok Build sign-in to finish…");
        expect(screen.getByRole("heading", { name: "Connect Grok Build" })).toBeVisible();
        vi.mocked(meCancelCursorConnection).mockRejectedValueOnce(new TypeError("Connection lost"));
        setCursorEnabled(false);
        view.rerender(modelsPage("AGENT_HARNESS_SUPERPLANE", false, client));
        await retryRevokedCancellation(releaseStart, user, () => {
          setCursorEnabled(true);
          view.rerender(modelsPage("AGENT_HARNESS_SUPERPLANE", false, client));
        });
        expect(openTab).not.toHaveBeenCalled();
      } else if (action.startsWith("unmount")) {
        if (action === "unmount during reconciliation") await waitFor(() => expect(reconciling).toBe(true));
        view.unmount();
        await act(async () => releaseStart());
        expect(openTab).not.toHaveBeenCalled();
      } else {
        const cancel = await screen.findByRole("button", { name: "Cancel sign-in" });
        if (action === "back") await user.click(screen.getByRole("button", { name: "Back to owner selection" }));
        else if (action === "close") await user.keyboard("{Escape}");
        else await user.click(cancel);
      }
      await waitFor(() =>
        expect(vi.mocked(meCancelCursorConnection).mock.calls.map(([options]) => options?.body?.attemptId)).toEqual(
          cancelCalls,
        ),
      );
    },
  );

  cursorRevokedCleanupCases(enableCursor, setCursorEnabled);
  cursorOfflineCleanupCases(enableCursor);

  it.each(["Back", "Escape"])("leaves another view's pending sign-in alone on %s", async (action) => {
    enableCursor();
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
    enableCursor();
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

  it("closes setup without sending Cancel after Start rejects an ID as too far in the future", async () => {
    enableCursor();
    const message = "Your device time is ahead of the server.";
    vi.mocked(meDescribeCursorConnection).mockResolvedValue({
      data: { connection: { status: "disconnected", available: true } },
    } as never);
    vi.mocked(meStartCursorConnection).mockRejectedValue({
      message,
      details: [{ domain: "superplane.com", reason: "CURSOR_ATTEMPT_ID_FUTURE" }],
    });
    vi.mocked(meCancelCursorConnection).mockReset().mockRejectedValue(new Error("Future ID"));
    renderPage("AGENT_HARNESS_SUPERPLANE");
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Change model source" }));
    await user.click(screen.getByRole("button", { name: "Select Grok Build subscriptions" }));
    await user.click(await screen.findByRole("button", { name: "Connect Grok Build" }));
    await user.click(await screen.findByRole("button", { name: "Sign in to Grok Build" }));
    await screen.findByText(message);
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(meCancelCursorConnection).not.toHaveBeenCalled();
  });

  it("keeps switch-away available when the Grok Build flag is off", async () => {
    renderPage("AGENT_HARNESS_CURSOR", true, undefined, { subscriptionProvider: "cursor" });
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Change model source" }));
    expect(screen.queryByText("Grok Build subscriptions", { selector: "h3" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Select SuperPlane" }));
    await user.click(screen.getByRole("button", { name: "Switch to SuperPlane" }));
    expect(switchSource).toHaveBeenCalledWith({ source: "hosted", apiKey: undefined });
  });
}
