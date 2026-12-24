import { useOnboardingModelTransition } from "./useOnboardingModelTransition";
import type { MeVcsProviderRepository } from "@/api-client";
import { linkedAccountConnectHref } from "@/lib/accountSettings";
import { startPublicGitHubAppCreate } from "@/lib/githubAppManifest";
import { useEffect, useState } from "react";
import { useLocation, useSearchParams } from "react-router";

import { useFactoriesLayout } from "../../layout/factoriesLayoutContext";
import type { FirstRunTicketSource } from "./first-run/firstRunTypes";
import {
  canAnalyzeTicketSource,
  issuesChoiceForTicketSource,
  resolveTicketSelection,
} from "./first-run/firstRunTicketSource";
import {
  type FirstRunHostChoice,
  type IntegrationId,
  type IssuesChoiceId,
  type WizardStepId,
} from "./onboardingFixtures";
import {
  FINAL_SCREENS,
  SCREEN_FOR_STEP,
  STEP_FOR_SCREEN,
  URL_ONLY_SCREENS,
  githubScreenState,
  screenWithVcsConnection,
  isInitialWorkspace,
  isStartingCreditScreen,
  type FirstRunScreen,
} from "./firstRunScreens";
import {
  connectGitHubEnterpriseAction,
  submitGitHubEnterpriseOwnerAction,
  useGitHubEnterpriseChoice,
} from "./useGitHubEnterpriseChoice";
import { useFirstRunGitHubEnterprise } from "./useFirstRunGitHubEnterprise";
import { isWizardStepId } from "./onboardingStatus";
import { chooseFirstRunVcsHost } from "./chooseFirstRunVcsHost";
import {
  onboardingAttemptParams,
  onboardingStepPath,
  setOnboardingCreditPurchase,
  type OnboardingCreditPurchase,
} from "./onboardingStepPath";
import { useOnboardingEntryPath } from "./useOnboardingEntryPath";
import {
  clearGitHubInstallStarted,
  githubAccessKeys,
  markGitHubInstallStarted,
  type GitHubInstallScope,
} from "./githubInstallReturn";
import { githubConnectReturnPath } from "./onboardingGitHubConnect";
import { continueFromRepositoryAction, saveSelectedRepository } from "./firstRunRepositoryActions";
import { useFirstRunBlockingAction, type FirstRunBlocking } from "./useFirstRunBlockingAction";
import { useFirstRunBitbucket } from "./useFirstRunBitbucket";
import {
  githubOnboardingMessage,
  navigateGitHubWindow,
  openGitHubWindow,
  useFirstRunGitHub,
  type GitHubConnectionState,
} from "./useFirstRunGitHub";
import type { useOnboardingPageModel } from "./useOnboardingPageModel";

export type OnboardingPageModel = ReturnType<typeof useOnboardingPageModel>;
export type { FirstRunScreen };

/** Null means no step was requested, so the flow resumes from saved progress. */
function initialFirstRunScreen(searchParams: URLSearchParams): FirstRunScreen | null {
  const requestedStep = searchParams.get("step");
  if (requestedStep === "billing") return "complete";
  if (requestedStep && URL_ONLY_SCREENS.has(requestedStep)) return requestedStep as FirstRunScreen;
  if (isWizardStepId(requestedStep)) return SCREEN_FOR_STEP[requestedStep];
  return null;
}

function urlStepFor(screen: FirstRunScreen): string {
  return URL_ONLY_SCREENS.has(screen) ? screen : (STEP_FOR_SCREEN[screen] ?? "vcs");
}

function resumeFirstRunScreen(args: {
  savedStep: WizardStepId;
  githubPending: boolean;
  githubReturned: boolean;
  installationAppReady: boolean;
  initialWorkspace: boolean;
}): FirstRunScreen {
  if (args.savedStep !== "vcs") return SCREEN_FOR_STEP[args.savedStep];
  if (args.initialWorkspace && !args.githubReturned) return "welcome";
  if (args.githubPending) return "connect";
  if (args.githubReturned || args.installationAppReady) return "choose";
  return "welcome";
}

