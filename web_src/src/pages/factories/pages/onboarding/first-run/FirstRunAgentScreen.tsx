import { getFactoryDefinition, ONBOARDING_LINE_APPS, onboardingEventAppsFor } from "@/pages/home/factories";
import { SubscriptionPreview } from "../../../subscriptions/SubscriptionPreview";
import { IntakeDefaultOwnerField } from "../../IntakeDefaultOwnerField";
import { CursorSettingsIcon } from "../../settings/settingsServiceIcons";
import { LoadingButton } from "@/components/ui/loading-button";

import { ConnectOptionRow, IntegrationChoiceIcon } from "../onboardingSteps";
import { AgentStep, type OnboardingAgentModelPicker } from "../AgentStep";
import type { IntegrationId } from "../onboardingFixtures";
import {
  agentFinishReady,
  isAgentProviderConnected,
  subscriptionProviderForChoice,
  type AgentProviderId,
  type OnboardingAgentCredentialChoice,
} from "../onboardingAgentReadiness";
import type { OnboardingSetupApi } from "../useOnboardingSetupState";
import { FIRST_RUN_COPY } from "./firstRunCopy";
import { FirstRunHeading, FirstRunPanel, FirstRunShell } from "./FirstRunShell";
import { FirstRunModelSourceChoice } from "./FirstRunModelSourceChoice";
import type { FirstRunChrome } from "./firstRunTypes";
import type { FirstRunSphereProps } from "./FirstRunSpherePane";

type SubscriptionConnection = { ready: boolean; connect: () => void };

export type OnboardingSubscriptionChoice = {
  codex?: SubscriptionConnection;
  claude?: SubscriptionConnection;
  cursor?: {
    factoryId: string;
    ownerId: string;
    setOwnerId: (id: string) => void;
    ready: boolean;
    automations?: string[];
  };
};

type AgentSetup = Pick<OnboardingSetupApi, "connected" | "agentReady"> & Partial<Pick<OnboardingSetupApi, "vcsHost">>;

type AgentModelSource = {
  offered: boolean;
  choice: OnboardingAgentCredentialChoice | null;
  onSelect: (choice: OnboardingAgentCredentialChoice) => void;
};

function connectionInstructions(
  subscription: OnboardingSubscriptionChoice,
  providers: readonly AgentProviderId[],
  modelSource: AgentModelSource,
) {
  if (subscription.cursor) return FIRST_RUN_COPY.agent.modelSourceBody;
  if (subscription.codex && providers.length) {
    return subscription.claude
      ? FIRST_RUN_COPY.agent.subscriptionsOrKeyBody
      : FIRST_RUN_COPY.agent.subscriptionOrKeyBody;
  }
  if (subscription.codex || subscription.claude) return "Connect a model source for agent runs.";
  if (!providers.length) return "Ask your organization admin to connect an agent. Then check the connection.";
  if (modelSource.offered && modelSource.choice !== "own-key") return FIRST_RUN_COPY.agent.modelSourceBody;
  if (!providers.includes("claude") || !providers.includes("openai") || !providers.includes("openrouter")) {
    return "Connect a provider API key for agent runs.";
  }
  return providers.includes("customLlm") ? FIRST_RUN_COPY.agent.ownKeyBodyWithCustom : FIRST_RUN_COPY.agent.ownKeyBody;
}

function continueLabel(checkConnection: boolean, modelSource: AgentModelSource) {
  if (checkConnection) return "Check connection";
  if (modelSource.choice === "cursor-subscription") return "Confirm Grok Build and continue";
  return modelSource.offered ? FIRST_RUN_COPY.tickets.continue : FIRST_RUN_COPY.finish.action;
}

function finishCredentialChoice(modelSource: AgentModelSource): OnboardingAgentCredentialChoice | null {
  if (modelSource.offered && !modelSource.choice) return "hosted";
  return modelSource.choice;
}

