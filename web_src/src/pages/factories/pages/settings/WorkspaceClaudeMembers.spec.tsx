import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "bun:test";

import { factoriesListFactoryClaudeUsage } from "@/api-client";
import { ModelSourceBody } from "./llmModelSourceBody";
import { WorkspaceClaudeMembers } from "./WorkspaceClaudeMembers";

vi.mock("@/api-client", () => ({
  factoriesListFactoryClaudeUsage: vi.fn(),
}));

function renderWithQuery(node: React.ReactNode) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={queryClient}>{node}</QueryClientProvider>);
}

describe("Claude subscription workspace models", () => {
  beforeEach(() => {
    vi.mocked(factoriesListFactoryClaudeUsage)
      .mockReset()
      .mockResolvedValue({
        data: {
          members: [
            {
              userId: "user-1",
              displayName: "Ada Lovelace",
              email: "ada@example.com",
              observedAt: new Date().toISOString(),
              windows: [{ id: "five_hour", label: "5-hour limit", usedPercent: 25 }],
            },
          ],
          availableModels: ["sonnet", "opus", "haiku", "claude-opus-4-5"],
        },
      } as never);
  });

  it("lists the models of the connected Claude subscriptions", async () => {
    renderWithQuery(
      <ModelSourceBody
        source="claude-subscription"
        providers={[]}
        currentProvider={null}
        organizationId="org-1"
        factoryId="factory-1"
        byokQueries={{}}
        canUpdate
        integrationsHref="/org-1/integrations"
      />,
    );

    expect(await screen.findByText("Claude Sonnet (default)")).toBeInTheDocument();
    expect(screen.getByText("Claude Opus")).toBeInTheDocument();
    expect(screen.getByText("Claude Haiku")).toBeInTheDocument();
    expect(screen.getByText("claude-opus-4-5")).toBeInTheDocument();
  });

  it("shows the remaining usage of each connected member", async () => {
    renderWithQuery(
      <WorkspaceClaudeMembers
        organizationId="org-1"
        factoryId="factory-1"
        canUpdate
        onChangeDefaultOwner={() => undefined}
      />,
    );

    expect(await screen.findByText("Ada Lovelace")).toBeInTheDocument();
    expect(screen.getByText("75% remaining")).toBeInTheDocument();
    expect(screen.getByText("5-hour limit")).toBeInTheDocument();
  });

  it("says when no member connected a Claude subscription", async () => {
    vi.mocked(factoriesListFactoryClaudeUsage).mockResolvedValue({ data: { members: [] } } as never);
    renderWithQuery(
      <WorkspaceClaudeMembers
        organizationId="org-1"
        factoryId="factory-1"
        canUpdate
        onChangeDefaultOwner={() => undefined}
      />,
    );

    expect(await screen.findByText("No members have a connected Claude subscription.")).toBeInTheDocument();
  });
});