function useFirstRunNavigation(
  model: OnboardingPageModel,
  connection: GitHubConnectionState,
  github: { ready: boolean; returned: boolean; enterpriseReady: boolean },
  githubEnterprise: boolean,
) {
  const entryPath = useOnboardingEntryPath();
  const [searchParams, setSearchParams] = useSearchParams(onboardingAttemptParams(entryPath));
  const { factory } = useFactoriesLayout();
  // Back from repository selection must not forward to it again.
  const [stayOnConnect, setStayOnConnect] = useState(false);
  const openedScreen =
    initialFirstRunScreen(searchParams) ??
    resumeFirstRunScreen({
      initialWorkspace: isInitialWorkspace(factory),
      savedStep: model.openSection,
      githubPending: connection.onboarding.isPending,
      githubReturned: github.returned,
      installationAppReady: connection.appConfigured && !connection.accountConnectionRequired,
    });

  const availableScreen = screenWithVcsConnection(
    openedScreen,
    model.setup.vcsHost,
    githubScreenState({
      githubEnterprise,
      pending: connection.onboarding.isPending,
      identity: Boolean(connection.identity),
      ready: github.ready,
      enterpriseReady: github.enterpriseReady,
      stayOnConnect,
      appConfigured: connection.appConfigured,
      accountConnectionRequired: connection.accountConnectionRequired,
    }),
    githubEnterprise,
  );

  const goToScreen = (next: FirstRunScreen, purchase?: OnboardingCreditPurchase) => {
    const updated = new URLSearchParams(searchParams);
    if (next !== "card" && next !== "credit-card") {
      for (const param of ["card_setup", "subscribed", "checkout_id", "plan", "credit"]) updated.delete(param);
    }
    setOnboardingCreditPurchase(updated, isStartingCreditScreen(next) ? purchase : undefined);
    updated.set("step", urlStepFor(next));
    setSearchParams(updated);
    const step = STEP_FOR_SCREEN[next];
    if (step) {
      model.setOpenSection(step);
    }
    if (next === "connect") setStayOnConnect(availableScreen === "choose");
  };

  useEffect(() => {
    if (openedScreen !== "connect") setStayOnConnect(false);
  }, [openedScreen]);

  // Final setup steps require a repository and a complete intake choice.
  let screen = availableScreen;
  const savedVcsRestoring =
    Boolean(factory?.onboarding?.vcsIntegrationId) && !model.setup.connected.has(model.setup.vcsHost ?? "github");
  const intakePending = intakeLookupPending(model) || savedVcsRestoring;
  const githubPending = connection.onboarding.isPending;
  if (FINAL_SCREENS.has(screen) && !model.setup.selectedRepo) screen = "host";
  if (FINAL_SCREENS.has(screen) && !intakePrerequisitesSatisfied(model)) screen = "tickets";
  if (model.defaultBranchRequired && (screen === "tickets" || FINAL_SCREENS.has(screen))) screen = "choose";
  useEffect(() => {
    if (githubPending && !initialFirstRunScreen(searchParams)) return;
    const step = urlStepFor(screen);
    if (searchParams.get("step") === step || (screen === "tickets" && intakePending)) return;
    const updated = new URLSearchParams(searchParams);
    updated.set("step", step);
    if (searchParams.get("step") === "billing") {
      updated.delete("subscribed");
      updated.delete("checkout_id");
      updated.delete("plan");
    }
    setSearchParams(updated, { replace: true });
  }, [screen, intakePending, githubPending, searchParams, setSearchParams]);
  return { screen, goToScreen };
}

function waitForBrowserPaint(): Promise<void> {
  return new Promise((resolve) => window.requestAnimationFrame(() => resolve()));
}

function ticketSelection(model: OnboardingPageModel) {
  return resolveTicketSelection({
    issuesChoice: model.setup.issuesChoice,
    vcsHost: model.setup.vcsHost,
    githubConnected: model.setup.connected.has("github"),
  });
}

function selectedIssuesChoice(model: OnboardingPageModel): IssuesChoiceId | null {
  const { ticketSource, issuesChoice } = ticketSelection(model);
  if (issuesChoice === "jira" && (model.jiraProjectsLoading || model.jiraProjectsError)) return null;
  if (
    !issuesChoice ||
    !canAnalyzeTicketSource({
      ticketSource,
      githubConnected: model.setup.connected.has("github"),
      jiraConnected: model.setup.connected.has("jira"),
      jiraProjectId: model.jiraProjectId,
      linearConnected: model.setup.connected.has("linear"),
      linearScope: model.linearScope,
    })
  ) {
    return null;
  }
  return issuesChoice;
}

function intakeLookupPending(model: OnboardingPageModel) {
  if (model.setup.issuesChoice === "jira") return model.jiraProjectsLoading;
  return false;
}

