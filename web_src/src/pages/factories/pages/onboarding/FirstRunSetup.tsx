import { Button } from "@/components/ui/button";
import { FirstRunHeading, FirstRunShell } from "./first-run/FirstRunShell";
import { useAccount } from "@/contexts/useAccount";
import { useAccountOrganizations } from "@/hooks/useAccountOrganizations";
import { submitSignOut } from "@/lib/signOut";
import { organizationMatchesRoute } from "@/lib/accountOrganizations";
import { posthog } from "@/posthog";
import { useEffect, useRef } from "react";
import { useLocation, useNavigate } from "react-router";

import { useFactoriesLayout } from "../../layout/factoriesLayoutContext";
import { FirstRunAgentScreen } from "./first-run/FirstRunAgentScreen";
import { FirstRunAnalysisHost } from "./first-run/FirstRunAnalysisHost";
import { FirstRunTicketsScreen } from "./first-run/FirstRunTicketsScreen";
import type { FirstRunChrome } from "./first-run/firstRunTypes";
import { FIRST_RUN_COPY } from "./first-run/firstRunCopy";
import { FirstRunVcsScreen } from "./first-run/FirstRunVcsScreen";
import { useStartingCreditDecision } from "./useStartingCreditDecision";
import { FirstRunStartingCreditHost } from "./FirstRunStartingCreditHost";
import { FirstRunWelcomeScreen } from "./first-run/FirstRunWelcomeScreen";
import type { FirstRunSphereProps } from "./first-run/FirstRunSpherePane";
import { sphereFor } from "./first-run/firstRunSphereFor";
import { ownerOfRepository, repositoriesInOrganization } from "./first-run/githubOrganizations";
import { FirstRunCardScreenHost } from "./FirstRunCardScreenHost";
import { afterOnboardingPath } from "./useFinishOnboarding";
import { useGitHubInstallationChecks } from "./useGitHubOnboarding";
import { isFirstRunVcsScreen, isInitialWorkspace } from "./firstRunScreens";
import {
  useFirstRunSetupFlow,
  type FirstRunScreen,
  type FirstRunSetupFlow,
  type OnboardingPageModel,
} from "./useFirstRunSetupFlow";

/** How many existing issues the first import takes. */
const INITIAL_IMPORT_LIMIT = 3;

const BACK_SCREEN: Partial<Record<FirstRunScreen, FirstRunScreen>> = {
  host: "welcome",
  "credit-card": "credit-packs",
  "credit-packs": "credits",
  credits: "tickets",
  connect: "host",
  "ghe-host": "host",
  choose: "connect",
  tickets: "choose",
  card: "tickets",
  complete: "tickets",
  agent: "tickets",
};

function stepProgress(flow: FirstRunSetupFlow, target: FirstRunScreen) {
  const steps: FirstRunScreen[] = ["welcome", "host", "choose", "tickets"];
  if (flow.hasStartingCreditStep) {
    if (!flow.skipAgentScreen) steps.push("agent");
    steps.push("credits");
    if (flow.hasCardStep) steps.push("card");
  } else {
    if (flow.hasCardStep) steps.push("card");
    if (!flow.skipAgentScreen) steps.push("agent");
  }
  const sharedSteps: Partial<Record<FirstRunScreen, FirstRunScreen>> = {
    connect: "host",
    "ghe-host": "host",
    "credit-packs": "credits",
    "credit-card": "card",
  };
  const index = steps.indexOf(sharedSteps[target] ?? target);
  return { stepCount: steps.length, stepIndex: index < 0 ? steps.length - 1 : index };
}

function firstNameOf(name: string | undefined): string | undefined {
  const first = name?.trim().split(/\s+/)[0];
  return first || undefined;
}

function modelSourceOffered(model: OnboardingPageModel): boolean {
  return model.agentProviders.length > 0 && model.hostedModelsAvailable;
}

function signOut() {
  posthog.reset();
  submitSignOut();
}

