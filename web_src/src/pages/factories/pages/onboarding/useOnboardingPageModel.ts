import { useClaudeSubscriptionEnabled } from "@/hooks/useClaudeSubscriptionEnabled";
import type { FactoriesFactory } from "@/api-client";
import { usePermissions } from "@/contexts/usePermissions";
import {
  fetchFactoryAutomations,
  useCreateFactoryLine,
  useSelectFactoryVcsProviderRepository,
  useUpdateFactory,
} from "@/hooks/useFactoryData";
import {
  fetchFactoryIntakes,
  useCreateFactoryIntake,
  useDeleteFactoryIntake,
  useUpdateFactoryIntake,
} from "@/hooks/useFactoryIntakeData";
import { resolveRepositoryDefaultBranch, useConnectedIntegrations } from "@/hooks/useIntegrations";
import { useUpdateOrganization } from "@/hooks/useOrganizationData";
import { githubHostFromIntegration } from "@/lib/githubHost";
import { useBYOKAccess } from "@/hooks/useBYOKAccess";
import type { IntegrationSelections } from "@/pages/home/InstallIntegrationsSection";
import { useIntegrationConnectDialog } from "@/pages/home/useIntegrationConnectDialog";
import { useInstallFactory } from "@/pages/home/useInstallFactory";
import { useEffect, useMemo, useState } from "react";
import { useSearchParams } from "react-router";

import { factorySetupPath } from "../../lib/factoryPagePaths";
import {
  runSave,
  saveBitbucketForgeRepository,
  saveBitbucketRepository,
  saveCatalogRepository,
  useDefaultBranchGate,
  type OnboardingRepositorySelection,
} from "./selectOnboardingRepository";
import {
  isHostedAgentReady,
  subscriptionProviderForChoice,
  type OnboardingAgentCredentialChoice,
  type OnboardingAgentPlan,
} from "./onboardingAgentReadiness";
import { useOnboardingConnectionDialogs } from "./useOnboardingConnectionDialogs";
import { useOnboardingIntegrationSelections } from "./useOnboardingIntegrationSelections";
import type { IntegrationId, IssuesChoiceId, WizardStepId } from "./onboardingFixtures";
import { useOnboardingModelSource } from "./onboardingModelSource";
import { useOnboardingAgentPageState } from "./useOnboardingAgentPageState";
import type { OnboardingWorkspaceResolution } from "./onboardingWorkspaceResolutionContext";
import { onboardingStepPath } from "./onboardingStepPath";
import type { UpdateOnboarding } from "./onboardingProvision";
import {
  githubEnterpriseOnboardingActions,
  readOnboardingGithubEnterprise,
  vcsOnboardingIntegrationIds,
} from "./onboardingGithubEnterprise";
import {
  apiIssuesSource,
  initialWizardStep,
  isWizardStepId,
  localIssuesSource,
  ONBOARDING_CONNECTION_NAMES,
  ONBOARDING_MANUAL_CONNECTION_NAMES,
  onboardingVcsHost,
} from "./onboardingStatus";
import { saveWithFreeWorkspaceName } from "./uniqueFactoryName";
import { useFactoryOnboarding } from "./useFactoryOnboarding";
import { useFinishOnboarding, type OnboardingDestination } from "./useFinishOnboarding";
import { useFinishSetupAction } from "./useFinishSetupAction";
import type { useOnboardingAgentContext } from "./useOnboardingAgentPlan";
import { useOnboardingJiraBinding } from "./useOnboardingJiraBinding";
import { useOnboardingLinearBinding } from "./useOnboardingLinearBinding";
import {
  useOnboardingSetupState,
  type InitialOnboardingSetupState,
  type OnboardingSetupApi,
} from "./useOnboardingSetupState";

/**
 * Setup only needs the keys that make an agent run. The Anthropic admin key
 * serves usage and cost reports, so users add it later in organization settings.
 */
