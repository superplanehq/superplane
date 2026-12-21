import type { Meta, StoryObj } from "@storybook/react-vite";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState } from "react";
import { MemoryRouter } from "react-router";
import { http, HttpResponse } from "msw";
import { fn } from "storybook/test";

import type { FactoriesFactoryConfigurationSource } from "@/api-client";
import { GitHubSyncSettings } from "./FactorySettingsGitHubSyncPage";

const source: FactoriesFactoryConfigurationSource = {
  enabled: true,
  status: "successful",
  webhookStatus: "ready",
  source: {
    repository: "acme/workspace-config",
    repositoryId: "404",
    branch: "main",
    manifestPath: ".superplane/delivery.yaml",
  },
  successfulCommit: "7e245f845c3050fefbbf40fef7371b8f53c112a8",
  successfulAt: new Date(Date.now() - 300_000).toISOString(),
  attemptedCommit: "7e245f845c3050fefbbf40fef7371b8f53c112a8",
};

const meta = {
  title: "Pages/Factories/Agent/Repository sync",
  component: GitHubSyncSettings,
  decorators: [
    (Story) => (
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter>
          <Story />
        </MemoryRouter>
      </QueryClientProvider>
    ),
  ],
  parameters: {
    msw: {
      handlers: [
        http.get("*/api/v1/me/vcs/:provider/onboarding", () => HttpResponse.json({})),
        http.get("*/api/v1/factories/:factoryId/configuration/source/branches", () =>
          HttpResponse.json({ branches: ["main", "release"] }),
        ),
      ],
    },
  },
  args: {
    organizationId: "org",
    factoryId: "workspace",
    source,
    repositories: [
      { repositoryId: "404", fullName: "acme/workspace-config", defaultBranch: "main" },
      { repositoryId: "405", fullName: "acme/another-workspace", defaultBranch: "main" },
    ],
    canUpdate: true,
    canCreateTask: true,
    onRefreshStatus: fn(),
    onRefreshRepositories: fn(),
    onConfigure: fn(async () => {}),
    onSync: fn(async () => {}),
    onDisable: fn(async () => {}),
    onFix: fn(async () => {}),
    connectionsHref: "/connections",
  },
  render: function Interactive(args) {
    const [current, setCurrent] = useState(args.source);
    const [provider, setProvider] = useState(args.provider ?? "github");
    return (
      <GitHubSyncSettings
        {...args}
        source={current}
        provider={provider}
        onProviderChange={setProvider}
        onConfigure={async (selection) => {
          await args.onConfigure(selection);
          setCurrent({
            ...current,
            enabled: true,
            status: "pending",
            webhookStatus: "pending",
            source: {
              ...current?.source,
              provider: selection.provider ?? "github",
              repositoryId: String(selection.repositoryId),
              repositoryExternalId: args.repositories.find((repository) => repository.fullName === selection.repository)
                ?.externalId,
              repository:
                selection.repository ??
                args.repositories.find((repository) => repository.repositoryId === String(selection.repositoryId))
                  ?.fullName,
              branch: selection.branch,
              manifestPath: selection.manifestPath,
            },
          });
        }}
        onSync={async () => {
          await args.onSync();
          setCurrent({
            ...current,
            status: "pending",
            webhookStatus: current?.webhookStatus === "ready" ? "ready" : "pending",
          });
        }}
        onDisable={async () => {
          await args.onDisable();
          setCurrent({ ...current, enabled: false, status: "disabled", webhookStatus: "disabled" });
        }}
      />
    );
  },
} satisfies Meta<typeof GitHubSyncSettings>;
export default meta;
type Story = StoryObj<typeof meta>;

export const Disconnected: Story = {
  args: { source: { enabled: false, status: "disabled" }, repositories: [], repositoriesUnavailable: true },
};
export const InitialSync: Story = {
  args: {
    source: {
      ...source,
      status: "pending",
      successfulAt: undefined,
      successfulCommit: undefined,
      attemptedCommit: undefined,
    },
  },
};
export const Syncing: Story = { args: { source: { ...source, status: "syncing" } } };
export const RetryWithUnresolvedFailure: Story = {
  args: {
    source: {
      ...source,
      status: "pending",
      diagnostics: [{ path: ".superplane/delivery.yaml", line: 4, message: "The selected file does not exist." }],
    },
  },
};
export const SuccessfulNoOp: Story = {
  args: { source: { ...source, latestAttempt: { outcome: "successful", changes: [] } } },
};
export const FailedWithPreviousSuccess: Story = {
  args: {
    source: {
      ...source,
      status: "failed",
      attemptedCommit: "c5c6b6a0f63c190e25b0258655ce3ec2ae56d8ba",
      diagnostics: [
        {
          path: ".superplane/automations/review.yaml",
          field: "steps[0].prompt",
          line: 15,
          column: 5,
          message: "Prompt is required.",
        },
      ],
    },
  },
};
export const FailedBeforeFirstSuccess: Story = {
  args: {
    source: {
      ...source,
      status: "failed",
      successfulCommit: undefined,
      successfulAt: undefined,
      diagnostics: [{ path: ".superplane/delivery.yaml", message: "The selected file does not exist." }],
    },
  },
};
export const PermissionRestricted: Story = { args: { canUpdate: false, canCreateTask: false } };
export const StatusUnavailable: Story = { args: { statusError: "Could not load sync status. Try again." } };
export const RepositoryUnavailable: Story = {
  args: {
    repositories: [],
    repositoriesUnavailable: true,
    repositoriesError: "Could not refresh repositories. Try again.",
  },
};

export const AutomaticSyncMissing: Story = {
  args: { source: { ...source, webhookStatus: "missing" } },
};
export const AutomaticSyncFailedAfterManualSuccess: Story = {
  args: { source: { ...source, webhookStatus: "failed", webhookError: "GitHub denied repository webhook setup." } },
};
export const AutomaticSyncRetry: Story = {
  args: { source: { ...source, webhookStatus: "pending", webhookError: "GitHub denied repository webhook setup." } },
};

export const BitbucketSource: Story = {
  args: {
    provider: "bitbucket",
    repositories: [
      { externalId: "22222222-2222-2222-2222-222222222222", fullName: "acme/workspace-config", defaultBranch: "main" },
    ],
    source: {
      ...source,
      source: {
        ...source.source,
        provider: "bitbucket",
        repositoryId: "0",
        repositoryExternalId: "22222222-2222-2222-2222-222222222222",
      },
      successfulSource: { ...source.source, provider: "bitbucket" },
    },
  },
};