function intakePrerequisitesSatisfied(model: OnboardingPageModel) {
  if (!model.setup.issuesChoice) return false;
  if (model.setup.issuesChoice === "skip") return true;
  return selectedIssuesChoice(model) != null;
}

function continueFromTicketSource(args: {
  model: OnboardingPageModel;
  afterTickets: () => Promise<void>;
  blocking: FirstRunBlocking;
}) {
  return args.blocking.run("saving-ticket-source", async () => {
    const issuesChoice = selectedIssuesChoice(args.model);
    if (!issuesChoice) return;
    args.model.setup.setIssuesChoice(issuesChoice);
    args.model.setup.commitIssuesStep();
    if (!(await args.model.saveIssues(issuesChoice))) return;
    await args.afterTickets();
  });
}

type FirstRunCommandsArgs = {
  model: OnboardingPageModel;
  afterTickets: () => Promise<void>;
  afterAgent: () => Promise<void>;
  connection: GitHubConnectionState;
  navigation: ReturnType<typeof useFirstRunNavigation>;
  blocking: FirstRunBlocking;
  forgeConfigured: boolean;
  installScope: GitHubInstallScope;
  factoryId: string;
  githubEnterprise: boolean;
  setGitHubEnterprise: (enabled: boolean, host?: string, integrationId?: string) => void;
  setGitHubEnterpriseError: (message: string | undefined) => void;
  connectGitHubEnterpriseApp: (host: string, returnTo: string) => Promise<boolean>;
  submitGitHubEnterpriseOwner: (owner: string, returnTo: string) => Promise<boolean>;
  resumeGitHubEnterpriseApp: (returnTo: string) => Promise<boolean>;
  currentHost?: string;
  integrationId?: string;
  githubEnterpriseReady?: boolean;
  setShowGitHubEnterpriseHost: (show: boolean) => void;
};

function useFirstRunCommands(args: FirstRunCommandsArgs) {
  const { model, connection, navigation, blocking, forgeConfigured, installScope } = args;
  const location = useLocation();
  const saveRepository = () =>
    saveSelectedRepository({ model, connection, forgeConfigured, githubEnterprise: args.githubEnterprise });
  const continueFromRepository = continueFromRepositoryAction({
    model,
    blocking,
    navigation,
    saveRepository,
  });
  const chooseVcsHost = (host: FirstRunHostChoice) =>
    chooseFirstRunVcsHost({
      host,
      githubEnterprise: args.githubEnterprise,
      setup: model.setup,
      setGitHubEnterprise: args.setGitHubEnterprise,
      goToScreen: navigation.goToScreen,
    });
  const resumeGitHubEnterpriseSetup = () =>
    args.blocking.run("opening-github", async () => {
      args.setGitHubEnterpriseError(undefined);
      const returnTo = onboardingStepPath(location.pathname + location.search, "repo");
      await args.resumeGitHubEnterpriseApp(returnTo).catch((error: unknown) => {
        args.setGitHubEnterpriseError(
          githubOnboardingMessage(error, "SuperPlane could not load GitHub setup. Try again."),
        );
      });
    });
  const connectGitHubEnterprise = connectGitHubEnterpriseAction({
    blocking,
    locationPath: `${location.pathname}${location.search}`,
    currentHost: args.currentHost,
    integrationId: args.integrationId,
    ready: args.githubEnterpriseReady,
    setGitHubEnterprise: args.setGitHubEnterprise,
    setGitHubEnterpriseError: args.setGitHubEnterpriseError,
    setShowHost: args.setShowGitHubEnterpriseHost,
    goToChoose: () => navigation.goToScreen("choose"),
    connectGitHubEnterpriseApp: args.connectGitHubEnterpriseApp,
  });
  const connectGitHubEnterpriseOrganization = submitGitHubEnterpriseOwnerAction({
    blocking,
    locationPath: `${location.pathname}${location.search}`,
    setGitHubEnterpriseError: args.setGitHubEnterpriseError,
    submitGitHubEnterpriseOwner: args.submitGitHubEnterpriseOwner,
  });
  const connectBitbucket = () => {
    void model.requestConnect("bitbucket");
  };
  const continueFromTickets = () => continueFromTicketSource({ model, afterTickets: args.afterTickets, blocking });
  const connectGitHub = () =>
    blocking.runUntilNavigation("opening-github", async () => {
      const returnPath = githubConnectReturnPath(onboardingStepPath(`${location.pathname}${location.search}`, "repo"));
      window.location.assign(linkedAccountConnectHref("github", returnPath));
      return true;
    });
  const createGitHubApp = () =>
    blocking.runUntilNavigation("opening-github", async () => {
      return startPublicGitHubAppCreate(onboardingStepPath(`${location.pathname}${location.search}`, "vcs"));
    });
  const selectGitHubIdentity = (userId: string) =>
    blocking.run("switching-github-account", async () => {
      await connection.onboarding.selectIdentity.mutateAsync(userId);
      model.setup.clearRepository();
    });
  const grantGitHubAccess = () =>
    blocking.run("opening-github", async () => {
      markGitHubInstallStarted(installScope, githubAccessKeys(connection.onboarding.data) ?? []);
      const popup = openGitHubWindow();
      try {
        const url = await connection.onboarding.startInstallation.mutateAsync();
        navigateGitHubWindow(popup, url);
      } catch (error) {
        clearGitHubInstallStarted(installScope);
        popup?.close();
        throw error;
      }
    });
  const connectGitHubIssues = () =>
    blocking.runUntilNavigation("opening-github", async () => {
      model.setup.setIssuesChoice("vcs");
      if (!(await model.saveIssues("vcs"))) return false;
      await waitForBrowserPaint();
      return model.requestConnect("github");
    });
  const connectIssueTracker = (source: "jira" | "linear") =>
    blocking.runUntilNavigation(source === "jira" ? "connecting-jira" : "connecting-linear", async () => {
      model.setup.setIssuesChoice(source);
      if (!(await model.saveIssues(source))) return false;
      await waitForBrowserPaint();
      return model.requestConnect(source);
    });
  const continueFromAgent = () =>
    blocking.run("finishing-setup", async () => {
      await args.afterAgent();
    });
  const selectTicketSource = (source: FirstRunTicketSource) => {
    const issuesChoice = issuesChoiceForTicketSource(source);
    if (issuesChoice) model.setup.setIssuesChoice(issuesChoice);
  };
  return {
    chooseVcsHost,
    connectBitbucket,
    connectGitHubEnterprise,
    connectGitHubEnterpriseOrganization,
    resumeGitHubEnterpriseSetup,
    connectGitHub,
    connectGitHubIssues,
    createGitHubApp,
    connectJira: () => connectIssueTracker("jira"),
    connectLinear: () => connectIssueTracker("linear"),
    continueFromRepository,
    continueFromTickets,
    continueFromAgent,
    grantGitHubAccess,
    selectGitHubIdentity,
    selectTicketSource,
  };
}

