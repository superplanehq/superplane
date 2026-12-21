import { useCursorSubscriptionAccess } from "@/hooks/useCursorSubscriptionAccess";
import { useClaudeSubscriptionAccess } from "@/hooks/useClaudeSubscriptionAccess";
import { useEffect, useRef, useState } from "react";

import { useSearchParams } from "react-router";
import type { FactoriesFactory } from "@/api-client";
import { usePermissions } from "@/contexts/usePermissions";
import { useBYOKAccess } from "@/hooks/useBYOKAccess";
import { useBYOKLLMModels } from "@/hooks/useLLMModelAllowlists";
import { useIntegrationsBasePath } from "@/lib/integrationSettingsPaths";

import type {
  LLMModelsSwitchProvider,
  LLMModelsSwitchTarget,
  LLMModelsSwitchSource,
} from "./FactorySettingsLLMModelsSwitchPreview";
import { useFactorySettingsLayout } from "./factorySettingsLayoutContext";
import { workspaceModelSource } from "./workspaceModelSource";
import { isSubscriptionTarget, useModelSourceSwitch, type SubscriptionSwitchTarget } from "./useModelSourceSwitch";

type BYOKQuery = ReturnType<typeof useBYOKLLMModels>;
type SwitchTarget = LLMModelsSwitchTarget | SubscriptionSwitchTarget;
const NAMED_BYOK_PROVIDERS: LLMModelsSwitchProvider[] = ["anthropic", "openai", "openrouter"];

function useModelProviderConnections(organizationId: string, factoryId: string, canRead: boolean) {
  const access = useBYOKAccess(organizationId);
  const providers = byokProviders(access.allowed, access.customProviderAllowed);
  const anthropic = useBYOKLLMModels(organizationId, "anthropic", canRead, factoryId);
  const openai = useBYOKLLMModels(organizationId, "openai", canRead, factoryId);
  const openrouter = useBYOKLLMModels(organizationId, "openrouter", canRead, factoryId);
  const custom = useBYOKLLMModels(organizationId, "custom", canRead && access.customProviderAllowed, factoryId);
  const byokQueries: Record<string, BYOKQuery> = { anthropic, openai, openrouter, custom };
  const connected = providers.filter(
    (provider) => byokQueries[provider].data?.connected || byokQueries[provider].isError,
  );
  return {
    providers,
    byokQueries,
    connected,
    planRestrictsKeys: access.planRestrictsKeys,
    planRestrictsCustom: access.planRestrictsCustom,
  };
}

function byokProviders(allowed: boolean, customAllowed: boolean) {
  if (!allowed) return [];
  return customAllowed ? [...NAMED_BYOK_PROVIDERS, "custom" as const] : NAMED_BYOK_PROVIDERS;
}

function sourceForTarget(target: SwitchTarget) {
  if (target === "hosted" || isSubscriptionTarget(target)) return target;
  return "own-key" as const;
}

function useCommittedModelSource(factory: FactoriesFactory, providers: ReturnType<typeof useModelProviderConnections>) {
  const baseline = JSON.stringify(factory.onboarding);
  const [committed, setCommitted] = useState<{ baseline: string; target: SwitchTarget } | null>(null);
  const target = committed?.baseline === baseline ? committed.target : null;
  const subscriptionSelected = target ? isSubscriptionTarget(target) : factory.onboarding?.codexSubscription === true;
  const source = target
    ? sourceForTarget(target)
    : workspaceModelSource(
        factory.onboarding?.agentHarness,
        providers.connected.length > 0,
        subscriptionSelected,
        factory.onboarding?.subscriptionProvider,
      );
  const currentProvider =
    target && sourceForTarget(target) === "own-key"
      ? (target as LLMModelsSwitchProvider)
      : resolveCurrentProvider(factory.onboarding, providers.connected, providers.byokQueries);
  return {
    source,
    currentProvider,
    subscriptionSelected,
    onSaved: (next: SwitchTarget) => setCommitted({ baseline, target: next }),
  };
}

function switchFromSource(
  selection: ReturnType<typeof useCommittedModelSource>,
  claudeEnabled: boolean,
  cursorEnabled: boolean,
): LLMModelsSwitchSource {
  if (selection.source === "cursor-subscription" && !cursorEnabled) return "unavailable";
  if (selection.source === "claude-subscription" && !claudeEnabled) return "unavailable";
  if (selection.source === "own-key") return selection.currentProvider ?? "anthropic";
  return selection.source;
}