function CursorOnboardingChoice({
  organizationId,
  cursor,
  modelSource,
  vcsProvider,
}: {
  organizationId: string;
  cursor: NonNullable<OnboardingSubscriptionChoice["cursor"]>;
  modelSource: AgentModelSource;
  vcsProvider?: string;
}) {
  const selected = modelSource.choice === "cursor-subscription";
  const templates = [
    ...ONBOARDING_LINE_APPS.map((app) => app.factoryId),
    ...onboardingEventAppsFor(vcsProvider).filter((id) => id === "risk-score"),
  ];
  const names = new Set([
    ...(cursor.automations ?? []),
    ...templates.map((id) => getFactoryDefinition(id, vcsProvider).title),
  ]);
  return (
    <>
      <ConnectOptionRow
        icon={<CursorSettingsIcon className="size-5" />}
        title="Grok Build subscription"
        detail="Use each task owner’s personal Grok Build subscription."
        selected={selected}
        onSelect={() => modelSource.onSelect("cursor-subscription")}
      />
      {selected && (
        <div className="space-y-4 rounded-md border border-border p-4">
          <IntakeDefaultOwnerField
            organizationId={organizationId}
            factoryId={cursor.factoryId}
            required
            prospectiveSubscription
            subscriptionProvider="cursor"
            value={cursor.ownerId}
            onChange={cursor.setOwnerId}
            description="Select a member with Grok Build connected. New intake tasks use this member’s subscription."
          />
          <SubscriptionPreview automations={[...names]} />
        </div>
      )}
    </>
  );
}

function AgentConnectionChoices({
  organizationId,
  setup,
  saving,
  loading,
  providers,
  modelSource,
  subscription,
  showProviders,
  modelPicker,
  selectedProvider,
  onRequestConnect,
}: {
  organizationId: string;
  setup: AgentSetup;
  saving: boolean;
  loading: boolean;
  providers: readonly AgentProviderId[];
  modelSource: AgentModelSource;
  subscription: OnboardingSubscriptionChoice;
  showProviders: boolean;
  modelPicker?: OnboardingAgentModelPicker;
  selectedProvider?: AgentProviderId;
  onRequestConnect: (id: IntegrationId) => void;
}) {
  const cursorChoice = subscription.cursor && (
    <CursorOnboardingChoice
      organizationId={organizationId}
      cursor={subscription.cursor}
      modelSource={modelSource}
      vcsProvider={setup.vcsHost ?? undefined}
    />
  );
  if (subscription.codex || subscription.claude || subscription.cursor) {
    const subscriptionSelected = Boolean(subscriptionProviderForChoice(modelSource.choice));
    return (
      <fieldset disabled={saving || loading} className="mx-0 min-w-0 border-0 p-0">
        <FirstRunPanel>
          <div className="grid gap-2">
            {subscription.codex && (
              <ConnectOptionRow
                icon={<IntegrationChoiceIcon name="openai" />}
                title="Codex subscription"
                detail="Use your ChatGPT subscription for Codex agent runs."
                connectLabel="Codex"
                selected={modelSource.choice === "subscription"}
                connected={subscription.codex.ready}
                onSelect={() => modelSource.onSelect("subscription")}
                onConnect={subscription.codex.connect}
              />
            )}
            {subscription.claude && (
              <ConnectOptionRow
                icon={<IntegrationChoiceIcon name="claude" />}
                title="Claude Code subscription"
                detail="Use your Claude subscription for Claude Code agent runs."
                connectLabel="Claude"
                selected={modelSource.choice === "claude-subscription"}
                connected={subscription.claude.ready}
                onSelect={() => modelSource.onSelect("claude-subscription")}
                onConnect={subscription.claude.connect}
              />
            )}
            {cursorChoice}
            <AgentStep
              organizationId={organizationId}
              setup={setup}
              showHostedCredit={false}
              providers={providers}
              modelPicker={subscriptionSelected ? undefined : modelPicker}
              selectedProvider={subscriptionSelected ? undefined : selectedProvider}
              onSelectProvider={() => modelSource.onSelect("own-key")}
              onRequestConnect={onRequestConnect}
            />
          </div>
        </FirstRunPanel>
      </fieldset>
    );
  }
  return (
    <>
      {modelSource.offered ? (
        <FirstRunPanel>
          <FirstRunModelSourceChoice
            disabled={saving || loading}
            modelSource={modelSource.choice}
            providerKeysOffered={providers.length > 0}
            onSelectModelSource={modelSource.onSelect}
          />
        </FirstRunPanel>
      ) : null}
      {showProviders ? (
        <fieldset disabled={saving || loading} className="mx-0 min-w-0 border-0 p-0">
          <FirstRunPanel>
            <AgentStep
              organizationId={organizationId}
              setup={setup}
              showHostedCredit={modelSource.choice !== "own-key"}
              providers={providers}
              modelPicker={modelPicker}
              selectedProvider={selectedProvider}
              onRequestConnect={onRequestConnect}
            />
          </FirstRunPanel>
        </fieldset>
      ) : null}
    </>
  );
}

