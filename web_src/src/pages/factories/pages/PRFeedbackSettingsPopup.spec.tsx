import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";

import type * as CanvasDataModule from "@/hooks/useCanvasData";
import type * as IntegrationsModule from "@/hooks/useIntegrations";
import { useConnectedIntegrations, useIntegrationResources } from "@/hooks/useIntegrations";
import { organizationIntegrationsPath } from "@/lib/integrationSettingsPaths";
import { unmockedSrc } from "@/test/unmockedModule";

import {
  checksDraft,
  discussionDraft,
  mockConnectedIntegrations,
  mockIntegrationResources,
  prFeedbackRunHistory,
  renderAgentSettingsPopup,
  renderAutomationPopup,
  renderChecksPopup,
} from "./PRFeedbackSettingsPopup.testHelpers";
import { PLANNING_REVIEW_DRAFT } from "./planningReviewMockup";

let showFleets = false;
vi.mock("@/hooks/useOrganizationRunnerFleets", () => ({
  useOrganizationRunnerFleets: () => ({
    data: { fleets: showFleets ? [{ id: "e1-large-amd64" }, { id: "custom-fleet" }] : [] },
    isLoading: false,
    isError: false,
  }),
}));

Element.prototype.scrollIntoView ??= () => undefined;

const { useInfiniteCanvasRuns } = vi.hoisted(() => ({
  useInfiniteCanvasRuns: vi.fn(),
}));

vi.mock("@monaco-editor/react", () => ({
  Editor: ({ value, onChange }: { value?: string; onChange?: (value: string | undefined) => void }) => (
    <textarea value={value ?? ""} onChange={(event) => onChange?.(event.target.value)} />
  ),
}));

vi.mock("@/hooks/useCanvasData", () => {
  const actual = unmockedSrc<typeof CanvasDataModule>("hooks/useCanvasData");
  return {
    ...actual,
    useInfiniteCanvasRuns,
  };
});

vi.mock("@/hooks/useIntegrations", () => {
  const actual = unmockedSrc<typeof IntegrationsModule>("hooks/useIntegrations");
  return {
    ...actual,
    useConnectedIntegrations: vi.fn(() => ({ data: [] })),
    useIntegrationResources: vi.fn(() => ({
      data: [],
      isLoading: false,
      isPending: false,
      isFetching: false,
      isError: false,
    })),
  };
});

vi.mock("@/ui/componentSidebar/integrationIcons", () => ({
  IntegrationIcon: ({ integrationName }: { integrationName?: string }) => (
    <span data-testid={`integration-icon-${integrationName ?? "unknown"}`} />
  ),
}));

useInfiniteCanvasRuns.mockReturnValue(prFeedbackRunHistory);

beforeEach(() => {
  showFleets = false;
  vi.mocked(useConnectedIntegrations).mockReturnValue(mockConnectedIntegrations());
  vi.mocked(useIntegrationResources).mockReturnValue(mockIntegrationResources());
});

afterEach(() => {
  localStorage.clear();
});

function SearchProbe() {
  const location = useLocation();
  return <output data-testid="location">{location.search}</output>;
}

describe("PRFeedbackSettingsPopup general tab", () => {
  it.each([
    ["discussion", discussionDraft()],
    ["checks", checksDraft()],
  ] as const)("starts %s configuration without a Health block", (_source, settings) => {
    renderChecksPopup(vi.fn(), settings, "org-1", "gh-1");

    expect(screen.queryByRole("heading", { name: "Health" })).not.toBeInTheDocument();
    expect(screen.queryByText("Ready")).not.toBeInTheDocument();
    expect(screen.queryByText("Needs repair")).not.toBeInTheDocument();
    expect(screen.queryByText("This automation can receive a mention and address it.")).not.toBeInTheDocument();
    expect(screen.queryByText("This automation can wait for checks and start a fix.")).not.toBeInTheDocument();
    expect(screen.queryByText("Open the Automation tab and repair the steps.")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Delete automation" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save" })).toBeInTheDocument();

    if (settings.source === "discussion") {
      expect(screen.getByRole("radiogroup", { name: "How to handle human comments?" })).toBeInTheDocument();
      expect(
        screen.getByRole("radiogroup", { name: "Which bot comments should SuperPlane address?" }),
      ).toBeInTheDocument();
      return;
    }

    expect(screen.getByTestId("pr-feedback-check-names-picker")).toBeInTheDocument();
    expect(screen.getByLabelText("Maximum automatic fix attempts")).toBeInTheDocument();
    expect(screen.getByRole("listbox", { name: "Additional integration access" })).toBeInTheDocument();
  });
});

