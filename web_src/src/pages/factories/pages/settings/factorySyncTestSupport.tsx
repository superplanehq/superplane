import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render } from "@testing-library/react";
import { vi } from "bun:test";
import { MemoryRouter } from "react-router";
import type { FactoriesFactoryConfigurationSource } from "@/api-client";
import { GitHubSyncSettings } from "./FactorySettingsGitHubSyncPage";
import type { GitHubSyncSettingsProps } from "./githubSyncSettingsTypes";
export const source: FactoriesFactoryConfigurationSource = {
  enabled: true,
  status: "failed",
  webhookStatus: "ready",
  source: {
    repository: "acme/config",
    repositoryId: "42",
    installationId: "12",
    integrationId: "connection",
    branch: "release/config",
    manifestPath: ".superplane/team.yaml",
  },
  successfulSource: { repository: "acme/previous" },
  successfulCommit: "11111111abcdef",
  successfulAt: new Date(Date.now() - 60_000).toISOString(),
  attemptedCommit: "22222222abcdef",
  latestAttempt: { commit: "22222222abcdef", source: { repository: "acme/config", branch: "release/config" } },
  diagnostics: [
    { path: "shared/review task.yaml", field: "steps[0].prompt", line: 12, column: 4, message: "Prompt is required." },
  ],
};

export function props() {
  return {
    organizationId: "org",
    factoryId: "workspace",
    source,
    repositories: [
      { fullName: "acme/config", repositoryId: "42", installationId: "12", defaultBranch: "main" },
      { fullName: "acme/another", repositoryId: "77", defaultBranch: "main" },
    ],
    canUpdate: true,
    canCreateTask: true,
    onRefreshStatus: vi.fn(),
    onRefreshRepositories: vi.fn(),
    onConfigure: vi.fn(async () => {}),
    onSync: vi.fn(async () => {}),
    onDisable: vi.fn(async () => {}),
    onFix: vi.fn(async () => {}),
    connectionsHref: "/connections",
  };
}

export function renderSettings(input: GitHubSyncSettingsProps = props()) {
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <MemoryRouter>
        <GitHubSyncSettings {...input} />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}
