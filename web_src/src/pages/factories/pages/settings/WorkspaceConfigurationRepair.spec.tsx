import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "bun:test";
import { MemoryRouter, useLocation } from "react-router";
import type { FactoryConfigurationSourceState } from "../../lib/factoryConfigurationSource";
import { FactoriesLayoutContext } from "../../layout/factoriesLayoutContext";
import { WorkspaceGitHubSyncSection } from "./FactorySettingsGitHubSyncPage";

const { createTask, useCreateTask, source } = vi.hoisted(() => {
  const source: FactoryConfigurationSourceState = {
    enabled: true,
    status: "failed",
    source: {
      provider: "bitbucket",
      repository: "acme/current-config",
      branch: "main",
      manifestPath: ".superplane/main.yml",
      lineId: "line-current",
    },
    diagnosticAttempt: {
      id: "attempt-failed",
      outcome: "failed",
      commit: "22222222abcdef",
      source: {
        provider: "bitbucket",
        repository: "acme/previous-config",
        branch: "release/config",
        manifestPath: ".superplane/old.yml",
        lineId: "line-previous",
      },
      diagnostics: [
        {
          path: ".superplane/old.yml",
          field: "stages[0].automations[1].uses",
          line: 14,
          column: 15,
          message: "This built-in automation is not supported for Bitbucket workspaces.",
        },
        { path: "shared/review.yaml", field: "steps[0].prompt", line: 8, message: "Prompt is required." },
      ],
    },
  };
  const createTask = vi.fn(async (_input: { title: string; description: string }) => ({
    id: "created-task",
    number: "31",
  }));
  return { source, createTask, useCreateTask: vi.fn(() => ({ mutateAsync: createTask, isPending: false })) };
});

vi.mock("@/hooks/useFactoryData", () => ({
  useCreateWorkOrder: useCreateTask,
  useFactoryConfigurationSource: () => ({ data: source, isPending: false, isError: false, refetch: vi.fn() }),
  useConfigureFactoryConfigurationSource: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useSyncFactoryConfigurationNow: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useDisableFactoryConfigurationSource: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));
vi.mock("@/contexts/usePermissions", () => ({ usePermissions: () => ({ canAct: () => true, isLoading: false }) }));
vi.mock("./useConfigurationSourceRepositories", () => ({
  useConfigurationSourceRepositories: () => ({ repositories: [], onRefreshRepositories: vi.fn() }),
}));

function LocationProbe() {
  return <output data-testid="repair-task-path">{useLocation().pathname}</output>;
}

describe("workspace configuration repair", () => {
  it("creates the task in this factory with the failed source details and opens it", async () => {
    render(
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter>
          <FactoriesLayoutContext.Provider
            value={{
              organizationId: "org-current",
              factoryId: "factory-current",
              factoryKey: "FIX",
              factory: { id: "factory-current", key: "FIX", urlId: "abcd1234" },
              factories: [],
              openCreateWorkOrder: vi.fn(),
            }}
          >
            <WorkspaceGitHubSyncSection />
            <LocationProbe />
          </FactoriesLayoutContext.Provider>
        </MemoryRouter>
      </QueryClientProvider>,
    );
    fireEvent.click(screen.getByRole("button", { name: /^Sync status/ }));
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Fix now" })));

    expect(useCreateTask).toHaveBeenCalledWith("org-current", "factory-current");
    expect(createTask).toHaveBeenCalledTimes(1);
    const task = createTask.mock.calls[0][0];
    expect(task.title).toBe("Fix factory YAML sync errors");
    for (const detail of [
      "acme/current-config",
      "line-current",
      "acme/previous-config",
      "release/config",
      "line-previous",
      "attempt-failed",
      "22222222abcdef",
      ".superplane/old.yml:14:15",
      "stages[0].automations[1].uses",
      "This built-in automation is not supported for Bitbucket workspaces.",
      "shared/review.yaml:8",
      "steps[0].prompt",
      "Prompt is required.",
      "https://bitbucket.org/acme/current-config/src/main/.superplane/main.yml",
      "https://bitbucket.org/acme/previous-config/commits/22222222abcdef",
      "https://bitbucket.org/acme/previous-config/src/22222222abcdef/shared/review.yaml#lines-8",
    ]) {
      expect(task.description).toContain(detail);
    }
    expect(screen.getByTestId("repair-task-path")).toHaveTextContent("/org-current/workspaces/fix-abcd1234/task/31");
  });
});
