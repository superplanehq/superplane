import { act, render, renderHook, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "bun:test";

import { FEATURE_GITHUB_ENTERPRISE } from "@/lib/license";
import { EMPTY_LINEAR_INTAKE_SCOPE } from "../linearIntakeScope";
import { FirstRunSetup } from "./FirstRunSetup";
import { withFirstRunQuery } from "./firstRunTestQuery";
import type { IntegrationId } from "./onboardingFixtures";
import {
  githubOnboardingIntegrationId,
  resolvedOnboardingGithubEnterprise,
  writeOnboardingGithubEnterprise,
} from "./onboardingGithubEnterprise";
import { useOnboardingSetupState, type OnboardingSetupApi } from "./useOnboardingSetupState";
import type { useOnboardingPageModel } from "./useOnboardingPageModel";

type OnboardingPageModel = ReturnType<typeof useOnboardingPageModel>;

const gheApp = vi.hoisted(() => ({
  ready: false,
  currentStepName: "",
  ownerStepReady: false,
  connect: vi.fn().mockResolvedValue(true),
  submitOwner: vi.fn().mockResolvedValue(true),
  resume: vi.fn().mockReturnValue(true),
}));

vi.mock("./useFirstRunGitHubEnterprise", () => ({
  useFirstRunGitHubEnterprise: () => ({
    connect: gheApp.connect,
    submitOwner: gheApp.submitOwner,
    resume: gheApp.resume,
    ready: gheApp.ready,
    currentStepName: gheApp.currentStepName,
    ownerStepReady: gheApp.ownerStepReady,
  }),
}));

vi.mock("@/hooks/useIntegrations", () => ({
  useIntegrationResources: () => ({
    data: [{ name: "acme/api" }, { name: "acme/web" }],
    isLoading: false,
    isError: false,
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
    data: { providerConfigured: false, accountConnectionRequired: true, identity: undefined, repositories: [] },
    isPending: false,
    error: null,
    startInstallation: { mutateAsync: vi.fn() },
    configureInstallation: { mutateAsync: vi.fn() },
    selectIdentity: { mutateAsync: vi.fn() },
  }),
  useGitHubInstallationChecks: vi.fn(),
}));

vi.mock("../../layout/factoriesLayoutContext", () => ({
  useFactoriesLayout: () => ({
    organizationId: "org-1",
    factoryId: "factory-1",
    factoryKey: "PAY",
    routeSegment: "pay",
    factory: { id: "factory-1", key: "PAY", name: "Payments" },
    factories: [{ id: "factory-1", key: "PAY", name: "Payments" }],
  }),
}));

let billingEnabled: boolean;
let accountLoading: boolean;

vi.mock("@/contexts/useAccount", () => ({
  useAccount: () => ({
    loading: accountLoading,
    account: accountLoading
      ? null
      : {
          id: "account-1",
          name: "Ada Lovelace",
          email: "ada@example.com",
          billing_enabled: billingEnabled,
        },
  }),
}));

vi.mock("@/hooks/useAccountOrganizations", () => ({
  useAccountOrganizations: () => ({ data: [{ id: "org-1", name: "Acme" }] }),
}));

vi.mock("@/hooks/useExperimentalFeature", () => ({
  useExperimentalFeature: () => ({ has: () => false, isLoading: false, organizationReady: true }),
}));

vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({ canAct: () => true, isLoading: false }),
}));

