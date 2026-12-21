import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "bun:test";

import { ThemeProvider } from "@/contexts/ThemeProvider";
import { TooltipProvider } from "@/ui/tooltip";

import { IntakeSourceSettingsPopup } from "./IntakeSourceSettingsPopup";
import {
  DEFAULT_GITHUB_INTAKE_SETTINGS,
  DEFAULT_SENTRY_INTAKE_SETTINGS,
  type IntakeSourceSettings,
} from "./intakeSourceSettingsModel";
import type { LineIntakeSourceId } from "./lineIntakeModel";
import { LINEAR_INTAKE_SETUP_COPY } from "./linearIntakeSetupCopy";

const ownerMode = vi.hoisted(() => ({ subscription: false, rotation: false, provider: "codex" }));
vi.mock("../layout/factoriesLayoutContext", () => ({
  useOptionalFactoriesLayout: () =>
    ownerMode.subscription
      ? {
          factoryId: "factory",
          factory: {
            onboarding: {
              codexSubscription: true,
              subscriptionProvider: ownerMode.provider,
              codexAssignmentMode: ownerMode.rotation ? "round_robin" : "",
            },
          },
        }
      : null,
}));
vi.mock("@/hooks/useFactoryOwnerEligibility", () => ({
  useFactoryOwnerEligibility: () => ({
    data: { members: [{ userId: "alice", eligible: true }] },
    isPending: false,
    isError: false,
  }),
}));
beforeEach(() => {
  ownerMode.subscription = false;
  ownerMode.rotation = false;
  ownerMode.provider = "codex";
});

vi.mock("@/contexts/usePermissions", () => ({ usePermissions: () => ({ currentUserId: "alice" }) }));

const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });

function popup(
  settings: IntakeSourceSettings,
  labelOptions: string[],
  onSave: (next: IntakeSourceSettings) => void,
  organizationId?: string,
  sourceId: LineIntakeSourceId = "github-issues",
) {
  return (
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        <ThemeProvider>
          <TooltipProvider>
            <IntakeSourceSettingsPopup
              settings={settings}
              canEdit
              accessLoading={false}
              organizationId={organizationId}
              sourceId={sourceId}
              labelOptions={labelOptions}
              onSave={onSave}
              onClose={vi.fn()}
              fixed={false}
            />
          </TooltipProvider>
        </ThemeProvider>
      </MemoryRouter>
    </QueryClientProvider>
  );
}

async function pickLabel(name: string) {
  const user = userEvent.setup();
  await user.click(screen.getByRole("radio", { name: "Only issues with selected labels" }));
  await user.click(screen.getByRole("combobox", { name: "Search or add a label" }));
  await user.click(screen.getByRole("option", { name }));
  return user;
}

