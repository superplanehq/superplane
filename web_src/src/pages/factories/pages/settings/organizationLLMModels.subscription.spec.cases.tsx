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
import { modelsPage, renderPage } from "./organizationLLMModels.spec.render";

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

export function subscriptionModelSourceSwitchCases({
  setConnection,
  switchSource,
  setClaudeAccess,
}: SubscriptionSwitchMocks & {
  setClaudeAccess: (enabled: boolean, loading?: boolean) => void;
}) {
  it("can retry a failed member usage request", async () => {
    vi.mocked(factoriesListFactoryCodexUsage).mockRejectedValueOnce(new Error("Unavailable"));
    renderPage("AGENT_HARNESS_CODEX", true);
    await userEvent.setup().click(await screen.findByRole("button", { name: "Try again" }));
    expect(await screen.findByText("Other member")).toBeInTheDocument();
  });

  claudeAccessCases(setClaudeAccess);

  it("lets an admin leave a disabled Claude subscription without loading its usage", async () => {
    setClaudeAccess(false);
    vi.mocked(factoriesListFactoryClaudeUsage).mockClear();
    renderPage("AGENT_HARNESS_CLAUDE_CODE", true, undefined, { subscriptionProvider: "claude" });
    const user = userEvent.setup();
    expect(await screen.findByRole("status", { name: "Model source unavailable" })).toBeVisible();
    expect(screen.getByTestId("factory-settings-llm-models")).not.toHaveTextContent(/Claude/i);
    await user.click(await screen.findByRole("button", { name: "Change model source" }));
    expect(screen.queryByText("Claude subscriptions", { selector: "h3" })).not.toBeInTheDocument();
    expect(factoriesListFactoryClaudeUsage).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "Select ChatGPT subscriptions" })).toBeEnabled();
    await user.click(screen.getByRole("button", { name: "Select SuperPlane" }));
    expect(screen.getByRole("dialog")).not.toHaveTextContent(/Claude/i);
    await user.click(screen.getByRole("button", { name: "Switch to SuperPlane" }));
    expect(switchSource).toHaveBeenCalledWith({ source: "hosted", apiKey: undefined });
  });

  it.each([
    { scenario: "in Cloud with a hosted default", usage: { ...hostedDefault, selfHosted: false } },
    { scenario: "in Cloud without a hosted default", usage: { selfHosted: false } },
    { scenario: "when the deployment is unknown", usage: {} },
    { scenario: "on a self-hosted instance with a hosted default", usage: { ...hostedDefault, selfHosted: true } },
  ])("does not offer Claude without opt-in $scenario", async ({ usage }) => {
    setClaudeAccess(false);
    vi.mocked(organizationsDescribeOrganizationWorkspaceUsage).mockResolvedValue({ data: usage } as never);
    renderPage("AGENT_HARNESS_SUPERPLANE", false);
    await userEvent.setup().click(await screen.findByRole("button", { name: "Change model source" }));
    const chooser = screen.getByRole("dialog", { name: "Change model source" });
    expect(within(chooser).getByRole("button", { name: "Select ChatGPT subscriptions" })).toBeEnabled();
    expect(within(chooser).queryByRole("button", { name: "Select Claude subscriptions" })).not.toBeInTheDocument();
  });

  it("switches to Claude without opt-in on a self-hosted instance without a hosted default", async () => {
    setClaudeAccess(false);
    vi.mocked(organizationsDescribeOrganizationWorkspaceUsage).mockResolvedValue({
      data: { selfHosted: true },
    } as never);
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

  subscriptionSignInCases({ setConnection, switchSource });

  it("warns about replacing intake owners and changes the default owner while Codex stays active", async () => {
    setConnection({ status: "ready", eligible: true, availableModels: ["gpt-5.4"] });
    renderPage("AGENT_HARNESS_CODEX", true);
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Options for Other member" }));
    await user.click(screen.getByRole("menuitem", { name: "Set as default task owner" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(/Replaces every default owner, including scheduled intakes/)).toBeInTheDocument();
    expect(within(dialog).getByRole("combobox", { name: "Default task owner (required)" })).toHaveTextContent(
      "Other member",
    );
    await user.click(within(dialog).getByRole("button", { name: "Save default owner" }));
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

function claudeAccessCases(setClaudeAccess: (enabled: boolean, loading?: boolean) => void) {
  it("waits for access before showing the active Claude model source", async () => {
    setClaudeAccess(false, true);
    const args = ["AGENT_HARNESS_CLAUDE_CODE", true, new QueryClient(), { subscriptionProvider: "claude" }] as const;
    const view = renderPage(...args);
    expect(screen.queryAllByText("Model source unavailable")).toHaveLength(0);
    setClaudeAccess(true);
    view.rerender(modelsPage(...args));
    expect(await screen.findByRole("status", { name: "Claude subscriptions is active" })).toBeVisible();
  });

  it("keeps a revoked Claude switch dialog closed after access returns", async () => {
    const args = ["AGENT_HARNESS_SUPERPLANE", false, new QueryClient()] as const;
    const view = renderPage(...args);
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Change model source" }));
    await user.click(screen.getByRole("button", { name: "Select Claude subscriptions" }));
    expect(await screen.findByRole("dialog", { name: "Switch to Claude Code" })).toBeVisible();
    setClaudeAccess(false);
    view.rerender(modelsPage(...args));
    expect(screen.queryAllByRole("dialog")).toHaveLength(0);
    setClaudeAccess(true);
    view.rerender(modelsPage(...args));
    expect(screen.queryAllByRole("dialog")).toHaveLength(0);
  });

  it("retries failed Claude access checks without closing the switch dialog", async () => {
    setClaudeAccess(false);
    const usage = vi.mocked(organizationsDescribeOrganizationWorkspaceUsage);
    usage.mockRejectedValueOnce(new Error("Unavailable")).mockResolvedValue({ data: { selfHosted: true } } as never);
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderPage("AGENT_HARNESS_SUPERPLANE", false, client);
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Change model source" }));
    const chooser = within(screen.getByRole("dialog", { name: "Change model source" }));
    expect(chooser.getByRole("button", { name: "Select ChatGPT subscriptions" })).toBeEnabled();
    await user.click(await chooser.findByRole("button", { name: "Try again" }));
    await user.click(await chooser.findByRole("button", { name: "Select Claude subscriptions" }));

    const switchDialog = within(screen.getByRole("dialog", { name: "Switch to Claude Code" }));
    await user.click(await switchDialog.findByRole("combobox", { name: "Default task owner (required)" }));
    await user.click(await screen.findByRole("option", { name: "Other member" }));
    usage.mockRejectedValueOnce(new Error("Unavailable"));
    await act(async () => client.invalidateQueries({ queryKey: ["organizations", "org-1", "workspace-usage"] }));
    const retry = await within(screen.getByRole("dialog", { name: "Switch to Claude Code" })).findByRole("button", {
      name: "Try again",
    });
    expect(switchDialog.getByRole("button", { name: "Switch to Claude Code" })).toBeDisabled();
    await user.click(retry);
    await waitFor(() => expect(switchDialog.getByRole("button", { name: "Switch to Claude Code" })).toBeEnabled());
    expect(switchDialog.getByRole("combobox", { name: "Default task owner (required)" })).toHaveTextContent(
      "Other member",
    );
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
