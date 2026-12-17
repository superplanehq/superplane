import { getFactoryDefinition, ONBOARDING_LINE_APPS, onboardingEventAppsFor } from "@/pages/home/factories";
import { SubscriptionPreview } from "../../../subscriptions/SubscriptionPreview";
import { IntakeDefaultOwnerField } from "../../IntakeDefaultOwnerField";
import { CursorSettingsIcon } from "../../settings/settingsServiceIcons";
import { LoadingButton } from "@/components/ui/loading-button";

import { ConnectOptionRow, IntegrationChoiceIcon } from "../onboardingSteps";
import { AgentStep, type OnboardingAgentModelPicker } from "../AgentStep";
import { WIZARD_STEPS, type IntegrationId } from "../onboardingFixtures";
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

const AGENT_STEP: { id: "agent"; label: string; purpose: string } = WIZARD_STEPS[3];

/** ready and connect belong to the ChatGPT subscription for Codex. */
export type OnboardingSubscriptionChoice = {
  offered: boolean;
  ready: boolean;
  connect: () => void;
  claude?: { ready: boolean; connect: () => void };
  cursor?: {
    factoryId: string;
    ownerId: string;
    setOwnerId: (id: string) => void;
    ready: boolean;
    automations?: string[];
  };
};

type AgentModelSource = {
  offered: boolean;
  choice: OnboardingAgentCredentialChoice | null;
  onSelect: (choice: OnboardingAgentCredentialChoice) => void;
};

function agentScreenBody(
  modelSource: AgentModelSource,
  customProvider: boolean,
  subscription: OnboardingSubscriptionChoice,
): string {
  if (subscription.cursor) return FIRST_RUN_COPY.agent.modelSourceBody;
  if (subscription.offered)
    return subscription.claude
      ? FIRST_RUN_COPY.agent.subscriptionsOrKeyBody
      : FIRST_RUN_COPY.agent.subscriptionOrKeyBody;
  if (modelSource.choice === "subscription") return "Connect your ChatGPT subscription to use Codex.";
  if (modelSource.choice === "claude-subscription") return "Connect your Claude subscription to use Claude Code.";
  if (modelSource.choice === "own-key") {
    return customProvider ? FIRST_RUN_COPY.agent.ownKeyBodyWithCustom : FIRST_RUN_COPY.agent.ownKeyBody;
  }
  if (modelSource.offered) return FIRST_RUN_COPY.agent.modelSourceBody;
  return AGENT_STEP.purpose;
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
  showCustomProvider,
  modelSource,
  subscription,
  providerKeysOffered,
  showProviders,
  modelPicker,
  selectedProvider,
  onRequestConnect,
}: {
  organizationId: string;
  setup: OnboardingSetupApi;
  saving: boolean;
  loading: boolean;
  showCustomProvider: boolean;
  modelSource: AgentModelSource;
  subscription: OnboardingSubscriptionChoice;
  providerKeysOffered: boolean;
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
  if (subscription.offered) {
    const subscriptionSelected = Boolean(subscriptionProviderForChoice(modelSource.choice));
    return (
      <fieldset disabled={saving || loading} className="mx-0 min-w-0 border-0 p-0">
        <FirstRunPanel>
          <div className="grid gap-2">
            <ConnectOptionRow
              icon={<IntegrationChoiceIcon name="openai" />}
              title="Codex subscription"
              detail="Use your ChatGPT subscription for Codex agent runs."
              connectLabel="Codex"
              selected={modelSource.choice === "subscription"}
              connected={subscription.ready}
              onSelect={() => modelSource.onSelect("subscription")}
              onConnect={subscription.connect}
            />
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
              showCustomProvider={showCustomProvider}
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
            providerKeysOffered={providerKeysOffered}
            onSelectModelSource={modelSource.onSelect}
          />
          {cursorChoice && (
            <fieldset className="mt-3 grid min-w-0 gap-2" disabled={saving || loading}>
              {cursorChoice}
            </fieldset>
          )}
        </FirstRunPanel>
      ) : null}
      {showProviders ? (
        <fieldset disabled={saving || loading} className="mx-0 min-w-0 border-0 p-0">
          <FirstRunPanel>
            <AgentStep
              organizationId={organizationId}
              setup={setup}
              showHostedCredit={modelSource.choice !== "own-key"}
              showCustomProvider={showCustomProvider}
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

export function FirstRunAgentScreen({
  organizationId,
  setup,
  chrome,
  sphere,
  saving,
  loading,
  hostedAgentReady,
  providerKeysOffered,
  showCustomProvider,
  modelSource,
  subscription,
  modelPicker,
  selectedProvider,
  onRequestConnect,
  onContinue,
}: {
  organizationId: string;
  setup: OnboardingSetupApi;
  chrome: FirstRunChrome;
  sphere?: FirstRunSphereProps;
  saving: boolean;
  loading: boolean;
  hostedAgentReady: boolean;
  providerKeysOffered: boolean;
  showCustomProvider: boolean;
  modelSource: AgentModelSource;
  subscription: OnboardingSubscriptionChoice;
  modelPicker?: OnboardingAgentModelPicker;
  selectedProvider?: AgentProviderId;
  onRequestConnect: (id: IntegrationId) => void;
  onContinue: () => void;
}) {
  const canFinish = agentFinishReady({
    modelSourceChoice: modelSource.offered,
    credentialChoice: finishCredentialChoice(modelSource),
    providerConnected: isAgentProviderConnected(setup.connected),
    agentReady: setup.agentReady,
    hostedAgentReady,
    subscriptionReady: subscription.ready,
    claudeSubscriptionReady: subscription.claude?.ready,
    cursorSubscriptionReady: subscription.cursor?.ready,
  });
  const showProviders =
    providerKeysOffered &&
    !subscriptionProviderForChoice(modelSource.choice) &&
    (!modelSource.offered || modelSource.choice === "own-key");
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
          {agentScreenBody(modelSource, showCustomProvider, subscription)}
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
          showCustomProvider={showCustomProvider}
          modelSource={modelSource}
          subscription={subscription}
          providerKeysOffered={providerKeysOffered}
          showProviders={showProviders}
          modelPicker={modelPicker}
          selectedProvider={selectedProvider}
          onRequestConnect={onRequestConnect}
        />
        <div className="space-y-3">
          <LoadingButton
            type="button"
            className="w-full whitespace-normal"
            disabled={!canFinish || loading || Boolean(showProviders && modelPicker && !modelPicker.value)}
            loading={saving}
            loadingText={FIRST_RUN_COPY.finish.saving}
            onClick={onContinue}
            data-testid="first-run-finish-setup"
          >
            {modelSource.choice === "cursor-subscription"
              ? "Confirm Grok Build and continue"
              : modelSource.offered
                ? FIRST_RUN_COPY.tickets.continue
                : FIRST_RUN_COPY.finish.action}
          </LoadingButton>
        </div>
      </div>
    </FirstRunShell>
  );
}
