import { useState } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router";
import { GitHubSyncSettings } from "./FactorySettingsGitHubSyncPage";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "bun:test";
import type { GitHubSyncSettingsProps } from "./githubSyncSettingsTypes";
import { props, source, renderSettings } from "./factorySyncTestSupport";
vi.mock("@/api-client", () => ({
  factoriesListFactoryConfigurationSourceBranches: vi.fn(async () => ({ data: { branches: ["main"] } })),
  meDescribeVcsProviderOnboarding: vi.fn(async () => ({ data: {} })),
  meStartVcsProviderInstallation: vi.fn(),
}));
function openSource() {
  fireEvent.click(screen.getByRole("button", { name: /^Configuration source/ }));
}
function openStatus() {
  fireEvent.click(screen.getByRole("button", { name: /^Sync status/ }));
}

it("round-trips a Bitbucket source and uses provider links for each attempt", async () => {
  const input: GitHubSyncSettingsProps = {
    ...props(),
    provider: "bitbucket",
    repositories: [{ fullName: "acme/config", externalId: "repository-uuid", defaultBranch: "main" }],
    source: {
      ...source,
      source: { ...source.source, provider: "bitbucket", repositoryId: "0", repositoryExternalId: "repository-uuid" },
      latestAttempt: { ...source.latestAttempt, source: { ...source.latestAttempt?.source, provider: "bitbucket" } },
    },
  };
  renderSettings(input);
  openSource();
  expect(screen.getByRole("combobox", { name: "Branch" })).toBeEnabled();
  fireEvent.change(screen.getByLabelText("Factory YAML path"), { target: { value: ".superplane/changed.yml" } });
  await act(async () => fireEvent.click(screen.getByRole("button", { name: "Save source" })));
  expect(input.onConfigure).toHaveBeenCalledWith({
    provider: "bitbucket",
    repository: "acme/config",
    repositoryId: 0,
    branch: "release/config",
    manifestPath: ".superplane/changed.yml",
  });
  openStatus();
  expect(screen.getByRole("link", { name: "22222222" })).toHaveAttribute(
    "href",
    "https://bitbucket.org/acme/config/commits/22222222abcdef",
  );
  expect(screen.getByRole("link", { name: "11111111" })).toHaveAttribute(
    "href",
    "https://github.com/acme/previous/commit/11111111abcdef",
  );
  expect(screen.getByRole("link", { name: "shared/review task.yaml:12:4" })).toHaveAttribute(
    "href",
    "https://bitbucket.org/acme/config/src/22222222abcdef/shared/review%20task.yaml#lines-12",
  );
});

it("selects an authorized Bitbucket repository after changing providers", async () => {
  const input = props();
  function Editor() {
    const [provider, setProvider] = useState<"github" | "bitbucket">("github");
    return (
      <GitHubSyncSettings
        {...input}
        source={{ enabled: false }}
        provider={provider}
        onProviderChange={setProvider}
        repositories={
          provider === "bitbucket"
            ? [{ fullName: "team/manifest", externalId: "repository-uuid", defaultBranch: "develop" }]
            : input.repositories
        }
      />
    );
  }
  render(
    <QueryClientProvider client={new QueryClient()}>
      <MemoryRouter>
        <Editor />
      </MemoryRouter>
    </QueryClientProvider>,
  );
  fireEvent.click(screen.getByRole("button", { name: "Configure sync" }));
  fireEvent.keyDown(screen.getByRole("combobox", { name: "Provider" }), { key: "ArrowDown" });
  fireEvent.click(await screen.findByRole("option", { name: "Bitbucket" }));
  fireEvent.click(await screen.findByRole("option", { name: "team/manifest" }));
  await act(async () => fireEvent.click(screen.getByRole("button", { name: "Enable sync" })));
  expect(input.onConfigure).toHaveBeenCalledWith({
    provider: "bitbucket",
    repository: "team/manifest",
    repositoryId: 0,
    branch: "develop",
    manifestPath: ".superplane/main.yml",
  });
});

for (const provider of ["github", "bitbucket"] as const) {
  it(`keeps the selected branch when choosing a renamed ${provider} repository`, async () => {
    const input: GitHubSyncSettingsProps = {
      ...props(),
      provider,
      source: { ...source, source: { ...source.source, provider, repositoryExternalId: "repository-uuid" } },
      repositories: [
        { fullName: "acme/renamed", repositoryId: "42", externalId: "repository-uuid", defaultBranch: "main" },
      ],
    };
    renderSettings(input);
    openSource();
    fireEvent.click(screen.getByRole("button", { name: "Change repository" }));
    fireEvent.click(screen.getByRole("option", { name: "acme/renamed" }));
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Save source" })));
    expect(input.onConfigure).toHaveBeenCalledWith(expect.objectContaining({ branch: "release/config" }));
  });
}

for (const savedProvider of ["github", "bitbucket"] as const) {
  it(`restores the ${savedProvider} catalog when reopening an unsaved provider change`, async () => {
    const input = props();
    function Editor() {
      const [provider, setProvider] = useState<"github" | "bitbucket">(savedProvider);
      return (
        <GitHubSyncSettings
          {...input}
          source={{
            ...source,
            source: { ...source.source, provider: savedProvider, repositoryExternalId: "repository-uuid" },
          }}
          provider={provider}
          onProviderChange={setProvider}
          repositories={
            provider === "bitbucket"
              ? [{ fullName: "acme/config", externalId: "repository-uuid", defaultBranch: "main" }]
              : input.repositories
          }
        />
      );
    }
    render(
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter>
          <Editor />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    openSource();
    fireEvent.click(screen.getByRole("button", { name: "Change repository" }));
    fireEvent.keyDown(screen.getByRole("combobox", { name: "Provider" }), { key: "ArrowDown" });
    fireEvent.click(await screen.findByRole("option", { name: savedProvider === "github" ? "Bitbucket" : "GitHub" }));
    fireEvent.click(await screen.findByRole("option", { name: "acme/config" }));
    openSource();
    openSource();
    expect(screen.getByRole("combobox", { name: "Branch" })).toBeEnabled();
    fireEvent.change(screen.getByLabelText("Factory YAML path"), { target: { value: ".superplane/reopened.yml" } });
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Save source" })));
    expect(input.onConfigure).toHaveBeenCalledWith(
      expect.objectContaining({
        repositoryId: savedProvider === "github" ? 42 : 0,
        branch: "release/config",
        manifestPath: ".superplane/reopened.yml",
      }),
    );
  });
}