export function useWorkspaceModelSettings() {
  const changeSourceButtonRef = useRef<HTMLButtonElement>(null);
  const { organizationId, factoryId, factory } = useFactorySettingsLayout();
  const permissions = usePermissions();
  const canRead = permissions.canAct("factories", "read") && !permissions.isLoading;
  const canUpdate = permissions.canAct("factories", "update") && !permissions.isLoading;
  const canCreateIntegration = permissions.canAct("integrations", "create") && !permissions.isLoading;
  const providers = useModelProviderConnections(organizationId, factoryId, canRead);
  const selection = useCommittedModelSource(factory, providers);
  const usesClaude = selection.source === "claude-subscription";
  const access = useClaudeSubscriptionAccess(organizationId, usesClaude ? "use" : "switch");
  const cursorAccess = useCursorSubscriptionAccess(organizationId);
  const subscriptionAccess = selection.source === "cursor-subscription" ? cursorAccess : access;
  const subscription = {
    offered: canRead,
    claudeEnabled: access.enabled === true,
    cursorEnabled: cursorAccess.enabled === true,
  };
  const switcher = useModelSourceSwitch(
    organizationId,
    factoryId,
    selection.onSaved,
    { claudeEnabled: access.enabled, cursorEnabled: cursorAccess.enabled },
    factory.onboarding?.codexDefaultOwnerId,
  );
  const chooseSource = (target: string) => {
    if ((target === selection.source && target !== "own-key") || !canUpdate || switcher.saving) return;
    if (isSubscriptionTarget(target)) {
      switcher.openDialog(target);
      return;
    }
    if (target === "hosted") {
      switcher.setDialog({ target: "hosted", step: "warn" });
      return;
    }
    const provider =
      selection.currentProvider ??
      providers.connected[0] ??
      (canCreateIntegration ? providers.providers[0] : undefined);
    if (provider) switcher.setDialog({ target: provider, step: "warn" });
  };
  const { setDialog } = switcher;
  const [params, setParams] = useSearchParams();
  useEffect(() => {
    const resume = params.get("team_action");
    if (params.has("subscribed") || !canUpdate || !canCreateIntegration) return;
    const target =
      resume === "byo_key"
        ? providers.providers[0]
        : resume === "connect-custom-provider" && providers.providers.includes("custom")
          ? "custom"
          : undefined;
    if (!target) return;
    setDialog({ target, step: "warn" });
    const next = new URLSearchParams(params);
    next.delete("team_action");
    setParams(next, { replace: true });
  }, [params, setParams, canUpdate, canCreateIntegration, providers.providers, setDialog]);
  return {
    changeSourceButtonRef,
    organizationId,
    factoryId,
    factory,
    permissionsLoading: permissions.isLoading,
    canRead,
    canUpdate,
    canCreateIntegration,
    ...providers,
    ...selection,
    claudeAccess: access,
    sourceAccess: usesClaude || selection.source === "cursor-subscription" ? subscriptionAccess : undefined,
    switchFrom: switchFromSource(selection, subscription.claudeEnabled, subscription.cursorEnabled),
    subscription,
    switcher,
    integrationsHref: useIntegrationsBasePath(organizationId),
    chooseSource,
  };
}

function resolveCurrentProvider(
  onboarding: FactoriesFactory["onboarding"],
  connected: LLMModelsSwitchProvider[],
  queries: Record<string, BYOKQuery>,
): LLMModelsSwitchProvider | null {
  const integrationId = onboarding?.agentIntegrationId;
  const match = connected.find((provider) => queries[provider]?.data?.integrationId === integrationId);
  if (integrationId && match) return match;
  if (onboarding?.agentHarness === "AGENT_HARNESS_CODEX" && connected.includes("openai")) return "openai";
  if (onboarding?.agentHarness === "AGENT_HARNESS_CLAUDE_CODE") {
    if (connected.includes("anthropic")) return "anthropic";
    if (connected.includes("openrouter")) return "openrouter";
  }
  return connected[0] ?? null;
}