const ONBOARDING_HIDDEN_CONFIGURATION_FIELDS: Record<string, string[]> = {
  claude: ["adminKey"],
};

function initialSetupState(onboarding: FactoriesFactory["onboarding"]): InitialOnboardingSetupState {
  const appRepository = onboarding?.appRepository || null;
  return {
    vcsHost: onboardingVcsHost(onboarding),
    selectedRepo: appRepository,
    issuesRepo: onboarding?.backlogRepository || appRepository,
    issuesChoice: localIssuesSource(onboarding?.issuesSource),
  };
}

function useRestoreIntegrationReadiness(setup: OnboardingSetupApi, selections: IntegrationSelections) {
  const { vcsHost, selectVcsHost, setAgent } = setup;
  // A ready GitHub connection must not replace a Bitbucket host the user chose.
  useEffect(() => {
    if (selections.github?.ready && vcsHost === null) selectVcsHost("github");
  }, [selections.github?.ready, selectVcsHost, vcsHost]);
  useEffect(() => {
    if (!selections.claude?.ready) return;
    setAgent("claude-code");
  }, [selections.claude?.ready, setAgent]);
}

function useSectionSaves(args: {
  setup: OnboardingSetupApi;
  selections: IntegrationSelections;
  setSaving: (saving: boolean) => void;
  factoryName: string;
  takenNames: string[];
  updateFactory: (input: { name: string }) => Promise<unknown>;
  updateOnboarding: UpdateOnboarding;
  agentPlan: OnboardingAgentPlan | undefined;
}) {
  const saveName = () => {
    const workspaceName = args.setup.workspaceName.trim();
    if (!workspaceName) return Promise.resolve(false);
    if (workspaceName === args.factoryName) return Promise.resolve(true);
    return runSave(args.setSaving, () =>
      saveWithFreeWorkspaceName({
        name: workspaceName,
        takenNames: args.takenNames,
        save: (name) => args.updateFactory({ name }),
      }),
    );
  };
  // The caller passes the source, because a selection made in the same render
  // is not readable from the setup state yet.
  const saveIssues = (source: IssuesChoiceId) => {
    const backlogRepository = args.setup.issuesRepo ?? args.setup.selectedRepo;
    return runSave(args.setSaving, () =>
      args.updateOnboarding({
        ...(backlogRepository ? { backlogRepository } : {}),
        issuesSource: apiIssuesSource(source),
      }),
    );
  };
  const saveAgent = () => {
    const plan = args.agentPlan;
    if (!plan) return Promise.resolve(false);
    const integration = plan.integrationName ? args.selections[plan.integrationName] : undefined;
    if (plan.credentialsSource === "integration" && (!integration?.id || !integration.ready)) {
      return Promise.resolve(false);
    }
    return runSave(args.setSaving, () =>
      args.updateOnboarding({
        agentHarness: plan.harness,
        codexSubscription: plan.credentialsSource === "subscription",
        agentIntegrationId: plan.credentialsSource === "integration" ? integration?.id : "",
      }),
    );
  };
  return { saveName, saveIssues, saveAgent };
}

/** Names held by the other workspaces of the organization. */
function otherWorkspaceNames(factories: FactoriesFactory[], factoryId: string): string[] {
  return factories
    .filter((factory) => factory.id !== factoryId)
    .map((factory) => factory.name ?? "")
    .filter(Boolean);
}

function canConfigureWorkspace(canAct: (resource: string, action: string) => boolean): boolean {
  return (
    canAct("factories", "update") &&
    canAct("integrations", "create") &&
    canAct("canvases", "create") &&
    canAct("canvases", "update")
  );
}