describe("PRFeedbackSettingsPopup discussion", () => {
  beforeEach(() => {
    vi.mocked(useIntegrationResources).mockReturnValue(
      mockIntegrationResources([{ type: "review_bot", id: "coderabbitai", name: "coderabbitai[bot]" }]),
    );
  });

  it("uses the same mention and bot choices as setup", () => {
    renderChecksPopup(vi.fn(), discussionDraft({ mention: "", allowedBots: ["coderabbitai"] }), "org-1", "gh-1");

    expect(screen.queryByTestId("pr-feedback-name")).not.toBeInTheDocument();
    expect(screen.queryByTestId("pr-feedback-repository")).not.toBeInTheDocument();
    expect(screen.queryByTestId("pr-feedback-mention")).not.toBeInTheDocument();
    expect(screen.getByRole("radio", { name: /Start from any human comment/ })).toBeChecked();
    expect(screen.getByRole("radio", { name: /Require @superplaneagent/ })).not.toBeChecked();
    expect(screen.getByRole("radio", { name: /Choose bots/ })).toBeChecked();
    expect(screen.getByTestId("discussion-setup-bot-coderabbitai")).toHaveAttribute("aria-selected", "true");
  });

  it("switches mention and bot modes without free-text fields", async () => {
    const user = userEvent.setup();
    const { onSave } = renderChecksPopup(vi.fn(), discussionDraft(), "org-1", "gh-1");

    expect(screen.getByRole("radio", { name: /Require @superplaneagent/ })).toBeChecked();
    expect(screen.getByRole("radio", { name: /Ignore bots/ })).toBeChecked();
    expect(screen.queryByTestId("discussion-setup-bots-list")).not.toBeInTheDocument();

    await user.click(screen.getByRole("radio", { name: /Start from any human comment/ }));
    await user.click(screen.getByRole("radio", { name: /Choose bots/ }));
    expect(screen.getByTestId("discussion-setup-bot-coderabbitai")).toHaveAttribute("aria-selected", "false");
    await user.click(screen.getByTestId("discussion-setup-bot-coderabbitai"));
    await user.click(screen.getByTestId("pr-feedback-settings-save"));

    expect(onSave).toHaveBeenCalledWith(
      expect.objectContaining({
        mention: "",
        ignoreBots: true,
        allowedBots: ["coderabbitai"],
      }),
    );
  });

  it("shows a bot name field for Bitbucket instead of an empty catalog", async () => {
    const user = userEvent.setup();
    renderChecksPopup(vi.fn(), discussionDraft(), "org-1", "gh-1", { vcsProvider: "bitbucket" });
    await user.click(screen.getByRole("radio", { name: /Choose bots/ }));
    expect(screen.queryByTestId("discussion-setup-bots-empty")).not.toBeInTheDocument();
    expect(screen.queryByTestId("discussion-setup-bots-picker")).not.toBeInTheDocument();
    expect(screen.queryByTestId("discussion-setup-bot-coderabbitai")).not.toBeInTheDocument();
    expect(screen.getByLabelText("Bot name")).toBeInTheDocument();
  });
});

