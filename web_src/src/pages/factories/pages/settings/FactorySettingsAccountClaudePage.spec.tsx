import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "bun:test";
import { MemoryRouter } from "react-router";

import { meDescribeClaudeConnection, type MeClaudeConnection } from "@/api-client";
import { REFUND_FACTORY } from "../../__fixtures__/factoryPageResponses";
import { FactorySettingsAccountClaudePage } from "./FactorySettingsAccountClaudePage";
import { FactorySettingsLayoutContext } from "./factorySettingsLayoutContext";

vi.mock("@/api-client", () => ({
  meDescribeClaudeConnection: vi.fn(),
}));

function renderPage(connection: MeClaudeConnection) {
  vi.mocked(meDescribeClaudeConnection).mockResolvedValue({ data: { connection } } as never);
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        <FactorySettingsLayoutContext.Provider
          value={{ organizationId: "org-1", factoryId: "factory-1", factory: REFUND_FACTORY }}
        >
          <FactorySettingsAccountClaudePage />
        </FactorySettingsLayoutContext.Provider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("Claude Code settings", () => {
  beforeEach(() => vi.mocked(meDescribeClaudeConnection).mockReset());

  it("shows the remaining usage and models of a connected subscription", async () => {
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
    expect(screen.getByText("Claude Sonnet (default), Claude Opus")).toBeInTheDocument();
  });

  it("explains when usage could not be read", async () => {
    renderPage({ status: "ready", eligible: true });

    expect(await screen.findByText(/Usage unavailable/)).toBeInTheDocument();
  });

  it("shows no usage before the subscription is connected", async () => {
    renderPage({ status: "disconnected", eligible: true });

    expect(await screen.findByText("Not connected")).toBeInTheDocument();
    expect(screen.queryByText(/Usage unavailable/)).not.toBeInTheDocument();
  });
});
