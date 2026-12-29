import { QueryClient } from "@tanstack/react-query";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "bun:test";
import {
  factoriesListFactoryOwnerEligibility,
  factoriesListFactoryClaudeUsage,
  factoriesListFactoryCodexUsage,
  meDescribeClaudeConnection,
  meStartClaudeConnection,
  meCancelCodexConnection,
  organizationsDescribeOrganizationWorkspaceUsage,
  type FactoriesFactoryCodexConnection,
} from "@/api-client";
import { REFUND_FACTORY } from "../../__fixtures__/factoryPageResponses";
import { factoryCodexConnectionKey } from "../onboarding/useFactoryCodexConnection";
import { claudeConnectionKey } from "../../claude/useClaudeConnection";
import { renderPage } from "./organizationLLMModels.spec.render";

export const hostedDefault = { defaultHostedProvider: "openrouter", defaultHostedModel: "openai/gpt-5" };

function expectSingleDialog(name: string) {
  expect(screen.getAllByRole("dialog", { hidden: true })).toHaveLength(1);
  expect(screen.getByRole("dialog", { name })).toBeInTheDocument();
}

function mockSubscriptionSignIn(isConnected: () => boolean) {
  vi.mocked(meDescribeClaudeConnection).mockImplementation(
    async () =>
      ({
        data: { connection: { status: isConnected() ? "ready" : "disconnected", eligible: true } },
      }) as never,
  );
  vi.mocked(meStartClaudeConnection).mockResolvedValue({
    data: { connection: { status: "pending", eligible: true } },
  } as never);
  vi.mocked(factoriesListFactoryClaudeUsage).mockResolvedValue({ data: { members: [] } } as never);
  vi.mocked(factoriesListFactoryOwnerEligibility).mockImplementation(
    async () =>
      ({
        data: {
          subscription: true,
          ownershipChangeAllowed: true,
          members: [{ userId: "me", eligible: isConnected() }],
        },
      }) as never,
  );
}

type SubscriptionSwitchMocks = {
  setConnection: (connection: FactoriesFactoryCodexConnection) => void;
  switchSource: ReturnType<typeof vi.fn>;
};