/** The mutation hooks the page model saves and provisions through. */
function useOnboardingMutations(organizationId: string, factoryId: string) {
  return {
    updateFactory: useUpdateFactory(organizationId, factoryId),
    selectGitHubRepository: useSelectFactoryVcsProviderRepository(organizationId, factoryId, "github"),
    selectBitbucketForgeRepository: useSelectFactoryVcsProviderRepository(organizationId, factoryId, "bitbucket"),
    updateOnboarding: useFactoryOnboarding(organizationId, factoryId),
    updateOrganization: useUpdateOrganization(organizationId),
    createLine: useCreateFactoryLine(organizationId, factoryId),
    createIntake: useCreateFactoryIntake(organizationId, factoryId),
    updateIntake: useUpdateFactoryIntake(organizationId, factoryId),
    deleteIntake: useDeleteFactoryIntake(organizationId, factoryId),
    installer: useInstallFactory({ organizationId }),
  };
}

type OnboardingGithubSavesAndFinishArgs = {
  organizationId: string;
  factoryId: string;
  factoryKey: string;
  factory: FactoriesFactory | null;
  factories: FactoriesFactory[];
  onboardingEntryPath?: string | null;
  reresolveWorkspace: OnboardingWorkspaceResolution | null;
  setup: OnboardingSetupApi;
  integrations: ReturnType<typeof useOnboardingIntegrationSelections>;
  connect: ReturnType<typeof useIntegrationConnectDialog>;
  searchParams: URLSearchParams;
  openSection: WizardStepId;
  setOpenSection: (section: WizardStepId) => void;
  mutations: ReturnType<typeof useOnboardingMutations>;
  setSaving: (saving: boolean) => void;
  setProvisionedDestination: (destination: OnboardingDestination | null) => void;
  onMissingDefaultBranch?: () => void;
  agent: ReturnType<typeof useOnboardingAgentContext>;
};

