import { screen, waitFor, within } from "@testing-library/react";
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
import { renderPage } from "./organizationLLMModels.spec.render";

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
  enableCursor: () => void,
) {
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
    vi.mocked(factoriesListFactoryOwnerEligibility).mockResolvedValue({
      data: { members: [{ userId: "other", eligible: true }], affectedAutomations: ["Fix failing tests"] },
    } as never);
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

  it.each(["back", "close"])("cancels a Grok Build sign-in started by the switch on %s", async (action) => {
    enableCursor();
    let status = "disconnected";
    const response = () => ({ data: { connection: { status, available: true } } }) as never;
    vi.mocked(meDescribeCursorConnection).mockImplementation(async () => response());
    vi.mocked(meStartCursorConnection).mockImplementation(async () => {
      status = "pending";
      return response();
    });
    vi.mocked(meCancelCursorConnection)
      .mockReset()
      .mockImplementation(async () => {
        status = "disconnected";
        return response();
      });
    renderPage("AGENT_HARNESS_SUPERPLANE");
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Change model source" }));
    await user.click(screen.getByRole("button", { name: "Select Grok Build subscriptions" }));
    await user.click(await screen.findByRole("button", { name: "Connect Grok Build" }));
    await user.click(await screen.findByRole("button", { name: "Sign in to Grok Build" }));
    await screen.findByRole("button", { name: "Cancel sign-in" });
    if (action === "back") await user.click(screen.getByRole("button", { name: "Back to owner selection" }));
    else await user.keyboard("{Escape}");
    await waitFor(() => expect(meCancelCursorConnection).toHaveBeenCalledTimes(1));
    expect(switchSource).not.toHaveBeenCalled();
  });

  it("leaves a Grok Build sign-in from another view pending when the switch closes", async () => {
    enableCursor();
    vi.mocked(meDescribeCursorConnection).mockResolvedValue({
      data: { connection: { status: "pending", available: true } },
    } as never);
    vi.mocked(meCancelCursorConnection).mockClear();
    renderPage("AGENT_HARNESS_SUPERPLANE");
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Change model source" }));
    await user.click(screen.getByRole("button", { name: "Select Grok Build subscriptions" }));
    await user.click(await screen.findByRole("button", { name: "Connect Grok Build" }));
    await screen.findByRole("button", { name: "Cancel sign-in" });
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