export function subscriptionModelSourceSwitchCases({ setConnection, switchSource }: SubscriptionSwitchMocks) {
  it("can retry a failed member usage request", async () => {
    vi.mocked(factoriesListFactoryCodexUsage).mockRejectedValueOnce(new Error("Unavailable"));
    renderPage("AGENT_HARNESS_CODEX", true);
    await userEvent.setup().click(await screen.findByRole("button", { name: "Try again" }));
    expect(await screen.findByText("Other member")).toBeInTheDocument();
  });

  it.each([
    { scenario: "in Cloud with a hosted default", usage: { ...hostedDefault, selfHosted: false } },
    { scenario: "on a self-hosted instance without a hosted default", usage: { selfHosted: true } },
  ])("switches to Claude $scenario", async ({ usage }) => {
    vi.mocked(organizationsDescribeOrganizationWorkspaceUsage).mockResolvedValue({ data: usage } as never);
    vi.mocked(factoriesListFactoryClaudeUsage).mockResolvedValue({ data: { members: [] } } as never);
    renderPage("AGENT_HARNESS_CODEX", true);
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Change model source" }));
    await user.click(await screen.findByRole("button", { name: "Select Claude subscriptions" }));
    await user.click(await screen.findByRole("combobox", { name: "Default task owner (required)" }));
    await user.click(await screen.findByRole("option", { name: "Other member" }));
    await user.click(screen.getByRole("button", { name: "Switch to Claude Code" }));
    expect(switchSource).toHaveBeenCalledWith({
      source: "claude-subscription",
      defaultOwnerId: "other",
      apiKey: undefined,
    });
  });

  it("offers hosted models and API keys instead of Claude and ChatGPT during setup with a hosted default", async () => {
    renderPage(undefined, false, undefined, { completedAt: undefined });
    await userEvent.setup().click(screen.getByRole("button", { name: "Change model source" }));
    const picker = within(screen.getByRole("group", { name: "Model source" }));
    expect(picker.getByRole("heading", { name: "SuperPlane" })).toBeInTheDocument();
    expect(picker.getByRole("button", { name: "Select Your API key" })).toBeEnabled();
    expect(picker.queryByRole("button", { name: "Select ChatGPT subscriptions" })).not.toBeInTheDocument();
    expect(picker.queryByRole("button", { name: "Select Claude subscriptions" })).not.toBeInTheDocument();
  });

  it("offers Claude and ChatGPT during setup without a hosted default", async () => {
    vi.mocked(organizationsDescribeOrganizationWorkspaceUsage).mockResolvedValue({ data: {} } as never);
    renderPage(undefined, false, undefined, { completedAt: undefined });
    await userEvent.setup().click(screen.getByRole("button", { name: "Change model source" }));
    expect(await screen.findByRole("button", { name: "Select ChatGPT subscriptions" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "Select Claude subscriptions" })).toBeEnabled();
  });

  it.each([
    { provider: "claude", harness: "AGENT_HARNESS_CLAUDE_CODE" },
    { provider: "codex", harness: "AGENT_HARNESS_CODEX" },
  ] as const)(
    "keeps saved $provider details readable but blocks owner and assignment edits during hosted setup",
    async ({ provider, harness }) => {
      vi.mocked(factoriesListFactoryClaudeUsage).mockResolvedValue({
        data: { members: [{ userId: "other", displayName: "Other member" }] },
      } as never);
      renderPage(harness, true, undefined, {
        completedAt: undefined,
        subscriptionProvider: provider,
        codexAssignmentMode: "round_robin",
        codexAssignmentMemberIds: ["other"],
      });
      const user = userEvent.setup();
      await user.click(await screen.findByRole("button", { name: "Options for Other member" }));
      expect(screen.getByText("Subscription details")).toBeVisible();
      expect(screen.getByRole("menuitem", { name: "Set as default task owner" }).getAttribute("aria-disabled")).toBe(
        "true",
      );
      await user.keyboard("{Escape}");
      const rotation = screen.getByRole("switch", { name: "Round robin" });
      expect(rotation).toBeChecked();
      expect(rotation).toBeDisabled();
      expect(screen.getByRole("button", { name: "Save assignment" })).toBeDisabled();
      await user.click(screen.getByRole("button", { name: "Change model source" }));
      expect(screen.getByRole("button", { name: "Select SuperPlane" })).toBeEnabled();
    },
  );

  subscriptionSignInCases({ setConnection, switchSource });

  it.each([
    { scenario: "after setup", usage: hostedDefault, onboarding: undefined },
    { scenario: "during setup without a hosted default", usage: {}, onboarding: { completedAt: undefined } },
  ])("warns about replacing intake owners and changes the Codex owner $scenario", async ({ usage, onboarding }) => {
    setConnection({ status: "ready", eligible: true, availableModels: ["gpt-5.4"] });
    vi.mocked(organizationsDescribeOrganizationWorkspaceUsage).mockResolvedValue({ data: usage } as never);
    renderPage("AGENT_HARNESS_CODEX", true, undefined, onboarding);
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Options for Other member" }));
    const changeOwner = screen.getByRole("menuitem", { name: "Set as default task owner" });
    await waitFor(() => expect(changeOwner.getAttribute("aria-disabled")).toBeNull(), { timeout: 5000 });
    await user.click(changeOwner);
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(/Replaces every default owner, including scheduled intakes/)).toBeInTheDocument();
    const saveOwner = within(dialog).getByRole<HTMLButtonElement>("button", { name: "Save default owner" });
    await waitFor(() => expect(saveOwner.disabled).toBe(false), { timeout: 5000 });
    expect(within(dialog).getByRole("combobox", { name: "Default task owner (required)" })).toHaveTextContent(
      "Other member",
    );
    await user.click(saveOwner);
    expect(switchSource).toHaveBeenCalledWith({ source: "subscription", defaultOwnerId: "other", apiKey: undefined });
  });

  it("warns about replacing intake owners before the first switch to Codex", async () => {
    renderPage("AGENT_HARNESS_SUPERPLANE");
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Change model source" }));
    await user.click(screen.getByRole("button", { name: "Select ChatGPT subscriptions" }));
    expect(await screen.findByText(/Replaces every default owner, including scheduled intakes/)).toBeInTheDocument();
  });

  it("switches a subscription workspace back to hosted models", async () => {
    setConnection({ status: "ready", eligible: true, availableModels: ["gpt-5.4"] });
    renderPage("AGENT_HARNESS_CODEX", true);
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Change model source" }));
    await user.click(screen.getByRole("button", { name: "Select SuperPlane" }));
    await user.click(screen.getByRole("button", { name: "Switch to SuperPlane" }));
    expect(switchSource).toHaveBeenCalledWith({ source: "hosted", apiKey: undefined });
    expect(await screen.findByRole("status", { name: "SuperPlane is active" })).toBeInTheDocument();
  });
}