// The last action on the tickets step scans the backlog. When the card step
// or the model step follows, the button only continues.
function ticketsContinueLabel(flow: FirstRunSetupFlow, skipInitialImport: boolean, initialWorkspace: boolean) {
  const cardStepNext = !flow.cardStep.ready || flow.cardStep.required || flow.cardStep.requiresAdmin;
  if (cardStepNext || !flow.skipAgentScreen) return FIRST_RUN_COPY.tickets.continue;
  if (!initialWorkspace && skipInitialImport) return FIRST_RUN_COPY.finish.action;
  return FIRST_RUN_COPY.tickets.analyze;
}

function backActionFor(target: FirstRunScreen, flow: FirstRunSetupFlow): (() => void) | undefined {
  if (flow.hasStartingCreditStep && target === "card") return () => flow.goToScreen("credits");
  if (target === "credits" && !flow.skipAgentScreen) return () => flow.goToScreen("agent");
  const backScreen = BACK_SCREEN[target];
  // Bitbucket and GitHub Enterprise have no github.com connect screen.
  if (
    backScreen === "connect" &&
    (flow.vcsHost === "bitbucket" || flow.githubEnterprise || !flow.accountConnectionRequired)
  ) {
    return () => flow.goToScreen(flow.githubEnterprise ? "ghe-host" : "host");
  }
  return backScreen ? () => flow.goToScreen(backScreen) : undefined;
}

function watchesGitHubInstallation(flow: FirstRunSetupFlow, hasDestination: boolean): boolean {
  return flow.screen === "choose" && flow.vcsHost !== "bitbucket" && !flow.githubEnterprise && !hasDestination;
}

function TicketsScreenHost({
  organizationId,
  flow,
  model,
  chrome,
  sphere,
  initialWorkspace,
}: {
  organizationId: string;
  initialWorkspace: boolean;
  flow: FirstRunSetupFlow;
  model: OnboardingPageModel;
  chrome: FirstRunChrome;
  sphere?: FirstRunSphereProps;
}) {
  const connecting =
    flow.blockingAction === "opening-github" ||
    flow.blockingAction === "connecting-jira" ||
    flow.blockingAction === "connecting-linear";
  // The backlog repository stays in the organization of the app repository,
  // the same filter the Git host step applies.
  const organization = ownerOfRepository(model.setup.selectedRepo);
  const repositories = organization ? repositoriesInOrganization(flow.repositories, organization) : flow.repositories;
  return (
    <FirstRunTicketsScreen
      initialImportLimit={INITIAL_IMPORT_LIMIT}
      skipInitialImport={model.setup.skipInitialImport}
      // The first workspace always imports: that batch feeds the analysis.
      onSkipInitialImportChange={initialWorkspace ? undefined : model.setup.setSkipInitialImport}
      automaticIntake={model.setup.automaticIntake}
      onAutomaticIntakeChange={model.setup.setAutomaticIntake}
      githubAvailable={flow.vcsHost !== "bitbucket"}
      ticketSource={flow.ticketSource}
      // GitHub is only a default until the user picks it on the list.
      startOnSourceList={model.setup.issuesChoice == null}
      repository={model.setup.issuesRepo ?? model.setup.selectedRepo ?? undefined}
      repositories={repositories}
      onSelectRepository={model.setup.selectIssuesRepo}
      connecting={connecting}
      chrome={chrome}
      sphere={sphere}
      continueLabel={ticketsContinueLabel(flow, model.setup.skipInitialImport, initialWorkspace)}
      continuePending={false}
      saving={flow.busy}
      savingLabel={FIRST_RUN_COPY.tickets.saving}
      githubConnected={model.setup.connected.has("github")}
      onConnectGitHub={() => void flow.connectGitHubIssues()}
      jiraConnected={model.setup.connected.has("jira")}
      jiraProjects={model.jiraProjects}
      jiraProjectsLoading={model.jiraProjectsLoading}
      jiraProjectsError={model.jiraProjectsError}
      jiraProjectId={model.jiraProjectId}
      linearConnected={model.setup.connected.has("linear")}
      organizationId={organizationId}
      linearIntegrationId={model.linearIntegrationId}
      linearScope={model.linearScope}
      onSelectTicketSource={flow.selectTicketSource}
      onConnectJira={() => void flow.connectJira()}
      onSelectJiraProject={model.setJiraProjectId}
      onRetryJiraProjects={model.retryJiraProjects}
      onConnectLinear={() => void flow.connectLinear()}
      onChangeLinearScope={model.changeLinearScope}
      onAnalyzeTickets={() => void flow.continueFromTickets()}
    />
  );
}