vi.mock("@/hooks/useOrganizationBilling", () => ({
  organizationBillingQueryKey: (id: string) => ["organizations", id, "billing"],
  useOrganizationBilling: () => ({
    data: { billingEnabled: false, productFeatures: { byo_key: true } },
    isPending: false,
    isSuccess: true,
    refetch: async () => ({ data: { billingEnabled: false, productFeatures: { byo_key: true } } }),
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

vi.mock("@/posthog", () => ({ posthog: { reset: vi.fn() } }));
vi.mock("./AgentStep", () => ({ AgentStep: () => <div data-testid="agent-step" /> }));

function pageModel(setup: OnboardingSetupApi, overrides: Partial<OnboardingPageModel> = {}): OnboardingPageModel {
  return {
    setup,
    hostedAgentReady: true,
    hostedModelsAvailable: true,
    modelAccess: { showConnectAgent: false, ready: true, error: null, verify: async () => false },
    agentProviders: [],
    subscription: { codex: undefined, claude: undefined },
    agentCredentialChoice: null,
    setAgentCredentialChoice: vi.fn(),
    agentLoading: false,
    agentModelPicker: undefined,
    agentProviderId: undefined,
    openSection: "vcs",
    setOpenSection: vi.fn(),
    requestConnect: vi.fn(),
    selectCatalogRepository: vi.fn().mockResolvedValue(true),
    selectBitbucketRepository: vi.fn().mockResolvedValue(true),
    selectBitbucketForgeRepository: vi.fn().mockResolvedValue(true),
    selectGitHubEnterpriseRepository: vi.fn().mockResolvedValue(true),
    bindGitHubEnterpriseIntegration: vi.fn(),
    githubIntegrationId: "int-ghe",
    githubHost: "",
    bitbucketIntegrationId: "",
    branchIntegrationId: "int-ghe",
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

function renderSetup(setup: OnboardingSetupApi, path: string, enterpriseFeatures = [FEATURE_GITHUB_ENTERPRISE]) {
  return render(
    withFirstRunQuery(
      <MemoryRouter initialEntries={[path]}>
        <FirstRunSetup model={pageModel(setup)} />
      </MemoryRouter>,
      enterpriseFeatures,
    ),
  );
}

describe("FirstRunSetup GitHub Enterprise Cloud", () => {
  beforeEach(() => {
    sessionStorage.clear();
    billingEnabled = false;
    accountLoading = false;
    gheApp.ready = false;
    gheApp.currentStepName = "";
    gheApp.ownerStepReady = false;
    gheApp.connect.mockReset();
    gheApp.connect.mockResolvedValue(true);
    gheApp.submitOwner.mockClear();
    gheApp.resume.mockClear();
  });

  it.each([
    { deployment: "SaaS", billing: true, licensed: false, option: "hidden" },
    { deployment: "SaaS", billing: true, licensed: true, option: "enabled" },
    { deployment: "self-hosted", billing: false, licensed: false, option: "disabled" },
    { deployment: "self-hosted", billing: false, licensed: true, option: "enabled" },
  ])(
    "shows the Enterprise option as $option on $deployment (licensed: $licensed)",
    async ({ billing, licensed, option }) => {
      billingEnabled = billing;
      const user = userEvent.setup();
      const hook = renderHook(() => useOnboardingSetupState("Payments", { simulateDiscovery: false }));
      renderSetup(hook.result.current, "/org-1/workspaces/PAY/setup", licensed ? [FEATURE_GITHUB_ENTERPRISE] : []);

      await user.click(screen.getByTestId("first-run-get-started"));
      const chooser = within(screen.getByTestId("first-run-host"));
      if (option === "hidden") {
        expect(chooser.getByRole("button", { name: /^GitHub Connect/ })).toBeEnabled();
        expect(chooser.queryByRole("button", { name: /GitHub Enterprise Cloud/ })).not.toBeInTheDocument();
        return;
      }
      const enterprise = chooser.getByRole("button", { name: /GitHub Enterprise Cloud/ });
      if (option === "disabled") {
        expect(enterprise).toBeDisabled();
        return;
      }
      await user.click(enterprise);
      expect(await screen.findByTestId("first-run-github-enterprise-hostname")).toBeVisible();
    },
  );

  it("waits for the account before showing the self-hosted host options", async () => {
    const user = userEvent.setup();
    accountLoading = true;
    const hook = renderHook(() => useOnboardingSetupState("Payments", { simulateDiscovery: false }));
    const setup = () =>
      withFirstRunQuery(
        <MemoryRouter initialEntries={["/org-1/workspaces/PAY/setup"]}>
          <FirstRunSetup model={pageModel(hook.result.current)} />
        </MemoryRouter>,
      );
    const { rerender } = render(setup());

    await user.click(screen.getByTestId("first-run-get-started"));
    const chooser = within(screen.getByTestId("first-run-host"));
    expect(chooser.getByRole("status")).toBeVisible();
    expect(chooser.queryByTestId("first-run-host-github")).not.toBeInTheDocument();

    accountLoading = false;
    rerender(setup());
    expect(await screen.findByRole("button", { name: /GitHub Enterprise Cloud/ })).toBeDisabled();
  });

  it.each([
    { host: "github", connectScreen: "first-run-connect" },
    { host: "bitbucket", connectScreen: "first-run-bitbucket-connect" },
  ])("opens the $host connection screen from the host chooser", async ({ host, connectScreen }) => {
    const user = userEvent.setup();
    function StatefulSetup() {
      const setup = useOnboardingSetupState("Payments", { simulateDiscovery: false });
      return <FirstRunSetup model={pageModel(setup)} />;
    }
    render(
      withFirstRunQuery(
        <MemoryRouter initialEntries={["/org-1/workspaces/PAY/setup"]}>
          <StatefulSetup />
        </MemoryRouter>,
        [FEATURE_GITHUB_ENTERPRISE],
      ),
    );

    await user.click(screen.getByTestId("first-run-get-started"));
    await user.click(within(screen.getByTestId(`first-run-host-${host}`)).getByRole("button"));
    expect(await screen.findByTestId(connectScreen)).toBeVisible();
  });

  it("does not continue with a repository missing from the Enterprise list", () => {
    gheApp.ready = true;
    writeOnboardingGithubEnterprise("factory-1", true, "acme.ghe.com", "int-ghe");
    const hook = renderHook(() => useOnboardingSetupState("Payments", { simulateDiscovery: false }));
    const connected = new Set<IntegrationId>(["github"]);
    Object.defineProperty(hook.result.current, "connected", { get: () => connected });
    act(() => {
      hook.result.current.selectVcsHost("github");
      hook.result.current.selectRepo("acme/dotcom");
    });

    renderSetup(hook.result.current, "/org-1/workspaces/PAY/setup?step=repo");

    expect(screen.getByTestId("first-run-continue-to-tickets")).toBeDisabled();
  });

  it("does not mark public GitHub as selected when returning from a saved Enterprise setup", async () => {
    const user = userEvent.setup();
    writeOnboardingGithubEnterprise("factory-1", true, "acme.ghe.com", "int-ghe");
    const hook = renderHook(() => useOnboardingSetupState("Payments", { simulateDiscovery: false }));
    hook.result.current.selectVcsHost("github");
    renderSetup(hook.result.current, "/org-1/workspaces/PAY/setup?step=ghe-host");

    // Back returns to the hostname first when the organization step is open.
    await user.click(screen.getByTestId("first-run-back"));
    await screen.findByTestId("first-run-github-enterprise-hostname");
    await user.click(screen.getByTestId("first-run-back"));
    const github = within(await screen.findByTestId("first-run-host-github")).getByRole("button");
    expect(github).toHaveAttribute("aria-pressed", "false");
  });

  it("creates a private GitHub App for the entered host", async () => {
    const user = userEvent.setup();
    writeOnboardingGithubEnterprise("factory-1", true);
    const hook = renderHook(() => useOnboardingSetupState("Payments", { simulateDiscovery: false }));
    hook.result.current.selectVcsHost("github");
    renderSetup(hook.result.current, "/org-1/workspaces/PAY/setup?step=ghe-host");

    await user.type(screen.getByTestId("first-run-github-enterprise-hostname"), "acme.ghe.com");
    await user.click(screen.getByTestId("first-run-github-enterprise-continue"));

    await waitFor(() => expect(gheApp.connect).toHaveBeenCalled());
    expect(gheApp.connect).toHaveBeenCalledWith("acme.ghe.com", expect.stringContaining("step=repo"));
    expect(screen.getByTestId("first-run-github-enterprise-host")).toBeInTheDocument();
    expect(screen.queryByText(/settings\/organization\/integrations/)).not.toBeInTheDocument();
  });

  it("asks for the GitHub organization after the hostname is accepted", () => {
    writeOnboardingGithubEnterprise("factory-1", true, "acme.ghe.com", "int-ghe");
    const hook = renderHook(() => useOnboardingSetupState("Payments", { simulateDiscovery: false }));
    hook.result.current.selectVcsHost("github");

    renderSetup(hook.result.current, "/org-1/workspaces/PAY/setup?step=ghe-host");

    expect(screen.getByTestId("first-run-github-enterprise-organization")).toBeInTheDocument();
    expect(screen.queryByTestId("first-run-github-enterprise-hostname")).not.toBeInTheDocument();
  });

  it("waits for the organization step to be ready before creating the GitHub App", async () => {
    const user = userEvent.setup();
    writeOnboardingGithubEnterprise("factory-1", true, "acme.ghe.com", "int-ghe");
    const hook = renderHook(() => useOnboardingSetupState("Payments", { simulateDiscovery: false }));
    hook.result.current.selectVcsHost("github");

    const setup = () =>
      withFirstRunQuery(
        <MemoryRouter initialEntries={["/org-1/workspaces/PAY/setup?step=ghe-host"]}>
          <FirstRunSetup model={pageModel(hook.result.current)} />
        </MemoryRouter>,
        [FEATURE_GITHUB_ENTERPRISE],
      );
    const { rerender } = render(setup());

    await user.type(screen.getByTestId("first-run-github-enterprise-organization"), "acme");
    expect(screen.getByTestId("first-run-github-enterprise-create-app")).toBeDisabled();
    await user.click(screen.getByTestId("first-run-github-enterprise-create-app"));
    expect(gheApp.submitOwner).not.toHaveBeenCalled();

    gheApp.ownerStepReady = true;
    rerender(setup());
    await user.click(screen.getByTestId("first-run-github-enterprise-create-app"));

    expect(gheApp.submitOwner).toHaveBeenCalledWith("acme", expect.stringContaining("step=repo"));
  });

  it("returns to the hostname from the organization step", async () => {
    const user = userEvent.setup();
    writeOnboardingGithubEnterprise("factory-1", true, "acme.ghe.com", "int-ghe");
    const hook = renderHook(() => useOnboardingSetupState("Payments", { simulateDiscovery: false }));
    hook.result.current.selectVcsHost("github");

    renderSetup(hook.result.current, "/org-1/workspaces/PAY/setup?step=ghe-host");

    expect(screen.getByTestId("first-run-github-enterprise-organization")).toBeInTheDocument();
    await user.click(screen.getByTestId("first-run-back"));
    expect(await screen.findByTestId("first-run-github-enterprise-hostname")).toBeInTheDocument();
  });

  it("returns to the hostname screen from repository selection", async () => {
    const user = userEvent.setup();
    gheApp.ready = true;
    writeOnboardingGithubEnterprise("factory-1", true, "acme.ghe.com", "int-ghe");
    const hook = renderHook(() => useOnboardingSetupState("Payments", { simulateDiscovery: false }));
    const connected = new Set<IntegrationId>(["github"]);
    Object.defineProperty(hook.result.current, "connected", { get: () => connected });
    hook.result.current.selectVcsHost("github");

    renderSetup(hook.result.current, "/org-1/workspaces/PAY/setup?step=repo");

    expect(screen.getByTestId("first-run-github-enterprise-choose")).toBeInTheDocument();
    await user.click(screen.getByTestId("first-run-back"));
    expect(await screen.findByTestId("first-run-github-enterprise-host")).toBeInTheDocument();
  });

  it("returns to repository selection when Continue reuses a ready connection", async () => {
    const user = userEvent.setup();
    gheApp.ready = true;
    writeOnboardingGithubEnterprise("factory-1", true, "acme.ghe.com", "int-ghe");
    const hook = renderHook(() => useOnboardingSetupState("Payments", { simulateDiscovery: false }));
    const connected = new Set<IntegrationId>(["github"]);
    Object.defineProperty(hook.result.current, "connected", { get: () => connected });
    hook.result.current.selectVcsHost("github");

    renderSetup(hook.result.current, "/org-1/workspaces/PAY/setup?step=repo");

    await user.click(screen.getByTestId("first-run-back"));
    expect(await screen.findByTestId("first-run-github-enterprise-hostname")).toHaveValue("acme.ghe.com");
    await user.click(screen.getByTestId("first-run-github-enterprise-continue"));

    expect(await screen.findByTestId("first-run-github-enterprise-choose")).toBeInTheDocument();
    expect(gheApp.connect).not.toHaveBeenCalled();
  });

  it("creates a new App after a failed hostname change instead of reusing the old connection", async () => {
    const user = userEvent.setup();
    gheApp.ready = true;
    gheApp.connect.mockRejectedValueOnce(new Error("could not reach GitHub"));
    writeOnboardingGithubEnterprise("factory-1", true, "acme.ghe.com", "int-ghe");
    const hook = renderHook(() => useOnboardingSetupState("Payments", { simulateDiscovery: false }));
    const connected = new Set<IntegrationId>(["github"]);
    Object.defineProperty(hook.result.current, "connected", { get: () => connected });
    hook.result.current.selectVcsHost("github");

    renderSetup(hook.result.current, "/org-1/workspaces/PAY/setup?step=repo");

    await user.click(screen.getByTestId("first-run-back"));
    const hostname = await screen.findByTestId("first-run-github-enterprise-hostname");
    await user.clear(hostname);
    await user.type(hostname, "other.ghe.com");
    await user.click(screen.getByTestId("first-run-github-enterprise-continue"));
    await waitFor(() => expect(gheApp.connect).toHaveBeenCalledTimes(1));
    expect(await screen.findByRole("alert")).toBeInTheDocument();

    await user.click(screen.getByTestId("first-run-github-enterprise-continue"));
    await waitFor(() => expect(gheApp.connect).toHaveBeenCalledTimes(2));
    expect(gheApp.connect).toHaveBeenLastCalledWith("other.ghe.com", expect.stringContaining("step=repo"));
    expect(screen.queryByTestId("first-run-github-enterprise-choose")).not.toBeInTheDocument();
  });

  it("lists repositories from the GitHub Enterprise integration", () => {
    gheApp.ready = true;
    writeOnboardingGithubEnterprise("factory-1", true, "acme.ghe.com", "int-ghe");
    const hook = renderHook(() => useOnboardingSetupState("Payments", { simulateDiscovery: false }));
    const connected = new Set<IntegrationId>(["github"]);
    Object.defineProperty(hook.result.current, "connected", { get: () => connected });
    hook.result.current.selectVcsHost("github");

    renderSetup(hook.result.current, "/org-1/workspaces/PAY/setup?step=repo");

    expect(screen.getByTestId("first-run-github-enterprise-choose")).toBeInTheDocument();
    expect(screen.getByText("acme/api")).toBeInTheDocument();
  });

  it("keeps a pending GitHub App on the finish-setup screen", () => {
    gheApp.currentStepName = "createApp";
    writeOnboardingGithubEnterprise("factory-1", true, "acme.ghe.com", "int-ghe");
    const hook = renderHook(() => useOnboardingSetupState("Payments", { simulateDiscovery: false }));
    hook.result.current.selectVcsHost("github");

    render(
      withFirstRunQuery(
        <MemoryRouter initialEntries={["/org-1/workspaces/PAY/setup?step=ghe-host"]}>
          <FirstRunSetup model={pageModel(hook.result.current, { githubIntegrationId: "" })} />
        </MemoryRouter>,
        [FEATURE_GITHUB_ENTERPRISE],
      ),
    );

    expect(screen.queryByTestId("first-run-github-enterprise-choose")).not.toBeInTheDocument();
    expect(screen.queryByText("SuperPlane cannot see repositories for this GitHub App.")).not.toBeInTheDocument();
    expect(screen.getByTestId("first-run-github-enterprise-finish")).toBeInTheDocument();
  });

  it("resumes Enterprise from the saved integration host after the tab is closed", () => {
    gheApp.ready = true;
    const githubIntegrationId = githubOnboardingIntegrationId({
      selectionId: "int-github-com",
      vcsIntegrationId: "int-ghe",
    });
    const restored = resolvedOnboardingGithubEnterprise({
      factoryId: "factory-1",
      vcsIntegrationId: githubIntegrationId,
      hostFromIntegration: githubIntegrationId === "int-ghe" ? "acme.ghe.com" : "",
    });
    const hook = renderHook(() => useOnboardingSetupState("Payments", { simulateDiscovery: false }));
    hook.result.current.selectVcsHost("github");

    render(
      withFirstRunQuery(
        <MemoryRouter initialEntries={["/org-1/workspaces/PAY/setup?step=repo"]}>
          <FirstRunSetup
            model={pageModel(hook.result.current, {
              githubIntegrationId: restored.integrationId,
              githubHost: restored.host,
            })}
          />
        </MemoryRouter>,
        [FEATURE_GITHUB_ENTERPRISE],
      ),
    );

    expect(screen.getByTestId("first-run-github-enterprise-choose")).toBeInTheDocument();
    expect(screen.queryByTestId("first-run-github-organization-picker")).not.toBeInTheDocument();
  });
});
