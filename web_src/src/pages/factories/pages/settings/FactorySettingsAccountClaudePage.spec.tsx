import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { render, renderHook, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "bun:test";
import { MemoryRouter, Routes, Route } from "react-router";

import {
  factoriesListFactoryLlmModels,
  meCancelClaudeConnection,
  meDescribeClaudeConnection,
  meStartClaudeConnection,
  meSubmitClaudeConnectionCode,
  type MeClaudeConnection,
} from "@/api-client";
import { ModelSourceBody } from "./llmModelSourceBody";
import { REFUND_FACTORY } from "../../__fixtures__/factoryPageResponses";
import { factorySettingsSectionRoutes } from "./factorySettingsSectionRoutes";
import { experimentalFeaturesKeys } from "@/hooks/useExperimentalFeatures";
import { organizationKeys } from "@/hooks/useOrganizationData";
import { FactorySettingsLayoutContext } from "./factorySettingsLayoutContext";
import { claudeConnectionKey, useClaudeConnection } from "../../claude/useClaudeConnection";

vi.mock("@/api-client", () => ({
  factoriesListFactoryLlmModels: vi.fn(),
  meCancelClaudeConnection: vi.fn(),
  meDescribeClaudeConnection: vi.fn(),
  meStartClaudeConnection: vi.fn(),
  meSubmitClaudeConnectionCode: vi.fn(),
}));

function renderPage(connection: MeClaudeConnection, enabled = true, hosted = true) {
  vi.mocked(meDescribeClaudeConnection).mockResolvedValue({ data: { connection } } as never);
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  queryClient.setQueryData(organizationKeys.details("org-1"), {
    spec: { enabledExperimentalFeatures: enabled ? ["claude_code_byos"] : [] },
  });
  queryClient.setQueryData(experimentalFeaturesKeys.registry(), {
    features: [{ id: "claude_code_byos", released: false }],
  });
  queryClient.setQueryData(
    ["organizations", "org-1", "workspace-usage", 30],
    hosted ? { defaultHostedProvider: "anthropic", defaultHostedModel: "claude-sonnet-4-6" } : {},
  );
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={["/org-1/workspaces/RF/settings/account/claude-code"]}>
        <FactorySettingsLayoutContext.Provider
          value={{ organizationId: "org-1", factoryId: "factory-1", factory: REFUND_FACTORY }}
        >
          <Routes>
            <Route path="/:organizationId" element={<h1>Organization home</h1>} />
            <Route path="/:organizationId/workspaces/:factoryKey/settings">{factorySettingsSectionRoutes}</Route>
          </Routes>
        </FactorySettingsLayoutContext.Provider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("Claude Code settings", () => {
  beforeEach(() => {
    vi.mocked(meDescribeClaudeConnection).mockReset();
    vi.mocked(meStartClaudeConnection).mockReset();
  });

  it("redirects a deep link before loading a disabled account connection", async () => {
    renderPage({ status: "ready", eligible: true }, false);
    expect(await screen.findByRole("heading", { name: "Organization home" })).toBeInTheDocument();
    expect(meDescribeClaudeConnection).not.toHaveBeenCalled();
  });

  it("lets members manage their connection without opt-in when there is no hosted default", async () => {
    renderPage({ status: "disconnected", eligible: true }, false, false);
    expect(await screen.findByRole("button", { name: "Connect Claude" })).toBeEnabled();
  });

  it("shows remaining subscription usage without model controls", async () => {
    renderPage({
      status: "ready",
      eligible: true,
      accountLabel: "Claude Max",
      usageObservedAt: new Date().toISOString(),
      usage: [
        { id: "five_hour", label: "5-hour limit", usedPercent: 30 },
        { id: "seven_day", label: "Weekly limit", usedPercent: 60 },
      ],
      availableModels: ["sonnet", "opus"],
    });

    expect(await screen.findByText("70% remaining")).toBeInTheDocument();
    expect(screen.getByText("5-hour limit")).toBeInTheDocument();
    expect(screen.getByText("40% remaining")).toBeInTheDocument();
    expect(screen.getByText("Weekly limit")).toBeInTheDocument();
    expect(screen.queryByText("Available models")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Refresh models" })).not.toBeInTheDocument();
  });

  it("shows the resolved version in the workspace model picker", async () => {
    vi.mocked(factoriesListFactoryLlmModels).mockResolvedValue({
      data: { inheritParent: true, parent: [{ id: "sonnet", name: "Claude Sonnet 5.5" }] },
    } as never);
    render(
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <ModelSourceBody
          source="claude-subscription"
          providers={[]}
          currentProvider={null}
          organizationId="org-1"
          factoryId="factory-1"
          byokQueries={{}}
          canUpdate
          integrationsHref="/integrations"
        />
      </QueryClientProvider>,
    );
    expect(await screen.findByText("Claude Sonnet 5.5")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Refresh models" })).not.toBeInTheDocument();
    expect(meDescribeClaudeConnection).not.toHaveBeenCalled();
  });

  it("starts a new sign-in for a connected member who selects Reconnect", async () => {
    vi.mocked(meStartClaudeConnection).mockResolvedValue({ data: { connection: { status: "pending" } } } as never);
    renderPage({ status: "ready", eligible: true });
    await userEvent.setup().click(await screen.findByRole("button", { name: "Reconnect Claude" }));
    expect(meStartClaudeConnection).toHaveBeenCalledTimes(1);
    expect(await screen.findByRole("dialog", { name: "Connect Claude Code" })).toBeInTheDocument();
  });

  it("shows a code submission error only for the current sign-in attempt", async () => {
    const disconnected: MeClaudeConnection = { status: "disconnected" };
    const firstAttempt: MeClaudeConnection = {
      status: "pending",
      activeTaskId: "first-login",
      authorizeUrl: "https://claude.ai/oauth/authorize?state=first",
    };
    const secondAttempt: MeClaudeConnection = {
      status: "pending",
      activeTaskId: "second-login",
      authorizeUrl: "https://claude.ai/oauth/authorize?state=second",
    };
    vi.mocked(meSubmitClaudeConnectionCode).mockRejectedValueOnce(new Error("Code submission failed"));
    vi.mocked(meCancelClaudeConnection).mockResolvedValueOnce({ data: { connection: disconnected } } as never);
    vi.mocked(meStartClaudeConnection).mockResolvedValueOnce({ data: { connection: secondAttempt } } as never);
    renderPage(firstAttempt);
    const user = userEvent.setup();

    await user.click(await screen.findByRole("button", { name: "Continue sign-in" }));
    await user.type(screen.getByRole("textbox", { name: "Code from Claude" }), "code");
    await user.click(screen.getByRole("button", { name: "Submit code" }));
    expect(await screen.findByRole("alert")).toBeInTheDocument();

    vi.mocked(meDescribeClaudeConnection).mockResolvedValue({ data: { connection: disconnected } } as never);
    await user.click(screen.getByRole("button", { name: "Cancel sign-in" }));
    const start = await screen.findByRole("button", { name: "Start sign-in" });
    vi.mocked(meDescribeClaudeConnection).mockResolvedValue({ data: { connection: secondAttempt } } as never);
    await user.click(start);

    expect(await screen.findByRole("link", { name: "Open Claude" })).toHaveAttribute(
      "href",
      secondAttempt.authorizeUrl!,
    );
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("continues polling an active sign-in after a failed status request", async () => {
    vi.mocked(meDescribeClaudeConnection)
      .mockRejectedValueOnce(new Error("Service unavailable"))
      .mockResolvedValue({ data: { connection: { status: "ready" } } } as never);
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    queryClient.setQueryData(claudeConnectionKey("org-1"), { status: "pending", activeTaskId: "login-task" });
    const { result } = renderHook(() => useClaudeConnection("org-1"), {
      wrapper: ({ children }) => <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>,
    });

    await waitFor(() => expect(result.current.query.isError).toBe(true));
    await waitFor(() => expect(result.current.query.data?.status).toBe("ready"), { timeout: 3500 });
  });

  it("retries model discovery with the saved connection", async () => {
    const refreshing = { status: "ready", eligible: true, activeTaskId: "refresh-task" };
    vi.mocked(meStartClaudeConnection).mockResolvedValue({ data: { connection: refreshing } } as never);
    renderPage({ status: "ready", eligible: true, error: "Claude Code could not load the available models." });

    const refresh = await screen.findByRole("button", { name: "Refresh models" });
    vi.mocked(meDescribeClaudeConnection).mockResolvedValue({ data: { connection: refreshing } } as never);
    await userEvent.setup().click(refresh);

    expect(meStartClaudeConnection).toHaveBeenCalledTimes(1);
    expect(meStartClaudeConnection).toHaveBeenCalledWith(expect.objectContaining({ body: { refreshCatalog: true } }));
    expect(await screen.findByRole("button", { name: "Refreshing models..." })).toBeDisabled();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("shows a connected subscription before Claude Code reports usage", async () => {
    renderPage({ status: "ready", eligible: true });

    expect(await screen.findByText(/No usage reported yet/)).toBeInTheDocument();
  });

  it("shows no usage before the subscription is connected", async () => {
    renderPage({ status: "disconnected", eligible: true });

    expect(await screen.findByText("Not connected")).toBeInTheDocument();
    expect(screen.queryByText(/No usage reported yet/)).not.toBeInTheDocument();
  });
});
