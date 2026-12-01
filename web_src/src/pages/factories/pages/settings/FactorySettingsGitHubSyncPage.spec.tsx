import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "bun:test";
import { useState } from "react";
import { MemoryRouter } from "react-router";

import type { FactoriesFactoryConfigurationSource } from "@/api-client";
import { GitHubSyncSettings } from "./FactorySettingsGitHubSyncPage";
import type { GitHubSyncSelection, GitHubSyncSettingsProps } from "./githubSyncSettingsTypes";

const { listBranches } = vi.hoisted(() => ({
  listBranches: vi.fn(async ({ query }: { query?: { repositoryId?: string } }) => ({
    data: { branches: query?.repositoryId === "77" ? ["main", "release"] : ["main"] },
  })),
}));
vi.mock("@/api-client", () => ({
  factoriesListFactoryConfigurationSourceBranches: listBranches,
}));

const source: FactoriesFactoryConfigurationSource = {
  enabled: true,
  status: "failed",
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

function props() {
  return {
    organizationId: "org",
    factoryId: "workspace",
    source,
    repositories: [
      { fullName: "acme/config", repositoryId: "42", installationId: "12", defaultBranch: "main" },
      { fullName: "acme/another", repositoryId: "77", defaultBranch: "main" },
    ],
    canUpdate: true,
    onRefreshStatus: vi.fn(),
    onRefreshRepositories: vi.fn(),
    onConfigure: vi.fn(async () => {}),
    onSync: vi.fn(async () => {}),
    onDisable: vi.fn(async () => {}),
    connectionsHref: "/connections",
  };
}

function renderSettings(input: GitHubSyncSettingsProps = props()) {
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <MemoryRouter>
        <GitHubSyncSettings {...input} />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

function openSyncSettings(enabled = true) {
  fireEvent.click(screen.getByRole("button", { name: enabled ? "Manage sync for acme/config" : "Configure sync" }));
  if (enabled) fireEvent.click(screen.getByText("Sync details", { selector: "summary" }));
}

describe("GitHub sync settings", () => {
  it("edits source fields inline and opens a dialog only to choose the repository", () => {
    renderSettings();
    const row = screen.getByRole("button", { name: "Manage sync for acme/config" });
    expect(row).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(row);
    expect(row).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("combobox", { name: "Branch" })).toBeVisible();
    expect(screen.getByLabelText("Factory YAML path")).toBeVisible();
    expect(screen.getByRole("button", { name: "Save source" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Sync now" })).toBeVisible();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Change repository" }));
    const dialog = screen.getByRole("dialog");
    expect(within(dialog).queryByRole("combobox", { name: "Branch" })).not.toBeInTheDocument();
    expect(within(dialog).queryByLabelText("Factory YAML path")).not.toBeInTheDocument();
    expect(within(dialog).getByRole("option", { name: "acme/another" })).toBeVisible();
    fireEvent.click(within(dialog).getByRole("option", { name: "acme/config" }));
    expect(screen.getByRole("combobox", { name: "Branch" })).toHaveTextContent("release/config");
    expect(screen.getByRole("button", { name: "Save source" })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "Change repository" }));
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("option", { name: "acme/another" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Branch" })).toBeVisible();
    expect(screen.getByRole("button", { name: "Save source" })).toBeEnabled();
    fireEvent.click(row);
    expect(screen.queryByRole("combobox", { name: "Branch" })).not.toBeInTheDocument();
  });

  for (const loadFailed of [false, true]) {
    it(`shows repository recovery while editing when ${loadFailed ? "loading fails" : "the saved repository is missing"}`, () => {
      const input = {
        ...props(),
        repositories: loadFailed ? [] : props().repositories.slice(1),
        repositoriesUnavailable: loadFailed,
        repositoriesError: loadFailed ? "Could not refresh repositories. Try again." : undefined,
      };
      renderSettings(input);
      openSyncSettings();
      const editor = within(screen.getByTestId("factory-settings-github-sync-source"));
      expect(editor.getByRole("combobox", { name: "Branch" })).toBeDisabled();
      expect(editor.getByRole("button", { name: "Save source" })).toBeDisabled();
      expect(editor.getByText(/repositor(y is|ies are) unavailable/)).toBeVisible();
      if (input.repositoriesError) expect(editor.getByText(input.repositoriesError)).toBeVisible();
      expect(editor.getByRole("link", { name: "Manage connections" })).toHaveAttribute("href", input.connectionsHref);
      fireEvent.click(editor.getByRole("button", { name: "Refresh repositories" }));
      expect(input.onRefreshRepositories).toHaveBeenCalledTimes(1);
    });
  }

  it("keeps recovery available when GitHub is unavailable and retains the last success until disable completes", async () => {
    const input = { ...props(), repositories: [], repositoriesUnavailable: true };
    let finishDisable = () => {};
    input.onDisable.mockImplementation(
      () =>
        new Promise<void>((resolve) => {
          finishDisable = resolve;
        }),
    );
    const view = renderSettings(input);
    openSyncSettings();
    fireEvent.click(screen.getByRole("button", { name: "Sync now" }));
    expect(input.onSync).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole("button", { name: "Disable sync" }));
    expect(input.onDisable).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("link", { name: "11111111" })).toHaveAttribute(
      "href",
      "https://github.com/acme/previous/commit/11111111abcdef",
    );
    expect(screen.queryByRole("button", { name: "Enable sync" })).not.toBeInTheDocument();
    await act(async () => finishDisable());
    view.rerender(
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter>
          <GitHubSyncSettings {...input} source={{ ...source, enabled: false, status: "disabled" }} />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    expect(screen.getByRole("button", { name: "Enable sync" })).toBeInTheDocument();
  });

  it("selects a first source, accepts an unlisted branch, and submits an arbitrary YAML filename", async () => {
    const input = { ...props(), source: { enabled: false, status: "disabled" } };
    renderSettings(input);
    openSyncSettings(Boolean(input.source?.enabled));
    fireEvent.click(screen.getByRole("option", { name: "acme/another" }));
    fireEvent.click(screen.getByRole("combobox", { name: "Branch" }));
    fireEvent.change(screen.getByPlaceholderText("Find a branch"), { target: { value: "release/config" } });
    fireEvent.click(screen.getByRole("option", { name: 'Use "release/config"' }));
    fireEvent.change(screen.getByLabelText("Factory YAML path"), { target: { value: "teams/delivery.yaml" } });
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Enable sync" })));
    expect(input.onConfigure).toHaveBeenCalledWith({
      repositoryId: 77,
      branch: "release/config",
      manifestPath: "teams/delivery.yaml",
    });
  });

  for (const enabled of [false, true]) {
    it(`lists branches for a different repository with sync ${enabled ? "enabled" : "unconfigured"}`, async () => {
      const input = { ...props(), source: enabled ? source : undefined };
      renderSettings(input);
      openSyncSettings(enabled);
      if (enabled) fireEvent.click(screen.getByRole("button", { name: "Change repository" }));
      fireEvent.click(screen.getByRole("option", { name: "acme/another" }));
      fireEvent.click(screen.getByRole("combobox", { name: "Branch" }));
      fireEvent.click(await screen.findByRole("option", { name: "release" }));
      await act(async () =>
        fireEvent.click(screen.getByRole("button", { name: enabled ? "Save source" : "Enable sync" })),
      );
      expect(input.onConfigure).toHaveBeenCalledWith({
        repositoryId: 77,
        branch: "release",
        manifestPath: enabled ? ".superplane/team.yaml" : ".superplane/main.yml",
      });
    });
  }

  for (const dirty of [false, true]) {
    it(`handles a saved source refresh with a ${dirty ? "dirty" : "clean"} form`, async () => {
      const input = props();
      const view = renderSettings(input);
      openSyncSettings();
      if (dirty) fireEvent.change(screen.getByLabelText("Factory YAML path"), { target: { value: "draft.yaml" } });
      view.rerender(
        <QueryClientProvider client={new QueryClient()}>
          <MemoryRouter>
            <GitHubSyncSettings
              {...input}
              source={{
                ...source,
                source: {
                  ...source.source,
                  repository: "acme/another",
                  repositoryId: "77",
                  branch: "main",
                  manifestPath: "synced.yaml",
                },
              }}
            />
          </MemoryRouter>
        </QueryClientProvider>,
      );
      expect(screen.getByLabelText("Factory YAML path")).toHaveValue(dirty ? "draft.yaml" : "synced.yaml");
      if (dirty) {
        expect(within(screen.getByTestId("factory-settings-github-sync-source")).getByRole("alert")).toBeVisible();
        expect(screen.getByRole("button", { name: "Save source" })).toBeDisabled();
        const row = screen.getByRole("button", { name: "Manage sync for acme/another" });
        fireEvent.click(row);
        fireEvent.click(row);
        expect(screen.getByLabelText("Factory YAML path")).toHaveValue("synced.yaml");
      }
      expect(screen.getByRole("button", { name: "Save source" })).toBeDisabled();
      fireEvent.change(screen.getByLabelText("Factory YAML path"), { target: { value: "updated.yaml" } });
      await act(async () => fireEvent.click(screen.getByRole("button", { name: "Save source" })));
      expect(input.onConfigure).toHaveBeenCalledWith({
        repositoryId: 77,
        branch: "main",
        manifestPath: "updated.yaml",
      });
    });
  }

  it("prevents closing during a save, keeps a failed draft, and resets after success", async () => {
    const input = props();
    const onConfigure = vi.fn(async (_selection: GitHubSyncSelection) => {});
    let failSave = () => {};
    onConfigure.mockImplementationOnce(
      () =>
        new Promise<void>((_resolve, reject) => {
          failSave = () => reject(new Error("Could not save source."));
        }),
    );
    function SettingsWithSavedSource() {
      const [saved, setSaved] = useState(source);
      const [saving, setSaving] = useState(false);
      return (
        <GitHubSyncSettings
          {...input}
          source={saved}
          saving={saving}
          onConfigure={async (selection) => {
            setSaving(true);
            try {
              await onConfigure(selection);
              setSaved((current) => ({
                ...current,
                source: {
                  ...current.source,
                  repositoryId: String(selection.repositoryId),
                  branch: selection.branch,
                  manifestPath: selection.manifestPath,
                },
              }));
            } finally {
              setSaving(false);
            }
          }}
        />
      );
    }
    render(
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter>
          <SettingsWithSavedSource />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    openSyncSettings();
    fireEvent.change(screen.getByLabelText("Factory YAML path"), { target: { value: "updated.yaml" } });
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Save source" })));
    const row = screen.getByRole("button", { name: "Manage sync for acme/config" });
    fireEvent.click(row);
    expect(row.getAttribute("aria-expanded")).toBe("true");
    await act(async () => failSave());
    expect(screen.getByText("Could not save source.")).toBeVisible();
    expect(screen.getByLabelText("Factory YAML path")).toHaveValue("updated.yaml");
    expect(screen.getByRole("button", { name: "Save source" })).toBeEnabled();

    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Save source" })));
    expect(screen.getByLabelText("Factory YAML path")).toHaveValue("updated.yaml");
    expect(screen.getByRole("button", { name: "Save source" })).toBeDisabled();
    expect(
      within(screen.getByTestId("factory-settings-github-sync-source")).queryByRole("alert"),
    ).not.toBeInTheDocument();
    expect(onConfigure).toHaveBeenCalledTimes(2);
    fireEvent.click(row);
    expect(row).toHaveAttribute("aria-expanded", "false");
  });

  it("links diagnostics to the attempted file and preserves the successful source when editing", () => {
    renderSettings();
    openSyncSettings();
    const diagnostics = screen.getByRole("list", { name: "Sync diagnostics" });
    expect(within(diagnostics).getByRole("link")).toHaveAttribute(
      "href",
      "https://github.com/acme/config/blob/22222222abcdef/shared/review%20task.yaml#L12",
    );
    expect(diagnostics).toHaveTextContent("steps[0].prompt");
    expect(diagnostics).toHaveTextContent(":12:4");
    fireEvent.change(screen.getByLabelText("Factory YAML path"), { target: { value: "other.yaml" } });
    expect(screen.getByRole("link", { name: "11111111" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: ".superplane/team.yaml" })).toHaveAttribute(
      "href",
      "https://github.com/acme/config/blob/release%2Fconfig/.superplane/team.yaml",
    );
  });

  it("disables source and recovery mutations without workspace edit permission", () => {
    renderSettings({ ...props(), canUpdate: false });
    openSyncSettings();
    for (const name of ["Sync now", "Change repository", "Save source", "Disable sync"])
      expect(screen.getByRole("button", { name })).toBeDisabled();
    expect(screen.getByRole("combobox", { name: "Branch" })).toBeDisabled();
    expect(screen.getByLabelText("Factory YAML path")).toBeDisabled();
    expect(screen.getByRole("link", { name: ".superplane/team.yaml" })).toBeInTheDocument();
  });

  it("reports an API rejection and permits retry without clearing successful state", async () => {
    const input = props();
    input.onSync.mockRejectedValueOnce(new Error("Repository access was revoked."));
    renderSettings(input);
    openSyncSettings(Boolean(input.source?.enabled));
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Sync now" })));
    expect(screen.getByText("Repository access was revoked.")).toHaveAttribute("role", "alert");
    expect(screen.getByRole("link", { name: "11111111" })).toBeInTheDocument();
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Sync now" })));
    expect(input.onSync).toHaveBeenCalledTimes(2);
  });

  it("distinguishes a first failure from an update failure and keeps status reload available", () => {
    const input = {
      ...props(),
      source: {
        ...source,
        successfulCommit: "",
        successfulAt: undefined,
        diagnostics: [
          {
            path: ".superplane/team.yaml",
            field: "$",
            line: 5,
            message: 'Invalid workspace YAML:\nline 5: Unknown field "key". Replace stage "key" with "id".',
          },
        ],
      },
      statusError: "Status request failed.",
    };
    renderSettings(input);
    openSyncSettings(Boolean(input.source?.enabled));
    expect(screen.queryByRole("link", { name: "11111111" })).not.toBeInTheDocument();
    expect(screen.getByText(/No successful sync yet/)).toBeInTheDocument();
    expect(screen.getByText(/Fix the errors below, then select Sync now/)).toBeInTheDocument();
    const diagnostics = screen.getByRole("list", { name: "Sync diagnostics" });
    expect(diagnostics).toHaveTextContent('Unknown field "key". Replace stage "key" with "id".');
    expect(diagnostics).not.toHaveTextContent("$");
    fireEvent.click(screen.getByRole("button", { name: "Reload status" }));
    expect(input.onRefreshStatus).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("button", { name: "Disable sync" })).toBeEnabled();
  });

  for (const status of ["pending", "syncing"]) {
    it(`keeps diagnostics and blocks another sync during a ${status} retry`, () => {
      renderSettings({
        ...props(),
        source: {
          ...source,
          status,
          attemptedCommit: "",
          latestAttempt: {
            outcome: "syncing",
            commit: "retry-commit",
            source: { repository: "acme/new", manifestPath: "new.yml" },
          },
          diagnosticAttempt: { ...source.latestAttempt, diagnostics: source.diagnostics },
        },
      });
      openSyncSettings();
      const diagnostics = screen.getByRole("list", { name: "Sync diagnostics" });
      expect(diagnostics).toHaveTextContent("Prompt is required.");
      expect(within(diagnostics).getByRole("link").getAttribute("href")).toBe(
        "https://github.com/acme/config/blob/22222222abcdef/shared/review%20task.yaml#L12",
      );
      expect(screen.getByRole("button", { name: "Sync now" })).toBeDisabled();
      expect(screen.getByRole("button", { name: "Disable sync" })).toBeEnabled();
    });
  }
});