describe("PRFeedbackSettingsPopup check names", () => {
  const excludedNames = ["superplane/merge-confidence", "superplane/review-request", "  SuPeRpLaNe/future-check  "];

  it.each([false, true])(
    "drops excluded saved targets while preserving missing external names (loading=%s)",
    async (loading) => {
      vi.mocked(useIntegrationResources).mockReturnValue(
        mockIntegrationResources(
          loading ? [] : excludedNames.map((name) => ({ type: "status_check", id: name, name })),
          { isLoading: loading, isPending: loading, isFetching: loading },
        ),
      );
      const user = userEvent.setup();
      const draft = checksDraft({ checkNames: [...excludedNames, "build", "superplane-ci/build"] });
      const { onSave } = renderChecksPopup(vi.fn(), draft, "org-1", "gh-1");

      for (const name of excludedNames) {
        expect(screen.queryByTestId(`pr-feedback-check-option-${name.trim()}`)).not.toBeInTheDocument();
      }
      expect(screen.getByTestId("pr-feedback-check-option-build")).toHaveAttribute("aria-selected", "true");
      expect(screen.getByTestId("pr-feedback-check-option-superplane-ci/build")).toHaveAttribute(
        "aria-selected",
        "true",
      );
      await user.click(screen.getByTestId("pr-feedback-settings-save"));
      expect(onSave).toHaveBeenCalledWith({ ...draft, checkNames: ["build", "superplane-ci/build"] });
    },
  );

  it("requires an eligible selection before saving an excluded-only draft", async () => {
    vi.mocked(useIntegrationResources).mockReturnValue(
      mockIntegrationResources([{ type: "status_check", id: "build", name: "build" }]),
    );
    const user = userEvent.setup();
    const { onSave } = renderChecksPopup(vi.fn(), checksDraft({ checkNames: excludedNames }), "org-1", "gh-1");
    expect(screen.getByTestId("pr-feedback-settings-save")).toBeDisabled();
    await user.click(screen.getByTestId("pr-feedback-check-option-build"));
    expect(screen.getByTestId("pr-feedback-settings-save")).toBeEnabled();
    await user.click(screen.getByTestId("pr-feedback-settings-save"));
    expect(onSave).toHaveBeenCalledWith(expect.objectContaining({ checkNames: ["build"] }));
  });

  it("does not offer name or repository fields because those come from setup", () => {
    renderChecksPopup(vi.fn(), checksDraft({ checkNames: ["lint"] }), "org-1", "gh-1");

    expect(screen.queryByTestId("pr-feedback-name")).not.toBeInTheDocument();
    expect(screen.queryByTestId("pr-feedback-repository")).not.toBeInTheDocument();
    expect(screen.getByTestId("pr-feedback-check-names-picker")).toBeInTheDocument();
  });

  it("shows configured checks while other catalog checks are loading", () => {
    vi.mocked(useIntegrationResources).mockReturnValue(
      mockIntegrationResources([], { isLoading: true, isPending: true, isFetching: true }),
    );
    renderChecksPopup(vi.fn(), checksDraft({ checkNames: ["lint", "e2e"] }), "org-1", "gh-1");

    expect(screen.getByTestId("pr-feedback-check-option-lint")).toHaveAttribute("aria-selected", "true");
    expect(screen.getByTestId("pr-feedback-check-option-e2e")).toHaveAttribute("aria-selected", "true");
    expect(screen.getByTestId("pr-feedback-check-names-loading")).toHaveTextContent("Loading other status checks");
  });

  it("selects a check from the repository catalog", async () => {
    vi.mocked(useIntegrationResources).mockReturnValue(
      mockIntegrationResources([
        { type: "status_check", id: "lint", name: "lint" },
        { type: "status_check", id: "e2e", name: "e2e" },
      ]),
    );
    const user = userEvent.setup();
    renderChecksPopup(vi.fn(), checksDraft(), "org-1", "gh-1");

    const e2e = screen.getByTestId("pr-feedback-check-option-e2e");
    expect(e2e).toHaveAttribute("aria-selected", "false");
    await user.click(e2e);

    expect(screen.getByTestId("pr-feedback-check-option-e2e")).toHaveAttribute("aria-selected", "true");
    expect(screen.getByTestId("pr-feedback-check-option-lint")).toHaveAttribute("aria-selected", "false");
  });

  it("deselects a selected check from the catalog list", async () => {
    vi.mocked(useIntegrationResources).mockReturnValue(
      mockIntegrationResources([
        { type: "status_check", id: "lint", name: "lint" },
        { type: "status_check", id: "unit", name: "unit" },
      ]),
    );
    const user = userEvent.setup();
    renderChecksPopup(vi.fn(), checksDraft({ checkNames: ["lint", "unit"] }), "org-1", "gh-1");

    await user.click(screen.getByTestId("pr-feedback-check-option-lint"));

    expect(screen.getByTestId("pr-feedback-check-option-lint")).toHaveAttribute("aria-selected", "false");
    expect(screen.getByTestId("pr-feedback-check-option-unit")).toHaveAttribute("aria-selected", "true");
  });

  it("saves only the selected catalog checks", async () => {
    vi.mocked(useIntegrationResources).mockReturnValue(
      mockIntegrationResources([
        { type: "status_check", id: "lint", name: "lint" },
        { type: "status_check", id: "e2e", name: "e2e" },
      ]),
    );
    const user = userEvent.setup();
    const { onSave } = renderChecksPopup(vi.fn(), checksDraft(), "org-1", "gh-1");

    await user.click(screen.getByTestId("pr-feedback-check-option-e2e"));
    await user.click(screen.getByTestId("pr-feedback-settings-save"));

    expect(onSave).toHaveBeenCalledWith(expect.objectContaining({ checkNames: ["e2e"] }));
  });
});