/**
 * Workspace setup, on the first-run screens. Each answer is saved through the
 * setup model. The last screen provisions the workspace and opens it.
 */
export function FirstRunSetup({ model }: { model: OnboardingPageModel }) {
  const { account } = useAccount();
  const { organizationId, factoryId, factories, factory } = useFactoriesLayout();
  const navigate = useNavigate();
  const flow = useFirstRunSetupFlow(model);
  const { setup, provisionedDestination: destination } = model;
  useGitHubInstallationChecks(organizationId, watchesGitHubInstallation(flow, Boolean(destination)));
  const { data: accountOrganizations = [] } = useAccountOrganizations();
  const creditDecision = useStartingCreditDecision(factoryId, account?.id);

  // The placeholder workspace under setup is itself in `factories`, so
  // another workspace exists when any factory has a different id.
  const hasOtherWorkspace = factories.some((existing) => existing.id !== factoryId);
  // The organization switch is only for other organizations. Another
  // workspace in this organization uses the workspace switch.

  const chromeFor = (target: FirstRunScreen): FirstRunChrome => {
    return {
      displayName: firstNameOf(account?.name),
      email: account?.email,
      onLogOut: signOut,
      organizationSwitch: accountOrganizations.some(
        (organization) => !organizationMatchesRoute(organization, organizationId),
      )
        ? { currentOrganizationRouteId: organizationId }
        : undefined,
      workspaceSwitch: hasOtherWorkspace ? { organizationId, currentFactoryId: factoryId, factories } : undefined,
      ...stepProgress(flow, target),
      onBack: backActionFor(target, flow),
      busy: flow.busy,
    };
  };

  if (destination) {
    return (
      <FirstRunAnalysisHost
        organizationId={destination.organizationId}
        factoryId={factoryId}
        chrome={{
          ...chromeFor("complete"),
          onBack: undefined,
        }}
        selectedRepo={setup.selectedRepo}
        onGoToBoard={() => navigate(afterOnboardingPath(destination), { replace: true })}
      />
    );
  }

  if (creditDecision.show(flow.screen, isInitialWorkspace(factory), flow.cardStep)) {
    return (
      <main>
        <FirstRunStartingCreditHost
          organizationId={organizationId}
          flow={flow}
          onChoose={creditDecision.accept}
          resumeCard={flow.screen === "card" && creditDecision.resumeCard}
          chrome={chromeFor("credits")}
        />
      </main>
    );
  }

  if (flow.screen === "welcome") {
    return (
      <FirstRunWelcomeScreen
        firstName={firstNameOf(account?.name)}
        chrome={chromeFor("welcome")}
        sphere={sphereFor("welcome", setup.selectedRepo)}
        onGetStarted={() => flow.goToScreen("host")}
      />
    );
  }

  if (isFirstRunVcsScreen(flow.screen)) {
    return (
      <FirstRunVcsScreen
        screen={flow.screen}
        organizationId={organizationId}
        flow={flow}
        model={model}
        chrome={chromeFor(flow.screen)}
      />
    );
  }

  if (flow.screen === "card") {
    return (
      <FirstRunCardScreenHost
        organizationId={organizationId}
        flow={flow}
        chrome={chromeFor("card")}
        sphere={sphereFor("card", setup.selectedRepo, model.githubOwner)}
      />
    );
  }

  if (flow.screen === "complete") {
    return (
      <CompleteSetupScreen
        flow={flow}
        chrome={chromeFor("complete")}
        sphere={sphereFor("complete", setup.selectedRepo, model.githubOwner)}
      />
    );
  }

  if (flow.screen === "tickets") {
    return (
      <TicketsScreenHost
        organizationId={organizationId}
        initialWorkspace={isInitialWorkspace(factory)}
        flow={flow}
        model={model}
        chrome={chromeFor("tickets")}
        sphere={sphereFor("tickets", setup.selectedRepo, model.githubOwner)}
      />
    );
  }

  return (
    <AgentScreenHost
      organizationId={organizationId}
      flow={flow}
      model={model}
      chrome={chromeFor("agent")}
      sphere={sphereFor("agent", setup.selectedRepo, model.githubOwner)}
    />
  );
}