function useOnboardingGithubSavesAndFinish(args: OnboardingGithubSavesAndFinishArgs) {
  const { updateFactory, updateOnboarding, updateOrganization, createLine, createIntake, deleteIntake, installer } =
    args.mutations;
  const { githubIntegrationId, bitbucketIntegrationId, branchIntegrationId } = vcsOnboardingIntegrationIds({
    githubSelectionId: args.integrations.selections.github?.id,
    bitbucketReady: args.integrations.selections.bitbucket?.ready,
    bitbucketId: args.integrations.selections.bitbucket?.id,
    githubId: args.integrations.selections.github?.id,
    vcsHost: args.setup.vcsHost,
    vcsProvider: args.factory?.onboarding?.vcsProvider,
    vcsIntegrationId: args.factory?.onboarding?.vcsIntegrationId,
    rememberedIntegrationId: readOnboardingGithubEnterprise(args.factoryId).integrationId,
  });
  const jira = useOnboardingJiraBinding(args.organizationId, args.factoryId, args.integrations.selections.jira);
  const linear = useOnboardingLinearBinding(args.organizationId, args.factoryId, args.integrations.selections.linear);
  const takenNames = useMemo(
    () => otherWorkspaceNames(args.factories, args.factoryId),
    [args.factories, args.factoryId],
  );
  const saves = useSectionSaves({
    setup: args.setup,
    selections: args.integrations.selections,
    setSaving: args.setSaving,
    factoryName: args.factory?.name ?? "",
    takenNames,
    updateFactory: updateFactory.mutateAsync,
    updateOnboarding: updateOnboarding.mutateAsync,
    agentPlan: args.agent.plan,
  });
  const githubOwner = args.setup.selectedRepo?.split("/")[0];
  const finish = useFinishOnboarding({
    ...args,
    selections: args.integrations.selections,
    setSaving: args.setSaving,
    takenNames,
    updateFactory: updateFactory.mutateAsync,
    updateOnboarding: updateOnboarding.mutateAsync,
    installFactory: installer.installFactory,
    createLine: createLine.mutateAsync,
    listIntakes: () => fetchFactoryIntakes(args.organizationId, args.factoryId),
    createIntake: createIntake.mutateAsync,
    updateIntake: args.mutations.updateIntake.mutateAsync,
    deleteIntake: deleteIntake.mutateAsync,
    listApps: () => fetchFactoryAutomations(args.organizationId, args.factoryId),
    resolveDefaultBranch: (repository: string) =>
      resolveRepositoryDefaultBranch(args.organizationId, branchIntegrationId, repository),
    remainingCreditCents: args.agent.remainingCreditCents,
    hostedModelsLoading: args.agent.hostedModelsLoading,
    plan: args.agent.plan,
    githubOwner,
    jiraProjectId: jira.jiraProjectId,
    jiraCompletion: jira.jiraCompletion,
    linearScope: linear.linearScope,
    onMissingDefaultBranch: args.onMissingDefaultBranch,
    updateOrganization: async (identity) => {
      const response = await updateOrganization.mutateAsync(identity);
      return response.data?.organization?.metadata?.slug;
    },
    onProvisioned: args.setProvisionedDestination,
  });
  const finishSetup = useFinishSetupAction({ ...args, finish });
  const repositorySelection: OnboardingRepositorySelection = {
    organizationId: args.organizationId,
    setSaving: args.setSaving,
    selectGitHubRepository: (repositoryId) => args.mutations.selectGitHubRepository.mutateAsync(repositoryId),
    selectBitbucketForgeRepository: (input) => args.mutations.selectBitbucketForgeRepository.mutateAsync(input),
    updateOnboarding: (input) => updateOnboarding.mutateAsync(input),
    bitbucketIntegrationId,
    rememberPreferredInstance: args.connect.rememberPreferredInstance,
    refetchConnections: () => args.connect.refetchConnections(),
    setSelections: args.integrations.setSelections,
    selectVcsHost: args.setup.selectVcsHost,
    selectRepo: args.setup.selectRepo,
  };
  const selectCatalogRepository = (repository: { repositoryId?: string; fullName?: string }) =>
    saveCatalogRepository(repositorySelection, repository);
  // The backend reads the provider from the integration, so the workspace
  // becomes a Bitbucket workspace when this save completes.
  const selectBitbucketForgeRepository = (fullName: string) =>
    saveBitbucketForgeRepository(repositorySelection, fullName);
  const selectBitbucketRepository = (fullName: string) => saveBitbucketRepository(repositorySelection, fullName);

  return {
    githubIntegrationId,
    bitbucketIntegrationId,
    branchIntegrationId,
    saves,
    githubOwner,
    finishSetup,
    selectCatalogRepository,
    selectBitbucketForgeRepository,
    selectBitbucketRepository,
    ...githubEnterpriseOnboardingActions({
      organizationId: args.organizationId,
      factoryId: args.factoryId,
      githubIntegrationId,
      setSaving: args.setSaving,
      updateOnboarding: updateOnboarding.mutateAsync,
      rememberPreferredInstance: args.connect.rememberPreferredInstance,
      refetchConnections: args.connect.refetchConnections,
      setSelections: args.integrations.setSelections,
      selectVcsHost: args.setup.selectVcsHost,
      selectRepo: args.setup.selectRepo,
      runSave,
    }),
    jira,
    linear,
    installer,
    createIntake,
  };
}

function onboardingSetupOptions(
  factoryId: string,
  onboarding: FactoriesFactory["onboarding"],
  connected: Set<IntegrationId>,
  remainingCreditCents: number,
) {
  return {
    connected,
    remainingCreditCents,
    simulateDiscovery: false,
    initial: initialSetupState(onboarding),
    persistVcsHostKey: factoryId,
    persistRepoKey: factoryId,
    persistInitialImportKey: factoryId,
  };
}