function showProviderConnections(providers: readonly AgentProviderId[], modelSource: AgentModelSource) {
  return (
    providers.length > 0 &&
    !subscriptionProviderForChoice(modelSource.choice) &&
    (!modelSource.offered || modelSource.choice === "own-key")
  );
}

export function FirstRunAgentScreen({
  organizationId,
  setup,
  chrome,
  sphere,
  saving,
  loading,
  hostedAgentReady,
  providers,
  modelSource,
  subscription,
  modelPicker,
  selectedProvider,
  onRequestConnect,
  onContinue,
  checkConnection = false,
  notice,
}: {
  organizationId: string;
  setup: AgentSetup;
  chrome: FirstRunChrome;
  sphere?: FirstRunSphereProps;
  saving: boolean;
  loading: boolean;
  hostedAgentReady: boolean;
  providers: readonly AgentProviderId[];
  modelSource: AgentModelSource;
  subscription: OnboardingSubscriptionChoice;
  modelPicker?: OnboardingAgentModelPicker;
  selectedProvider?: AgentProviderId;
  onRequestConnect: (id: IntegrationId) => void;
  onContinue: () => void;
  checkConnection?: boolean;
  notice?: string;
}) {
  const canFinish = agentFinishReady({
    modelSourceChoice: modelSource.offered,
    credentialChoice: finishCredentialChoice(modelSource),
    providerConnected: isAgentProviderConnected(setup.connected),
    agentReady: setup.agentReady,
    hostedAgentReady,
    subscriptionReady: subscription.codex?.ready,
    claudeSubscriptionReady: subscription.claude?.ready,
    cursorSubscriptionReady: subscription.cursor?.ready,
  });
  const showProviders = showProviderConnections(providers, modelSource);
  return (
    <FirstRunShell
      testId="first-run-agent"
      chrome={chrome}
      busy={saving || loading}
      width="wide"
      sphere={sphere}
      visual="preview"
    >
      <FirstRunHeading headline={FIRST_RUN_COPY.agent.headline}>
        <p className="text-[13px] text-muted-foreground">
          {connectionInstructions(subscription, providers, modelSource)}
        </p>
      </FirstRunHeading>
      <div className="mt-8 space-y-4">
        {loading ? (
          <p className="text-[13px] text-muted-foreground" role="status">
            {FIRST_RUN_COPY.agent.loading}
          </p>
        ) : null}
        <AgentConnectionChoices
          organizationId={organizationId}
          setup={setup}
          saving={saving}
          loading={loading}
          providers={providers}
          modelSource={modelSource}
          subscription={subscription}
          showProviders={showProviders}
          modelPicker={modelPicker}
          selectedProvider={selectedProvider}
          onRequestConnect={onRequestConnect}
        />
        <div className="space-y-3">
          <LoadingButton
            type="button"
            className="w-full whitespace-normal"
            disabled={
              loading ||
              (!checkConnection && (!canFinish || Boolean(showProviders && modelPicker && !modelPicker.value)))
            }
            loading={saving}
            loadingText={FIRST_RUN_COPY.finish.saving}
            onClick={onContinue}
            data-testid="first-run-finish-setup"
          >
            {continueLabel(checkConnection, modelSource)}
          </LoadingButton>
          {notice ? (
            <p className="text-[13px] text-muted-foreground" role="status">
              {notice}
            </p>
          ) : null}
        </div>
      </div>
    </FirstRunShell>
  );
}