function AgentAccessScreen({ access, chrome }: { access: OnboardingPageModel["modelAccess"]; chrome: FirstRunChrome }) {
  return (
    <FirstRunShell testId="first-run-agent-access" chrome={chrome} visual="preview">
      <FirstRunHeading headline="Connect an agent">
        {access.error ? (
          <p role="alert">SuperPlane could not verify model access.</p>
        ) : (
          <p role="status">Checking model access…</p>
        )}
      </FirstRunHeading>
      {access.error && <Button onClick={() => void access.verify().catch(() => undefined)}>Try again</Button>}
    </FirstRunShell>
  );
}

function AgentScreenHost({
  organizationId,
  flow,
  model,
  chrome,
  sphere,
}: {
  organizationId: string;
  flow: FirstRunSetupFlow;
  model: OnboardingPageModel;
  chrome: FirstRunChrome;
  sphere?: FirstRunSphereProps;
}) {
  if (!model.modelAccess.ready) return <AgentAccessScreen access={model.modelAccess} chrome={chrome} />;
  return (
    <FirstRunAgentScreen
      organizationId={organizationId}
      setup={model.setup}
      chrome={chrome}
      sphere={sphere}
      saving={flow.busy}
      loading={model.agentLoading}
      hostedAgentReady={model.hostedAgentReady}
      providers={model.agentProviders}
      providerRecovery={model.agentProviderRecovery}
      subscription={model.subscription}
      modelSource={{
        offered: modelSourceOffered(model),
        choice: flow.credentialChoice,
        onSelect: flow.selectCredentialChoice,
      }}
      onRequestConnect={model.requestConnect}
      modelPicker={model.agentModelPicker}
      selectedProvider={model.agentProviderId}
      onContinue={() => {
        if (modelSourceOffered(model) && !flow.credentialChoice) flow.selectCredentialChoice("hosted");
        void flow.continueFromAgent();
      }}
    />
  );
}

function CompleteSetupScreen({
  flow,
  chrome,
  sphere,
}: {
  flow: FirstRunSetupFlow;
  chrome: FirstRunChrome;
  sphere?: FirstRunSphereProps;
}) {
  const { search } = useLocation();
  const attemptedCheckout = useRef<string | null>(null);
  const billingFailed = flow.cardStep.failed || flow.recoveringAgentBilling;
  useEffect(() => {
    const params = new URLSearchParams(search);
    const checkout = params.get("checkout_id");
    if (!checkout || params.get("credit") !== "added" || attemptedCheckout.current === checkout) return;
    const billing = flow.cardStep;
    if (flow.busy || !flow.hasStartingCreditStep || !billing.ready || !billing.planActive || !billing.hasPaymentMethod)
      return;
    attemptedCheckout.current = checkout;
    void flow.finishSetup();
  }, [flow, search]);

  return (
    <FirstRunShell testId="first-run-complete" chrome={chrome} busy={flow.busy} sphere={sphere} visual="preview">
      <FirstRunHeading headline="Complete workspace setup">
        <p>
          {billingFailed
            ? "SuperPlane could not verify billing. Try again."
            : flow.cardStep.requiresAdmin
              ? "Ask an organization admin to complete payment setup."
              : flow.accessError
                ? "SuperPlane could not verify model access. Try again."
                : "Continue with the models available to your organization."}
        </p>
      </FirstRunHeading>
      <Button
        disabled={flow.busy || (!flow.cardStep.ready && !flow.cardStep.failed) || flow.cardStep.requiresAdmin}
        onClick={() => void (billingFailed ? flow.cardStep.refetch() : flow.finishSetup())}
      >
        {billingFailed ? "Try again" : "Continue"}
      </Button>
    </FirstRunShell>
  );
}