describe("IntakeSourceSettingsPopup draft", () => {
  it.each([
    ["codex", "alice"],
    ["codex", ""],
    ["cursor", "alice"],
  ])("keeps the saved %s owner %s while rotation controls intake assignment", async (provider, defaultOwnerId) => {
    ownerMode.subscription = true;
    ownerMode.rotation = true;
    ownerMode.provider = provider;
    const onSave = vi.fn();
    render(popup({ ...DEFAULT_GITHUB_INTAKE_SETTINGS, defaultOwnerId }, [], onSave, "org-owner"));
    expect(screen.queryByRole("combobox", { name: /Default task owner/ })).not.toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("Workspace round robin controls task assignment.");
    await userEvent.setup().click(screen.getByTestId("intake-source-settings-save"));
    await waitFor(() => expect(onSave).toHaveBeenCalledWith(expect.objectContaining({ defaultOwnerId })));
  });
  it("does not offer a default owner for other intake sources", () => {
    render(popup(DEFAULT_GITHUB_INTAKE_SETTINGS, [], vi.fn(), "org-owner", "dependabot-alerts"));
    expect(screen.queryByRole("button", { name: "Default task owner" })).not.toBeInTheDocument();
  });
  it("keeps the selected Sentry owner in the draft until Save", async () => {
    ownerMode.subscription = true;
    queryClient.setQueryData(["organization", "users", "org-owner"], {
      users: [{ metadata: { id: "alice" }, spec: { displayName: "Alice" } }],
    });
    const onSave = vi.fn();
    render(
      popup(
        { ...DEFAULT_SENTRY_INTAKE_SETTINGS, sentryProjectIds: ["payments"] },
        [],
        onSave,
        "org-owner",
        "sentry-exceptions",
      ),
    );
    const user = userEvent.setup();
    expect(screen.getByRole("tab", { name: "General" })).toBeInTheDocument();
    await user.click(screen.getByRole("combobox", { name: /Default task owner/ }));
    await user.click(await screen.findByRole("option", { name: "Alice" }));
    expect(onSave).not.toHaveBeenCalled();
    await user.click(screen.getByTestId("intake-source-settings-save"));
    await waitFor(() => expect(onSave).toHaveBeenCalledWith(expect.objectContaining({ defaultOwnerId: "alice" })));
  });
  it("keeps the selected owner in the draft until Save", async () => {
    ownerMode.subscription = true;
    queryClient.setQueryData(["organization", "users", "org-owner"], {
      users: [{ metadata: { id: "alice" }, spec: { displayName: "Alice" } }],
    });
    const onSave = vi.fn();
    render(popup(DEFAULT_GITHUB_INTAKE_SETTINGS, [], onSave, "org-owner"));
    const user = userEvent.setup();
    await user.click(screen.getByRole("combobox", { name: /Default task owner/ }));
    await user.click(await screen.findByRole("option", { name: "Alice" }));
    expect(onSave).not.toHaveBeenCalled();
    await user.click(screen.getByTestId("intake-source-settings-save"));
    await waitFor(() => expect(onSave).toHaveBeenCalledWith(expect.objectContaining({ defaultOwnerId: "alice" })));
  });
  it("saves a label picked immediately before Save", async () => {
    const onSave = vi.fn();
    render(popup(DEFAULT_GITHUB_INTAKE_SETTINGS, ["bug"], onSave));

    const user = await pickLabel("bug");
    await user.click(screen.getByTestId("intake-source-settings-save"));

    await waitFor(() =>
      expect(onSave).toHaveBeenCalledWith(expect.objectContaining({ labels: ["bug"], filterByLabel: true })),
    );
  });

  it("keeps unsaved label edits when the settings prop gets a new object reference", async () => {
    const onSave = vi.fn();
    const initial = { ...DEFAULT_GITHUB_INTAKE_SETTINGS };
    const { rerender } = render(popup(initial, ["bug", "enhancement"], onSave));

    const user = await pickLabel("bug");
    rerender(popup({ ...initial }, ["bug", "enhancement", "needs design"], onSave));
    await user.click(screen.getByTestId("intake-source-settings-save"));

    await waitFor(() =>
      expect(onSave).toHaveBeenCalledWith(expect.objectContaining({ labels: ["bug"], filterByLabel: true })),
    );
  });

  it("saves a Linear intake after a label is selected", async () => {
    const settings = { ...DEFAULT_GITHUB_INTAKE_SETTINGS, linearTeamId: "team-1" };
    const onSave = vi.fn();
    const user = userEvent.setup();
    render(popup(settings, [], onSave, undefined, "linear-issues"));

    await user.click(screen.getByRole("radio", { name: "Only issues with selected labels" }));
    await user.type(screen.getByRole("combobox", { name: LINEAR_INTAKE_SETUP_COPY.labelSearch }), "needs-triage");
    await user.click(screen.getByRole("option", { name: "needs-triage" }));
    await user.click(screen.getByTestId("intake-source-settings-save"));

    expect(onSave).toHaveBeenCalledWith(expect.objectContaining({ linearLabels: ["needs-triage"] }));
  });

  it("saves a GitHub intake even when the draft retains incomplete Linear filters", async () => {
    const settings = { ...DEFAULT_GITHUB_INTAKE_SETTINGS, linearTeamId: "team-1" };
    const onSave = vi.fn();
    const user = userEvent.setup();
    const { rerender } = render(popup(settings, [], onSave, undefined, "linear-issues"));

    await user.click(screen.getByRole("radio", { name: "Only issues in selected projects" }));
    await user.click(screen.getByRole("radio", { name: "Only issues with selected labels" }));
    expect(screen.getByTestId("intake-source-settings-save")).toBeDisabled();

    rerender(popup(settings, [], onSave));
    await user.click(screen.getByTestId("intake-source-settings-save"));

    expect(onSave).toHaveBeenCalledTimes(1);
  });
});