export function useFirstRunSetupFlow(model: OnboardingPageModel) {
  const { organizationId, factoryId, routeSegment, factory } = useFactoriesLayout();
  const { pathname } = useLocation();
  const enterprise = useGitHubEnterpriseChoice(factoryId, model.githubIntegrationId, model.githubHost);
  const {
    githubEnterprise,
    githubEnterpriseHost,
    githubEnterpriseError,
    githubEnterpriseIntegrationId,
    showGitHubEnterpriseHost,
    setShowGitHubEnterpriseHost,
  } = enterprise;
  const setupFinished = model.provisionedDestination != null;
  const blocking = useFirstRunBlockingAction();
  const githubEnterpriseApp = useFirstRunGitHubEnterprise({
    organizationId,
    factoryId,
    factoryKey: routeSegment,
    integrationId: githubEnterpriseIntegrationId,
    host: githubEnterpriseHost,
    onCreated: model.bindGitHubEnterpriseIntegration,
  });
  const { connection, githubReady, githubReturned, installScope, checkingGitHub } = useFirstRunGitHub({
    organizationId: githubEnterprise ? "" : organizationId,
    factoryId,
    setupFinished,
    connectedBefore: Boolean(model.setup.selectedRepo),
  });
  const bitbucketConnect = useFirstRunBitbucket({ organizationId, setupFinished, blocking });
  const navigation = useFirstRunNavigation(
    model,
    connection,
    {
      ready: githubReady,
      returned: githubReturned,
      enterpriseReady: githubEnterpriseApp.ready,
    },
    githubEnterprise,
  );
  const modelTransition = useOnboardingModelTransition(
    model,
    navigation,
    organizationId,
    isInitialWorkspace(factory) || pathname === "/onboarding",
  );
  const commands = useFirstRunCommands({
    model,
    afterTickets: modelTransition.afterTickets,
    afterAgent: modelTransition.afterAgent,
    connection,
    navigation,
    blocking,
    forgeConfigured: bitbucketConnect.configured,
    installScope,
    factoryId,
    githubEnterprise,
    setGitHubEnterprise: enterprise.setGitHubEnterprise,
    setGitHubEnterpriseError: enterprise.setGitHubEnterpriseError,
    connectGitHubEnterpriseApp: githubEnterpriseApp.connect,
    submitGitHubEnterpriseOwner: githubEnterpriseApp.submitOwner,
    resumeGitHubEnterpriseApp: githubEnterpriseApp.resume,
    currentHost: githubEnterpriseHost,
    integrationId: githubEnterpriseIntegrationId,
    githubEnterpriseReady: githubEnterpriseApp.ready,
    setShowGitHubEnterpriseHost,
  });
  const [bitbucketSwitchFailed, setBitbucketSwitchFailed] = useState(false);
  const selectBitbucketIdentity = (providerUserId: string) =>
    blocking.run("switching-bitbucket-account", async () => {
      setBitbucketSwitchFailed(false);
      try {
        await bitbucketConnect.selectIdentity(providerUserId);
        model.setup.clearRepository();
      } catch {
        setBitbucketSwitchFailed(true);
      }
    });
  return {
    ...navigation,
    ...commands,
    ...modelTransition,
    finishSetup: () => blocking.run("finishing-setup", modelTransition.continueAfterModelAccess),
    selectBitbucketIdentity,
    vcsHost: model.setup.vcsHost,
    githubEnterprise,
    githubEnterpriseHost,
    githubEnterpriseError,
    githubEnterpriseIntegrationId,
    githubEnterpriseReady: githubEnterpriseApp.ready,
    githubEnterpriseCurrentStepName: githubEnterpriseApp.currentStepName,
    showGitHubEnterpriseHost,
    returnToGitHubEnterpriseHost: () => setShowGitHubEnterpriseHost(true),
    bitbucketForgeConfigured: bitbucketConnect.configured,
    bitbucketOnboardingPending: bitbucketConnect.pending,
    bitbucketRepositories: bitbucketConnect.repositories,
    bitbucketInstalledWorkspaces: bitbucketConnect.installedWorkspaces,
    bitbucketInstallationAttemptActive: bitbucketConnect.installationAttemptActive,
    bitbucketInstallationAttemptTimedOut: bitbucketConnect.installationAttemptTimedOut,
    bitbucketIdentityLinked: bitbucketConnect.identityLinked,
    bitbucketLogin: bitbucketConnect.login,
    bitbucketProviderUserId: bitbucketConnect.providerUserId,
    bitbucketIdentities: bitbucketConnect.identities,
    bitbucketLoadError: bitbucketConnect.loadError,
    bitbucketSwitchFailed,
    bitbucketLookupFailed: bitbucketConnect.lookupFailed,
    bitbucketLookupRetrying: bitbucketConnect.lookupRetrying,
    retryBitbucketLookup: bitbucketConnect.retryLookup,
    bitbucketConnectHref: bitbucketConnect.connectHref,
    bitbucketInstallUrl: bitbucketConnect.installUrl,
    copyBitbucketInstallLink: bitbucketConnect.copyInstallLink,
    grantBitbucketAccess: bitbucketConnect.grantAccess,
    skipAgentScreen: modelTransition.skipAgentScreen,
    credentialChoice: model.agentCredentialChoice,
    selectCredentialChoice: model.setAgentCredentialChoice,
    ticketSource: ticketSelection(model).ticketSource,
    ...firstRunGitHubProperties(connection, checkingGitHub),
    blockingAction: blocking.action,
    busy: blocking.busy || model.saving || modelTransition.pending,
  };
}

export type FirstRunSetupFlow = ReturnType<typeof useFirstRunSetupFlow>;
export type { IntegrationId };

function firstRunGitHubProperties(connection: GitHubConnectionState, checkingGitHub: boolean) {
  return {
    repositories: connection.repositories.map((repository) => repository.fullName).filter(Boolean) as string[],
    repositoryCatalog: connection.repositories as MeVcsProviderRepository[],
    repositoriesLoading: connection.onboarding.isPending,
    githubLogin: connection.identity?.login ?? "",
    githubUserId: connection.identity?.userId ?? "",
    githubIdentities: connection.identities,
    pendingOrganizations: connection.pendingOrganizations,
    synchronizing: connection.synchronizing || checkingGitHub,
    appConfigured: connection.appConfigured,
    accountConnectionRequired: connection.accountConnectionRequired,
    connectError: connection.onboarding.error
      ? githubOnboardingMessage(connection.onboarding.error, "SuperPlane could not load GitHub access")
      : undefined,
  };
}
