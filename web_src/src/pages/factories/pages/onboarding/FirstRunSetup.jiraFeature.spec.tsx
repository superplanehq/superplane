import { render, renderHook, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "bun:test";

import { FIRST_RUN_COPY } from "./first-run/firstRunCopy";
import { withFirstRunQuery } from "./firstRunTestQuery";
import { EMPTY_LINEAR_INTAKE_SCOPE } from "../linearIntakeScope";
import { selectLinearProject } from "../linearScopeFields.testHelpers";
import { FirstRunSetup } from "./FirstRunSetup";
import { useOnboardingSetupState, type OnboardingSetupApi } from "./useOnboardingSetupState";
import type { useOnboardingPageModel } from "./useOnboardingPageModel";

type OnboardingPageModel = ReturnType<typeof useOnboardingPageModel>;

const feature = vi.hoisted(() => ({
  organizationReady: true,
  isLoading: false,
}));

vi.mock("@/hooks/useExperimentalFeature", () => ({
  useExperimentalFeature: () => ({
    has: () => false,
    isLoading: feature.isLoading,
    organizationReady: feature.organizationReady,
  }),
}));

vi.mock("../../layout/factoriesLayoutContext", () => ({
  useFactoriesLayout: () => ({
    organizationId: "org-1",
    factoryId: "factory-1",
    factoryKey: "PAY",
    routeSegment: "pay",
    factory: { id: "factory-1", key: "PAY", name: "New workspace", onboarding: { vcsIntegrationId: "github-1" } },
    factories: [{ id: "factory-1", key: "PAY", name: "New workspace", onboarding: { vcsIntegrationId: "github-1" } }],
  }),
}));

vi.mock("@/contexts/useAccount", () => ({
  useAccount: () => ({ account: { id: "account-1", name: "Ada Lovelace", email: "ada@example.com" } }),
}));

vi.mock("@/hooks/useMe", () => ({
  useMe: () => ({ data: { id: "user-1" } }),
}));

vi.mock("@/posthog", () => ({ posthog: { reset: vi.fn() } }));

vi.mock("./useFirstRunGitHubEnterprise", () => ({
  useFirstRunGitHubEnterprise: () => ({
    connect: vi.fn(),
    submitOwner: vi.fn(),
    resume: vi.fn(),
    ready: false,
    currentStepName: "",
  }),
}));

vi.mock("@/hooks/useIntegrations", () => ({
  useIntegrationResources: (_organizationId: string, _integrationId: string, resourceType: string) => ({
    data:
      resourceType === "team"
        ? [{ id: "team-1", name: "Platform (PLT)" }]
        : resourceType === "project"
          ? [{ id: "project-1", name: "Checkout" }]
          : resourceType === "label"
            ? [{ id: "label-1", name: "bug" }]
            : [
                { id: "todo", name: "To Do" },
                { id: "qa", name: "QA" },
                { id: "done", name: "Done" },
              ],
    isLoading: false,
    isError: false,
    isPending: false,
    refetch: vi.fn(),
  }),
}));

vi.mock("./useBitbucketOnboarding", () => ({
  useBitbucketOnboarding: () => ({
    data: { providerConfigured: false, identity: undefined, repositories: [], installUrl: "" },
    isPending: false,
    error: null,
    startInstallation: { mutateAsync: vi.fn() },
  }),
}));

vi.mock("./useGitHubOnboarding", () => ({
  useGitHubOnboarding: () => ({
    data: {
      providerConfigured: true,
      accountConnectionRequired: true,
      identity: { userId: "42", login: "octocat" },
      repositories: [{ repositoryId: "201", installationId: "101", fullName: "acme/api", defaultBranch: "main" }],
      pendingRequests: [],
      synchronizing: false,
    },
    isPending: false,
    error: null,
    startInstallation: { mutateAsync: vi.fn() },
    configureInstallation: { mutateAsync: vi.fn() },
  }),
  useGitHubInstallationChecks: vi.fn(),
}));

vi.mock("@/hooks/useAccountOrganizations", () => ({
  useAccountOrganizations: () => ({ data: [{ id: "org-1", name: "Acme" }], refetch: vi.fn() }),
}));

vi.mock("./AgentStep", () => ({
  AgentStep: () => <div data-testid="agent-step" />,
}));

function setupState(): OnboardingSetupApi {
  const { result } = renderHook(() => useOnboardingSetupState("Payments Service", { simulateDiscovery: false }));
  return result.current;
}

type SetupOptions = NonNullable<Parameters<typeof useOnboardingSetupState>[1]>;

function LiveJiraSetup({
  model,
  setupOptions,
  setupRef,
}: {
  model: OnboardingPageModel;
  setupOptions: SetupOptions;
  setupRef: { current: OnboardingSetupApi | null };
}) {
  const setup = useOnboardingSetupState("Payments Service", {
    ...setupOptions,
    initial: { vcsHost: "github", selectedRepo: "acme/api", ...setupOptions.initial },
  });
  setupRef.current = setup;
  return <FirstRunSetup model={{ ...model, setup }} />;
}

function pageModel(overrides: Partial<OnboardingPageModel> = {}): OnboardingPageModel {
  return {
    setup: setupState(),
    hostedAgentReady: false,
    hostedModelsAvailable: false,
    modelAccess: { showConnectAgent: false, ready: true, error: null, verify: async () => false },
    agentProviders: [],
    subscription: { codex: undefined, claude: undefined },
    agentCredentialChoice: null,
    setAgentCredentialChoice: vi.fn(),
    agentLoading: false,
    agentModelPicker: undefined,
    agentProviderId: undefined,
    openSection: "issues",
    setOpenSection: vi.fn(),
    requestConnect: vi.fn(),
    selectCatalogRepository: vi.fn().mockResolvedValue(true),
    selectBitbucketRepository: vi.fn().mockResolvedValue(true),
    selectBitbucketForgeRepository: vi.fn().mockResolvedValue(true),
    selectGitHubEnterpriseRepository: vi.fn().mockResolvedValue(true),
    bindGitHubEnterpriseIntegration: vi.fn(),
    githubIntegrationId: "",
    githubHost: "",
    bitbucketIntegrationId: "",
    branchIntegrationId: "",
    defaultBranchRequired: false,
    chosenDefaultBranch: "",
    setChosenDefaultBranch: vi.fn(),
    requireDefaultBranch: vi.fn(),
    clearDefaultBranchRequirement: vi.fn(),
    saveChosenDefaultBranch: vi.fn().mockResolvedValue(true),
    integrationDialogs: <></>,
    canConfigureWorkspace: true,
    saving: false,
    saveName: vi.fn().mockResolvedValue(true),
    saveAgent: vi.fn().mockResolvedValue(true),
    saveIssues: vi.fn().mockResolvedValue(true),
    finish: vi.fn(),
    provisionedDestination: null,
    githubOwner: undefined,
    jiraIntegrationId: "",
    jiraProjectId: "",
    setJiraProjectId: vi.fn(),
    jiraCompletion: { jiraMoveOnComplete: true, jiraCompletionColumn: "" },
    jiraProjects: [],
    jiraProjectsLoading: false,
    jiraProjectsError: false,
    retryJiraProjects: vi.fn(),
    linearIntegrationId: "",
    linearScope: EMPTY_LINEAR_INTAKE_SCOPE,
    changeLinearScope: vi.fn(),
    ...overrides,
  };
}

function renderLiveSetup(model: OnboardingPageModel, setupOptions: SetupOptions) {
  const setupRef = { current: null as OnboardingSetupApi | null };
  const view = render(
    withFirstRunQuery(
      <MemoryRouter initialEntries={["/org-1/workspaces/PAY/setup?step=issues"]}>
        <LiveJiraSetup model={model} setupOptions={setupOptions} setupRef={setupRef} />
      </MemoryRouter>,
    ),
  );
  return { ...view, setupRef };
}

describe("FirstRunSetup Jira intake", () => {
  beforeEach(() => {
    feature.organizationReady = true;
    feature.isLoading = false;
  });

  it("lets the user keep a saved Jira choice without an experimental feature", async () => {
    const user = userEvent.setup();
    const model = pageModel({
      hostedAgentReady: true,
      hostedModelsAvailable: true,
      jiraIntegrationId: "jira-1",
      jiraProjectId: "PAY",
      jiraProjects: [{ id: "PAY", name: "Payments" }],
    });

    const { setupRef } = renderLiveSetup(model, {
      simulateDiscovery: false,
      connected: new Set(["jira"]),
      initial: { issuesChoice: "jira" },
    });

    expect(
      screen.getByRole("heading", { name: FIRST_RUN_COPY.tickets.setupHeadline(FIRST_RUN_COPY.tickets.jira) }),
    ).toBeInTheDocument();
    expect(screen.queryByTestId("first-run-jira-choice-notice")).not.toBeInTheDocument();
    expect(screen.getByTestId("first-run-jira-projects")).toBeInTheDocument();
    expect(setupRef.current?.issuesChoice).toBe("jira");

    await user.click(screen.getByTestId("first-run-confirm-projects"));
    await user.click(screen.getByRole("button", { name: FIRST_RUN_COPY.tickets.analyze }));

    await waitFor(() => expect(model.finish).toHaveBeenCalledTimes(1));
    expect(model.saveIssues).toHaveBeenCalledWith("jira");
  });

  it("keeps a saved Jira choice when the organization model lookup fails", async () => {
    const error = new Error("Model sources unavailable");
    const user = userEvent.setup();
    const model = pageModel({
      modelAccess: { showConnectAgent: false, ready: false, error, verify: vi.fn().mockRejectedValue(error) },
      hostedAgentReady: true,
      hostedModelsAvailable: true,
      jiraIntegrationId: "jira-1",
      jiraProjectId: "PAY",
      jiraProjects: [{ id: "PAY", name: "Payments" }],
    });

    const { setupRef } = renderLiveSetup(model, {
      simulateDiscovery: false,
      connected: new Set(["jira"]),
      initial: { issuesChoice: "jira" },
    });

    expect(screen.queryByTestId("first-run-jira-choice-notice")).not.toBeInTheDocument();
    await user.click(screen.getByTestId("first-run-confirm-projects"));
    expect(screen.getByTestId("first-run-analyze-tickets")).toBeEnabled();
    expect(setupRef.current?.issuesChoice).toBe("jira");

    await user.click(screen.getByTestId("first-run-analyze-tickets"));

    await waitFor(() => expect(model.saveIssues).toHaveBeenCalledWith("jira"));
    expect(screen.getByTestId("first-run-tickets")).toBeInTheDocument();
    expect(model.finish).not.toHaveBeenCalled();
  });

  it("does not block ticket choices while the organization lookup is loading", () => {
    feature.isLoading = true;

    renderLiveSetup(pageModel(), { simulateDiscovery: false });

    expect(screen.getByText(FIRST_RUN_COPY.tickets.jiraHelper)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Jira issues/ })).toBeEnabled();
    expect(screen.getByText(FIRST_RUN_COPY.tickets.linearHelper)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Linear issues/ })).toBeEnabled();
    expect(screen.queryByText("Coming soon")).not.toBeInTheDocument();
  });

  it("shows Linear without an organization feature", async () => {
    const user = userEvent.setup();
    const model = pageModel({
      hostedAgentReady: true,
      hostedModelsAvailable: true,
      linearIntegrationId: "linear-1",
      linearScope: { ...EMPTY_LINEAR_INTAKE_SCOPE, teamId: "team-1" },
    });

    const { setupRef } = renderLiveSetup(model, {
      simulateDiscovery: false,
      connected: new Set(["linear"]),
      initial: { issuesChoice: "linear" },
    });

    expect(screen.queryByText(FIRST_RUN_COPY.tickets.linearSoonHelper)).not.toBeInTheDocument();
    expect(screen.queryByTestId("first-run-linear-choice-notice")).not.toBeInTheDocument();
    expect(screen.getByTestId("first-run-linear-scope")).toBeInTheDocument();
    expect(setupRef.current?.issuesChoice).toBe("linear");

    await selectLinearProject(user, "Checkout");
    expect(model.changeLinearScope).toHaveBeenCalledWith({
      ...EMPTY_LINEAR_INTAKE_SCOPE,
      teamId: "team-1",
      projectIds: ["project-1"],
    });
  });

  it("keeps setup available after Connect GitHub selects a saved connection", async () => {
    const user = userEvent.setup();
    const requestConnect = vi.fn().mockResolvedValue(false);
    const model = pageModel({ requestConnect });

    renderLiveSetup(model, { simulateDiscovery: false });

    await user.click(screen.getByRole("button", { name: /GitHub issues/ }));
    const connectGitHub = FIRST_RUN_COPY.tickets.stepConnect(FIRST_RUN_COPY.tickets.githubIssues);
    await user.click(screen.getByRole("button", { name: connectGitHub }));

    await waitFor(() => {
      expect(requestConnect).toHaveBeenCalledWith("github");
      expect(screen.getByTestId("first-run-tickets")).not.toHaveAttribute("aria-busy");
    });
    expect(screen.getByTestId("first-run-back")).toBeEnabled();
    expect(screen.getByRole("button", { name: connectGitHub })).toBeEnabled();
  });

  it("keeps a saved Linear choice while the feature lookup is loading", () => {
    feature.isLoading = true;
    const model = pageModel({
      hostedAgentReady: true,
      hostedModelsAvailable: true,
      linearIntegrationId: "linear-1",
      linearScope: { ...EMPTY_LINEAR_INTAKE_SCOPE, teamId: "team-1" },
    });

    const { setupRef } = renderLiveSetup(model, {
      simulateDiscovery: false,
      connected: new Set(["linear"]),
      initial: { issuesChoice: "linear" },
    });

    expect(screen.queryByTestId("first-run-linear-choice-notice")).not.toBeInTheDocument();
    expect(screen.getByTestId("first-run-linear-scope")).toBeInTheDocument();
    expect(screen.getByTestId("first-run-confirm-projects")).toBeEnabled();
    expect(setupRef.current?.issuesChoice).toBe("linear");
  });
});

vi.mock("@/hooks/useOrganizationBilling", () => ({
  organizationBillingQueryKey: (id: string) => ["organizations", id, "billing"],
  useOrganizationBilling: () => ({
    data: { billingEnabled: false, productFeatures: { byo_key: false } },
    isSuccess: true,
    refetch: async () => ({ data: { billingEnabled: false, productFeatures: { byo_key: false } } }),
  }),
}));

vi.mock("@/hooks/useOrganizationWorkspaceUsage", () => ({
  useOrganizationWorkspaceUsage: () => ({
    data: { defaultHostedProvider: "openrouter", defaultHostedModel: "openai/gpt-5" },
    isSuccess: true,
    isPending: false,
    isError: false,
    refetch: async () => ({ data: { defaultHostedProvider: "openrouter", defaultHostedModel: "openai/gpt-5" } }),
  }),
}));