describe("PRFeedbackSettingsPopup additional integrations", () => {
  beforeEach(() => {
    vi.mocked(useConnectedIntegrations).mockReturnValue(
      mockConnectedIntegrations([
        {
          metadata: { id: "int-circleci", name: "circleci-prod", integrationName: "circleci" },
          status: { state: "ready" },
        },
      ]),
    );
  });

  it("shows the integration icon next to the integration name", () => {
    renderChecksPopup(vi.fn(), checksDraft(), "org-1");

    const row = screen.getByTestId("pr-feedback-integration-int-circleci");
    expect(row).toHaveAttribute("role", "option");
    expect(row).toHaveAttribute("aria-selected", "false");
    expect(within(row).getByTestId("integration-icon-circleci")).toBeInTheDocument();
    expect(row).toHaveTextContent("circleci-prod");
    expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
  });

  it("selects an integration with the same picker as status checks", async () => {
    const user = userEvent.setup();
    const { onSave } = renderChecksPopup(vi.fn(), checksDraft({ checkNames: ["lint"] }), "org-1", "gh-1");

    const row = screen.getByTestId("pr-feedback-integration-int-circleci");
    expect(row).toHaveAttribute("aria-selected", "false");
    await user.click(row);
    expect(row).toHaveAttribute("aria-selected", "true");

    await user.click(screen.getByTestId("pr-feedback-settings-save"));
    expect(onSave).toHaveBeenCalledWith(expect.objectContaining({ runnerIntegrationIds: ["int-circleci"] }));
  });

  it("saves integration access while YAML-managed check settings stay read-only", async () => {
    const user = userEvent.setup();
    const settings = checksDraft({ checkNames: ["lint"], maximumAttempts: 4 });
    const { onSave } = renderChecksPopup(vi.fn(), settings, "org-1", "gh-1", { yamlManaged: true });

    expect(screen.getByLabelText("Maximum automatic fix attempts")).toBeDisabled();
    expect(screen.getByTestId("pr-feedback-check-option-lint")).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Delete automation" })).not.toBeInTheDocument();
    await user.click(screen.getByTestId("pr-feedback-integration-int-circleci"));
    expect(screen.getByTestId("pr-feedback-integration-int-circleci")).toHaveAttribute("aria-selected", "true");
    await user.click(screen.getByTestId("pr-feedback-settings-save"));

    expect(onSave).toHaveBeenCalledWith({ ...settings, runnerIntegrationIds: ["int-circleci"] });
  });

  it("groups integrations of the same type next to each other", () => {
    vi.mocked(useConnectedIntegrations).mockReturnValue(
      mockConnectedIntegrations([
        { metadata: { id: "int-slack-2", name: "slack-eng", integrationName: "slack" }, status: { state: "ready" } },
        {
          metadata: { id: "int-circleci-2", name: "circleci-staging", integrationName: "circleci" },
          status: { state: "ready" },
        },
        {
          metadata: { id: "int-semaphore-1", name: "semaphore-prod", integrationName: "semaphore" },
          status: { state: "ready" },
        },
        {
          metadata: { id: "int-circleci-1", name: "circleci-prod", integrationName: "circleci" },
          status: { state: "ready" },
        },
      ]),
    );

    renderChecksPopup(vi.fn(), checksDraft(), "org-1");

    const list = screen.getByTestId("pr-feedback-integrations");
    const rows = within(list).getAllByRole("listitem");
    expect(rows.map((row) => row.textContent)).toEqual(["circleci-prod", "circleci-staging", "semaphore-prod"]);
  });

  it("hides connected integrations that are not common status-check tools", () => {
    vi.mocked(useConnectedIntegrations).mockReturnValue(
      mockConnectedIntegrations([
        { metadata: { id: "int-slack-1", name: "slack-alerts", integrationName: "slack" }, status: { state: "ready" } },
        {
          metadata: { id: "int-cloudflare", name: "cloudflare-prod", integrationName: "cloudflare" },
          status: { state: "ready" },
        },
      ]),
    );

    renderChecksPopup(vi.fn(), checksDraft(), "org-1");

    const list = screen.getByTestId("pr-feedback-integrations");
    expect(list).toHaveTextContent("cloudflare-prod");
    expect(list).not.toHaveTextContent("slack-alerts");
  });

  it("links to the organization Integrations page", () => {
    renderChecksPopup(vi.fn(), checksDraft(), "org-1");

    expect(
      screen.getByText(
        /Give the agent access to CI logs from Semaphore, CircleCI, Harness, Cloudflare, or Cloudsmith/,
        {
          exact: false,
        },
      ),
    ).toHaveTextContent(
      "Give the agent access to CI logs from Semaphore, CircleCI, Harness, Cloudflare, or Cloudsmith. If this list does not include the integration you need, go to the Integrations page and connect it.",
    );
    const link = screen.getByRole("link", { name: "Integrations page" });
    expect(link).toHaveAttribute("href", organizationIntegrationsPath("org-1"));
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveAttribute("rel", "noreferrer");
  });

  it("hides the Integrations link when the organization id is missing", () => {
    renderChecksPopup();

    expect(screen.queryByTestId("pr-feedback-integrations-page")).not.toBeInTheDocument();
  });

  it("keeps the Integrations link when no extra integrations are connected", () => {
    vi.mocked(useConnectedIntegrations).mockReturnValue(mockConnectedIntegrations());
    renderChecksPopup(vi.fn(), checksDraft(), "org-1");

    expect(screen.getByTestId("pr-feedback-integrations-empty")).toBeInTheDocument();
    expect(screen.getByTestId("pr-feedback-integrations-page")).toHaveAttribute(
      "href",
      organizationIntegrationsPath("org-1"),
    );
  });
});

