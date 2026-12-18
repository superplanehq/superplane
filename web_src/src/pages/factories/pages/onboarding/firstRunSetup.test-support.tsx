import { renderHook } from "@testing-library/react";
import { vi } from "bun:test";
import { EMPTY_LINEAR_INTAKE_SCOPE } from "../linearIntakeScope";

import { useOnboardingSetupState, type OnboardingSetupApi } from "./useOnboardingSetupState";
import type { useOnboardingPageModel } from "./useOnboardingPageModel";

type OnboardingPageModel = ReturnType<typeof useOnboardingPageModel>;

export function setupState(): OnboardingSetupApi {
  const { result } = renderHook(() =>
    useOnboardingSetupState("Payments Service", {
      simulateDiscovery: false,
      connected: new Set(["github"]),
      initial: { vcsHost: "github", issuesChoice: "vcs", selectedRepo: "acme/api" },
    }),
  );
  return result.current;
}

export function pageModel(overrides: Partial<OnboardingPageModel> = {}): OnboardingPageModel {
  return {
    setup: setupState(),
    hostedAgentReady: false,
    hostedModelsAvailable: false,
    modelAccess: {
      showConnectAgent: Boolean(overrides.agentProviders?.length),
      ready: true,
      error: null,
      verify: async () => ({ showConnectAgent: Boolean(overrides.agentProviders?.length) }),
    },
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
