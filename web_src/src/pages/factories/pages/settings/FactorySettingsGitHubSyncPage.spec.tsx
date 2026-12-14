import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "bun:test";
import { useState } from "react";
import { MemoryRouter } from "react-router";

import { GitHubSyncSettings } from "./FactorySettingsGitHubSyncPage";
import type { GitHubSyncSelection } from "./githubSyncSettingsTypes";

const { listBranches, startInstallation } = vi.hoisted(() => ({
  listBranches: vi.fn(async ({ query }: { query?: { repositoryId?: string } }) => ({
    data: { branches: query?.repositoryId === "77" ? ["main", "release"] : ["main"] },
  })),
  startInstallation: vi.fn(async () => ({ data: { url: "https://github.com/apps/superplane/installations/new" } })),
}));
vi.mock("@/api-client", () => ({
  factoriesListFactoryConfigurationSourceBranches: listBranches,
  meDescribeVcsProviderOnboarding: vi.fn(async () => ({ data: {} })),
  meStartVcsProviderInstallation: startInstallation,
}));

import { source, props, renderSettings } from "./factorySyncTestSupport";

function sourceToggle() {
  return screen.getByRole("button", { name: /^Configuration source/ });
}

function statusToggle() {
  return screen.getByRole("button", { name: /^Sync status/ });
}

function openSource(configured = true) {
  fireEvent.click(configured ? sourceToggle() : screen.getByRole("button", { name: "Configure sync" }));
}

function openStatus() {
  fireEvent.click(statusToggle());
}