function wiredVcsFields(
  wired: ReturnType<typeof useOnboardingGithubSavesAndFinish>,
  connectedIntegrations: Array<{
    metadata?: { id?: string | null; integrationName?: string | null };
    spec?: { configuration?: Record<string, unknown> | null };
    status?: { properties?: { name?: string | null; value?: string | null }[] | null };
  }>,
) {
  const githubIntegrationId = wired.githubIntegrationId;
  const githubHost = githubHostFromIntegration(
    connectedIntegrations.find((item) => item.metadata?.id === githubIntegrationId),
  );
  return {
    selectCatalogRepository: wired.selectCatalogRepository,
    selectBitbucketRepository: wired.selectBitbucketRepository,
    selectBitbucketForgeRepository: wired.selectBitbucketForgeRepository,
    selectGitHubEnterpriseRepository: wired.selectGitHubEnterpriseRepository,
    bindGitHubEnterpriseIntegration: wired.bindGitHubEnterpriseIntegration,
    githubIntegrationId,
    githubHost,
    bitbucketIntegrationId: wired.bitbucketIntegrationId,
    branchIntegrationId: wired.branchIntegrationId,
  };
}

function useTrimmedIntegrationNames(organizationId: string) {
  const { data: connectedIntegrations = [] } = useConnectedIntegrations(organizationId, {
    enabled: Boolean(organizationId),
  });
  const existingIntegrationNames = useMemo(
    () =>
      new Set(
        connectedIntegrations
          .map((item) => item.metadata?.name?.trim())
          .filter((name): name is string => Boolean(name)),
      ),
    [connectedIntegrations],
  );
  return { connectedIntegrations, existingIntegrationNames };
}

function useOnboardingCredentialChoice(
  organizationId: string,
  factoryId: string,
  onboarding: FactoriesFactory["onboarding"],
  noHostedDefault: boolean,
) {
  const claudeEnabled = useClaudeSubscriptionEnabled(organizationId);
  const claudeOffered = noHostedDefault && claudeEnabled;
  const [saved, setAgentCredentialChoice] = useOnboardingModelSource(factoryId);
  const choice = saved ?? savedSubscriptionChoice(onboarding);
  const offered = choice === "claude-subscription" ? claudeOffered : noHostedDefault;
  const agentCredentialChoice = subscriptionProviderForChoice(choice) && !offered ? null : choice;
  return { agentCredentialChoice, setAgentCredentialChoice, claudeOffered };
}