describe("PRFeedbackSettingsPopup automation", () => {
  it("hides the Agent tab when the canvas has no agent", () => {
    renderAutomationPopup();

    expect(screen.getAllByRole("tab").map((tab) => tab.textContent)).toEqual(["General", "Runs"]);
    expect(screen.queryByTestId("pr-feedback-settings-tab-agent")).not.toBeInTheDocument();
  });
});

describe("PRFeedbackSettingsPopup model settings", () => {
  const sources = [
    ["discussion", discussionDraft()],
    ["checks", checksDraft({ checkNames: ["lint"] })],
  ] as const;

  it.each([false, true])(
    "synchronizes saved settings only when their contents change (changed=%s)",
    async (changed) => {
      const user = userEvent.setup();
      const settings = checksDraft({ checkNames: ["lint"] });
      const { rerender, onSave } = renderAgentSettingsPopup(settings);
      const attempts = screen.getByLabelText("Maximum automatic fix attempts");
      await user.clear(attempts);
      await user.type(attempts, "5");

      const nextSettings = { ...settings, maximumAttempts: changed ? 7 : settings.maximumAttempts };
      rerender(nextSettings);

      expect(attempts).toHaveValue(changed ? 7 : 5);
      await user.click(screen.getByTestId("pr-feedback-settings-save"));
      expect(onSave).toHaveBeenCalledWith({ ...nextSettings, maximumAttempts: changed ? 7 : 5 });
    },
  );

  it("uses incoming agent drafts until the model is edited", async () => {
    const user = userEvent.setup();
    const settings = discussionDraft();
    const { rerender, onAgentSave } = renderAgentSettingsPopup(settings);
    const incomingAgent = {
      ...PLANNING_REVIEW_DRAFT,
      components: PLANNING_REVIEW_DRAFT.components.map((component) => ({
        ...component,
        configuration: { ...component.configuration, model: "opus" },
      })),
    };
    rerender(settings, incomingAgent);
    expect(screen.getByRole("combobox")).toHaveTextContent("Claude Opus");

    await user.click(screen.getByRole("combobox"));
    await user.click(screen.getByRole("option", { name: "Claude Sonnet" }));
    rerender({ ...settings, maximumAttempts: 7 }, incomingAgent);
    expect(screen.getByRole("combobox")).toHaveTextContent("Claude Sonnet");

    rerender(settings, incomingAgent, true);
    expect(screen.getByTestId("pr-feedback-settings-save")).toBeDisabled();
    rerender(settings, incomingAgent, false);
    await user.click(screen.getByTestId("pr-feedback-settings-save"));
    expect(onAgentSave).toHaveBeenCalledWith(
      expect.objectContaining({
        components: [expect.objectContaining({ configuration: expect.objectContaining({ model: "sonnet" }) })],
      }),
    );
  });

  it.each([null, { ...PLANNING_REVIEW_DRAFT, components: [] }])(
    "disables Save when the supplied agent has no components (%j)",
    (agentDraft) => {
      const settings = discussionDraft();
      const { rerender } = renderAgentSettingsPopup(settings, { agentDraft });
      expect(screen.getByTestId("pr-feedback-settings-save")).toBeDisabled();

      rerender(settings, PLANNING_REVIEW_DRAFT);
      expect(screen.getByTestId("pr-feedback-settings-save")).toBeEnabled();
    },
  );

  it.each(sources)("shows the model picker in General for %s", (_source, settings) => {
    renderAgentSettingsPopup(settings);

    expect(screen.getAllByRole("tab").map((tab) => tab.textContent)).toEqual(["General", "Runs"]);
    expect(screen.getByRole("group", { name: "Default model" })).toBeInTheDocument();
    expect(screen.getByRole("combobox")).toHaveTextContent("Claude Sonnet");
    expect(screen.queryByText("Concurrency")).not.toBeInTheDocument();
    expect(screen.queryByTestId("planning-review-editor")).not.toBeInTheDocument();
  });

  it.each(sources)("opens General for an old agent deep link for %s", (_source, settings) => {
    renderAgentSettingsPopup(settings, { initialPath: "/?prFeedbackSettings=agent", probe: <SearchProbe /> });

    expect(screen.getByTestId("pr-feedback-settings-tab-general")).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("group", { name: "Default model" })).toBeInTheDocument();
  });

  it.each(sources)("saves the model and general settings together for %s", async (_source, settings) => {
    const user = userEvent.setup();
    const { onAgentSave, onSave, onClose } = renderAgentSettingsPopup(settings);

    await user.click(screen.getByRole("combobox"));
    await user.click(screen.getByRole("option", { name: "Claude Opus" }));
    expect(onAgentSave).not.toHaveBeenCalled();
    await user.click(screen.getByTestId("pr-feedback-settings-save"));

    expect(onAgentSave).toHaveBeenCalledWith(
      expect.objectContaining({
        components: [
          expect.objectContaining({
            configuration: expect.objectContaining({ model: "opus" }),
          }),
        ],
      }),
    );
    expect(onSave).toHaveBeenCalledWith(settings);
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("keeps settings open and shows an error when the model cannot be saved", async () => {
    const user = userEvent.setup();
    const { onAgentSave, onSave, onClose } = renderAgentSettingsPopup(discussionDraft());
    onAgentSave.mockRejectedValueOnce(new Error("Could not save the model."));

    await user.click(screen.getByRole("combobox"));
    await user.click(screen.getByRole("option", { name: "Claude Opus" }));
    await user.click(screen.getByTestId("pr-feedback-settings-save"));

    expect(await screen.findByRole("alert")).toHaveTextContent("Could not save the model.");
    expect(onSave).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
  });

  it("disables Save while the agent settings load", () => {
    renderAgentSettingsPopup(checksDraft({ checkNames: ["lint"] }), { agentLoading: true });

    expect(screen.getByTestId("pr-feedback-settings-save")).toBeDisabled();
    expect(screen.getByRole("status")).toHaveTextContent("Loading");
  });

  it("keeps General available when the canvas has no agent", () => {
    renderAgentSettingsPopup(discussionDraft(), { initialTab: "agent", withAgent: false });

    expect(screen.getByTestId("pr-feedback-settings-tab-general")).toHaveAttribute("aria-selected", "true");
    expect(screen.queryByRole("group", { name: "Default model" })).not.toBeInTheDocument();
    expect(screen.getByTestId("pr-feedback-settings-save")).toBeEnabled();
  });
});

describe("YAML-managed PR agent settings", () => {
  it.each([checksDraft({ checkNames: ["lint"] }), discussionDraft()])(
    "locks the runner fleet for $source feedback",
    async (settings) => {
      showFleets = true;
      renderAgentSettingsPopup(settings, { yamlManaged: true });
      expect(screen.getByRole("switch", { name: "Skip setup commands" })).toBeDisabled();
      expect(await screen.findByRole("combobox", { name: "Runner fleet" })).toBeDisabled();
      if (settings.source === "discussion") expect(screen.getByTestId("pr-feedback-settings-save")).toBeDisabled();
    },
  );
});