describe("GitHub sync settings", () => {
  it("creates a repair task and permits retry after a rejected request", async () => {
    const input = props();
    input.onFix.mockRejectedValueOnce(new Error("The backlog is full."));
    renderSettings(input);
    openStatus();

    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Fix now" })));
    expect(screen.getByText("The backlog is full.")).toHaveAttribute("role", "alert");
    expect(screen.getByRole("button", { name: "Fix now" })).toBeEnabled();
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Fix now" })));
    expect(input.onFix).toHaveBeenCalledTimes(2);
    expect(screen.queryByText("The backlog is full.")).not.toBeInTheDocument();
  });

  for (const blocked of [
    { canCreateTask: false },
    { fixing: true },
    { saving: true },
    { syncing: true },
    { disabling: true },
    { loading: true },
    { statusError: "Could not load sync status." },
  ]) {
    it(`blocks repair task creation while ${Object.keys(blocked)[0]} applies`, () => {
      const input = { ...props(), ...blocked };
      renderSettings(input);
      openStatus();
      const fix = screen.getByRole("button", { name: "Fix now" });
      expect(fix).toBeDisabled();
      fireEvent.click(fix);
      expect(input.onFix).not.toHaveBeenCalled();
      if ("fixing" in blocked) {
        expect(screen.getByRole("button", { name: "Sync now" })).toBeDisabled();
        expect(screen.getByRole("button", { name: "Disable sync" })).toBeDisabled();
      }
    });
  }

  it("permits task creation without workspace edit permission", () => {
    renderSettings({ ...props(), canUpdate: false });
    openStatus();
    expect(screen.getByRole("button", { name: "Fix now" })).toBeEnabled();
  });

  for (const state of [
    { ...source, enabled: false },
    { ...source, status: "successful", diagnostics: [] },
  ]) {
    it(`hides repair after ${state.enabled ? "successful sync" : "disabling sync"}`, () => {
      renderSettings({ ...props(), source: state });
      openStatus();
      expect(screen.queryByRole("button", { name: "Fix now" })).not.toBeInTheDocument();
    });
  }

  it("opens the source editor and sync actions independently", () => {
    renderSettings();
    const row = sourceToggle();
    expect(row).toHaveAttribute("aria-expanded", "false");
    expect(statusToggle()).toHaveAttribute("aria-expanded", "false");
    expect(row).toHaveTextContent("acme/config · release/config");
    expect(statusToggle()).toHaveTextContent("Sync failed");
    expect(screen.queryByRole("button", { name: "Sync now" })).not.toBeInTheDocument();
    fireEvent.click(row);
    expect(row).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("combobox", { name: "Branch" })).toBeVisible();
    expect(screen.getByLabelText("Factory YAML path")).toBeVisible();
    expect(screen.getByRole("button", { name: "Save source" })).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Sync now" })).not.toBeInTheDocument();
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
    fireEvent.click(statusToggle());
    expect(screen.getByRole("button", { name: "Sync now" })).toBeVisible();
    expect(screen.getByRole("link", { name: "11111111" })).toBeVisible();
    expect(screen.getByRole("button", { name: "Save source" })).toBeEnabled();
    fireEvent.click(row);
    expect(screen.queryByRole("combobox", { name: "Branch" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Sync now" })).toBeVisible();
  });

  it("opens GitHub access from the shared repository picker footer", async () => {
    let finishInstallation = (_response: { data: { url: string } }) => {};
    startInstallation.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finishInstallation = resolve;
        }),
    );
    const popup = { opener: window, location: { replace: vi.fn() }, close: vi.fn() };
    const open = vi.spyOn(window, "open").mockReturnValue(popup as unknown as Window);
    try {
      renderSettings();
      openSource();
      fireEvent.click(screen.getByRole("button", { name: "Change repository" }));
      const dialog = within(screen.getByRole("dialog"));
      expect(dialog.getByText("You need write access to a repository to see it here.")).toBeVisible();
      expect(dialog.queryByRole("link", { name: "Manage connections" })).not.toBeInTheDocument();
      expect(dialog.queryByRole("button", { name: "Refresh repositories" })).not.toBeInTheDocument();
      await act(async () => fireEvent.click(dialog.getByRole("button", { name: "Grant access on GitHub" })));
      expect(open).toHaveBeenCalledWith("about:blank", "_blank");
      expect(popup.opener).toBeNull();
      expect(popup.location.replace).not.toHaveBeenCalled();
      await act(async () =>
        finishInstallation({ data: { url: "https://github.com/apps/superplane/installations/new" } }),
      );
      expect(startInstallation).toHaveBeenCalledWith(expect.objectContaining({ path: { provider: "github" } }));
      expect(popup.location.replace).toHaveBeenCalledWith("https://github.com/apps/superplane/installations/new");
    } finally {
      open.mockRestore();
    }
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
      openSource();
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
    openStatus();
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
    expect(statusToggle()).toHaveTextContent("Disabled");
    expect(screen.queryByRole("button", { name: "Sync now" })).not.toBeInTheDocument();
    openSource();
    expect(screen.getByRole("button", { name: "Enable sync" })).toBeInTheDocument();
  });

  it("keeps automatic sync failures visible after manual success and during setup retry", () => {
    const input = {
      ...props(),
      source: {
        ...source,
        status: "successful",
        diagnostics: [],
        webhookStatus: "failed",
        webhookError: "Hook permission denied.",
      },
    };
    const view = renderSettings(input);
    openStatus();
    expect(screen.getByRole("alert")).toHaveTextContent("Hook permission denied.");
    expect(screen.getByRole("button", { name: "Sync now" })).toBeEnabled();
    view.rerender(
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter>
          <GitHubSyncSettings {...input} source={{ ...input.source, webhookStatus: "pending" }} />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    expect(screen.getByRole("alert")).toHaveTextContent("Hook permission denied.");
    view.rerender(
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter>
          <GitHubSyncSettings {...input} source={{ ...input.source, webhookStatus: "ready", webhookError: "" }} />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("selects a first source, accepts an unlisted branch, and submits an arbitrary YAML filename", async () => {
    const input = { ...props(), source: { enabled: false, status: "disabled" } };
    renderSettings(input);
    openSource(false);
    fireEvent.click(screen.getByRole("option", { name: "acme/another" }));
    fireEvent.click(screen.getByRole("combobox", { name: "Branch" }));
    fireEvent.change(screen.getByPlaceholderText("Find a branch"), { target: { value: "release/config" } });
    fireEvent.click(screen.getByRole("option", { name: 'Use "release/config"' }));
    fireEvent.change(screen.getByLabelText("Factory YAML path"), { target: { value: "teams/delivery.yaml" } });
    expect(screen.queryByRole("link", { name: "View YAML file in a new tab" })).not.toBeInTheDocument();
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
      openSource(enabled);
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
      openSource();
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
        const row = sourceToggle();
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
    openSource();
    fireEvent.change(screen.getByLabelText("Factory YAML path"), { target: { value: "updated.yaml" } });
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Save source" })));
    const row = sourceToggle();
    openStatus();
    fireEvent.click(row);
    expect(row.getAttribute("aria-expanded")).toBe("true");
    await act(async () => failSave());
    expect(screen.getByText("Could not save source.")).toBeVisible();
    expect(
      within(screen.getByTestId("factory-settings-github-sync-status")).queryByText("Could not save source."),
    ).not.toBeInTheDocument();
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
    openSource();
    openStatus();
    const diagnostics = screen.getByRole("list", { name: "Sync diagnostics" });
    expect(within(diagnostics).getByRole("link")).toHaveAttribute(
      "href",
      "https://github.com/acme/config/blob/22222222abcdef/shared/review%20task.yaml#L12",
    );
    expect(diagnostics).toHaveTextContent("steps[0].prompt");
    expect(diagnostics).toHaveTextContent(":12:4");
    fireEvent.change(screen.getByLabelText("Factory YAML path"), { target: { value: "other.yaml" } });
    expect(screen.getByRole("link", { name: "11111111" })).toBeInTheDocument();
    const savedFile = screen.getByRole("link", { name: "View YAML file in a new tab" });
    expect(savedFile).toHaveAttribute(
      "href",
      "https://github.com/acme/config/blob/release%2Fconfig/.superplane/team.yaml",
    );
    expect(savedFile).toHaveAttribute("target", "_blank");
  });

  it("disables source and recovery mutations without workspace edit permission", () => {
    renderSettings({ ...props(), canUpdate: false });
    openSource();
    openStatus();
    for (const name of ["Sync now", "Change repository", "Save source", "Disable sync"])
      expect(screen.getByRole("button", { name })).toBeDisabled();
    expect(screen.getByRole("combobox", { name: "Branch" })).toBeDisabled();
    expect(screen.getByLabelText("Factory YAML path")).toBeDisabled();
    expect(screen.getByRole("link", { name: "View YAML file in a new tab" })).toBeInTheDocument();
  });

  it("reports an API rejection and permits retry without clearing successful state", async () => {
    const input = props();
    input.onSync.mockRejectedValueOnce(new Error("Repository access was revoked."));
    renderSettings(input);
    openStatus();
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Sync now" })));
    expect(
      within(screen.getByTestId("factory-settings-github-sync-status")).getByText("Repository access was revoked."),
    ).toHaveAttribute("role", "alert");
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
    openStatus();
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
      openStatus();
      const diagnostics = screen.getByRole("list", { name: "Sync diagnostics" });
      expect(diagnostics).toHaveTextContent("Prompt is required.");
      expect(within(diagnostics).getByRole("link").getAttribute("href")).toBe(
        "https://github.com/acme/config/blob/22222222abcdef/shared/review%20task.yaml#L12",
      );
      expect(screen.getByRole("button", { name: "Sync now" })).toBeDisabled();
      expect(screen.getByRole("button", { name: "Fix now" })).toBeDisabled();
      expect(screen.getByRole("button", { name: "Disable sync" })).toBeEnabled();
    });
  }
});