export function useOnboardingPageModel(args: {
  organizationId: string;
  factoryId: string;
  factoryKey: string;
  factory: FactoriesFactory | null;
  factories: FactoriesFactory[];
  onboardingEntryPath?: string | null;
  reresolveWorkspace?: OnboardingWorkspaceResolution | null;
}) {
  const { canAct } = usePermissions();
  const bringYourOwnKey = useBYOKAccess(args.organizationId);
  const customProvider = bringYourOwnKey.customProviderAllowed;
  const onboarding = args.factory?.onboarding;
  const { agentCredentialChoice, setAgentCredentialChoice, claudeOffered } = useOnboardingCredentialChoice(
    args.organizationId,
    args.factoryId,
    onboarding,
    bringYourOwnKey.noHostedDefault,
  );
  const integrations = useOnboardingIntegrationSelections(args.organizationId, onboarding);
  const { connectedIntegrations, existingIntegrationNames } = useTrimmedIntegrationNames(args.organizationId);
  const { agent, subscriptionReady, claudeSubscriptionReady, selectModel, onSelectionsChange } =
    useOnboardingAgentPageState({
      organizationId: args.organizationId,
      factoryId: args.factoryId,
      connected: integrations.connected,
      customProvider,
      agentCredentialChoice,
      subscriptionOffered: bringYourOwnKey.noHostedDefault,
      claudeOffered,
      setSelections: integrations.setSelections,
      connectedIntegrations,
      agentIntegrationId: onboarding?.agentIntegrationId,
    });
  const setup = useOnboardingSetupState(
    args.factory?.name ?? "",
    onboardingSetupOptions(args.factoryId, onboarding, integrations.connected, agent.remainingCreditCents),
  );
  useRestoreIntegrationReadiness(setup, integrations.selections);
  const [searchParams] = useSearchParams();
  const [openSection, setOpenSection] = useState<WizardStepId>(() => {
    const requestedStep = searchParams.get("step");
    return isWizardStepId(requestedStep) ? requestedStep : initialWizardStep(onboarding);
  });
  const onboardingPath = args.onboardingEntryPath ?? factorySetupPath(args.organizationId, args.factoryKey);
  const connect = useIntegrationConnectDialog({
    organizationId: args.organizationId,
    // Return to this step after the provider round trip.
    returnTo: onboardingStepPath(onboardingPath, openSection),
    integrationNames: [...ONBOARDING_CONNECTION_NAMES],
    selections: integrations.selections,
    onSelectionsChange,
    hiddenConfigurationFields: ONBOARDING_HIDDEN_CONFIGURATION_FIELDS,
    manualSelectionNames: ONBOARDING_MANUAL_CONNECTION_NAMES,
  });
  const [saving, setSaving] = useState(false);
  const [provisionedDestination, setProvisionedDestination] = useState<OnboardingDestination | null>(null);
  const mutations = useOnboardingMutations(args.organizationId, args.factoryId);
  const branchGate = useDefaultBranchGate(setSaving, mutations.updateOnboarding.mutateAsync);
  const wired = useOnboardingGithubSavesAndFinish({
    ...args,
    reresolveWorkspace: args.reresolveWorkspace ?? null,
    setup,
    integrations,
    connect,
    searchParams,
    openSection,
    setOpenSection,
    mutations,
    setSaving,
    setProvisionedDestination,
    onMissingDefaultBranch: branchGate.onMissingDefaultBranch,
    agent,
  });

  const dialogs = useOnboardingConnectionDialogs({
    ...args,
    bringYourOwnKey,
    claudeOffered,
    connect,
    integrations,
    connectedIntegrations,
    existingIntegrationNames,
  });

  return {
    setup,
    hostedAgentReady: isHostedAgentReady(agent.plan),
    hostedModelsAvailable: agent.hostedModelsAvailable,
    hostedModelsAvailableLoading: agent.hostedModelsAvailableLoading,
    bringYourOwnKey: bringYourOwnKey.allowed,
    bringYourOwnKeyLoading: !bringYourOwnKey.ready,
    customProvider,
    subscription: {
      offered: bringYourOwnKey.noHostedDefault,
      ready: subscriptionReady,
      connect: dialogs.connectSubscription,
      claude: claudeOffered
        ? { ready: claudeSubscriptionReady, connect: dialogs.connectClaudeSubscription }
        : undefined,
    },
    agentCredentialChoice,
    setAgentCredentialChoice,
    agentLoading: agent.hostedModelsLoading,
    agentProviderId: agent.plan?.providerId,
    agentModelPicker: agent.modelPicker ? { ...agent.modelPicker, onChange: selectModel } : undefined,
    openSection,
    setOpenSection,
    requestConnect: dialogs.requestConnect,
    ...wiredVcsFields(wired, connectedIntegrations),
    ...branchGate.model,
    integrationDialogs: dialogs.integrationDialogs,
    canConfigureWorkspace: canConfigureWorkspace(canAct),
    saving: saving || wired.installer.isInstalling || wired.createIntake.isPending,
    ...wired.saves,
    finish: wired.finishSetup,
    provisionedDestination,
    // Names the finished organization row on the GitHub stepper card.
    githubOwner: wired.githubOwner,
    ...wired.jira,
    ...wired.linear,
  };
}

function savedSubscriptionChoice(onboarding: FactoriesFactory["onboarding"]): OnboardingAgentCredentialChoice | null {
  if (!onboarding?.codexSubscription) return null;
  return onboarding.subscriptionProvider === "claude" ? "claude-subscription" : "subscription";
}