function subscriptionSignInCases({ setConnection, switchSource }: SubscriptionSwitchMocks) {
  it.each([
    { name: "ChatGPT", agent: "Codex", start: "Connect ChatGPT", source: "subscription" },
    { name: "Claude", agent: "Claude Code", start: "Start sign-in", source: "claude-subscription" },
  ])(
    "returns from $name sign-in to owner selection and requires explicit confirmation",
    async ({ name, agent, start, source }) => {
      setConnection({ status: "disconnected", eligible: true });
      let connected = false;
      mockSubscriptionSignIn(() => connected);
      const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      renderPage("AGENT_HARNESS_SUPERPLANE", false, client);
      const user = userEvent.setup();
      await user.click(await screen.findByRole("button", { name: "Change model source" }));
      await user.click(screen.getByRole("button", { name: `Select ${name} subscriptions` }));
      expectSingleDialog(`Switch to ${agent}`);
      expect(screen.getByRole("button", { name: `Switch to ${agent}` })).toBeDisabled();
      await waitFor(() => expect(screen.queryAllByRole("combobox").length).toBe(0));
      await user.click(
        await screen.findByRole("button", { name: `Connect ${name === "Claude" ? "Claude" : "Codex"}` }),
      );
      expectSingleDialog(`Connect ${agent}`);
      await user.click(await screen.findByRole("button", { name: start }));
      const connection = { status: "ready", eligible: true, availableModels: ["gpt-5.4"] };
      connected = true;
      setConnection(connection);
      await act(async () =>
        client.setQueryData(
          name === "Claude"
            ? claudeConnectionKey("org-1", "me")
            : factoryCodexConnectionKey("org-1", REFUND_FACTORY.id ?? "factory-1", "me"),
          connection,
        ),
      );
      await waitFor(() => expect(screen.getByRole("button", { name: `Switch to ${agent}` })).toBeEnabled());
      expectSingleDialog(`Switch to ${agent}`);
      expect(screen.getByRole("combobox", { name: "Default task owner (required)" })).toBeEnabled();
      expect(switchSource).not.toHaveBeenCalled();
      await user.click(screen.getByRole("button", { name: `Switch to ${agent}` }));
      expect(switchSource).toHaveBeenCalledWith({ source, defaultOwnerId: "me", apiKey: undefined });
      expect(await screen.findByRole("status", { name: `${name} subscriptions is active` })).toBeInTheDocument();
    },
  );

  it("lets a disconnected admin select another connected member and retry a failed switch", async () => {
    setConnection({ status: "disconnected", eligible: true });
    switchSource.mockRejectedValueOnce(new Error("The intake configuration changed."));
    renderPage("AGENT_HARNESS_SUPERPLANE");
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Change model source" }));
    await user.click(screen.getByRole("button", { name: "Select ChatGPT subscriptions" }));
    await user.click(screen.getByRole("combobox", { name: "Default task owner (required)" }));
    await user.click(await screen.findByRole("option", { name: "Other member" }));
    await user.click(screen.getByRole("button", { name: "Switch to Codex" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("The intake configuration changed.");
    expect(switchSource).toHaveBeenCalledWith({ source: "subscription", defaultOwnerId: "other", apiKey: undefined });
    await user.click(screen.getByRole("button", { name: "Switch to Codex" }));
    await waitFor(() => expect(switchSource).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("cancels pending sign-in and returns to owner selection without switching", async () => {
    setConnection({ status: "pending", eligible: true, reservationHeld: true });
    vi.mocked(meCancelCodexConnection).mockImplementationOnce(async () => {
      const connection = { status: "disconnected", eligible: true };
      setConnection(connection);
      return { data: { connection } } as never;
    });
    renderPage("AGENT_HARNESS_SUPERPLANE");
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Change model source" }));
    await user.click(screen.getByRole("button", { name: "Select ChatGPT subscriptions" }));
    await user.click(await screen.findByRole("button", { name: "Connect Codex" }));
    await screen.findByText("Wait for the ChatGPT sign-in code.");
    expectSingleDialog("Connect Codex");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(meCancelCodexConnection).toHaveBeenCalledTimes(1);
    await screen.findByRole("dialog", { name: "Switch to Codex" });
    expectSingleDialog("Switch to Codex");
    expect(switchSource).not.toHaveBeenCalled();
    expect(screen.getByRole("status", { name: "SuperPlane is active", hidden: true })).toBeInTheDocument();
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Cancel" }));
    expect(switchSource).not.toHaveBeenCalled();
    expect(screen.getByRole("status", { name: "SuperPlane is active" })).toBeInTheDocument();
  });
}
