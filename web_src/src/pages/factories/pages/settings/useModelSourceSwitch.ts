import { useState } from "react";
import { useSwitchFactoryModelSource } from "@/hooks/useLLMModelAllowlists";
import { getApiErrorMessage } from "@/lib/errors";
import { showErrorToast, showSuccessToast } from "@/lib/toast";
import type { LLMModelsSwitchDialog, LLMModelsSwitchTarget } from "./FactorySettingsLLMModelsSwitchPreview";
import { byokProviderProductName } from "./organizationLLMModelsCopy";

/** "subscription" is a ChatGPT subscription for Codex. */
export type SubscriptionSwitchTarget = "subscription" | "claude-subscription" | "cursor-subscription";

export function isSubscriptionTarget(target: string): target is SubscriptionSwitchTarget {
  return target === "subscription" || target === "claude-subscription" || target === "cursor-subscription";
}

type ModelSourceDialog =
  | { step: "choose" }
  | { step: SubscriptionSwitchTarget }
  | { step: "connect"; source: SubscriptionSwitchTarget }
  | LLMModelsSwitchDialog;

function switchedNoticeFor(target: LLMModelsSwitchTarget | SubscriptionSwitchTarget): string {
  if (target === "subscription") return "Automations in this workspace now use Codex subscriptions.";
  if (target === "cursor-subscription") return "Automations in this workspace now use Grok Build subscriptions.";
  if (target === "claude-subscription") return "Automations in this workspace now use Claude subscriptions.";
  if (target === "hosted") return "Automations in this workspace now use the SuperPlane agent.";
  if (target === "custom") return "Automations in this workspace now use your custom provider.";
  return `Automations in this workspace now use the ${byokProviderProductName(target)} agent.`;
}

export function useModelSourceSwitch(
  organizationId: string,
  factoryId: string,
  onSaved: (target: LLMModelsSwitchTarget | SubscriptionSwitchTarget) => void,
  { claudeEnabled, cursorEnabled }: { claudeEnabled?: boolean; cursorEnabled?: boolean },
  savedDefaultOwnerId = "",
) {
  const [defaultOwnerId, setDefaultOwnerId] = useState(savedDefaultOwnerId);
  const [subscriptionError, setSubscriptionError] = useState<string | null>(null);
  const [requestedDialog, setDialog] = useState<ModelSourceDialog>(null);
  const [revokedCursorSetup, setRevokedCursorSetup] = useState(false);
  const source = requestedDialog?.step === "connect" ? requestedDialog.source : requestedDialog?.step;
  const requiresClaude = source === "claude-subscription";
  const revoked =
    (requiresClaude && claudeEnabled === false) || (source === "cursor-subscription" && cursorEnabled === false);
  if (revoked) {
    if (source === "cursor-subscription" && requestedDialog?.step === "connect") setRevokedCursorSetup(true);
    setDialog(null);
  }
  const [switchedNotice, setSwitchedNotice] = useState<string | null>(null);
  const switchSource = useSwitchFactoryModelSource(organizationId, factoryId);

  const saveSwitch = async (
    target: LLMModelsSwitchTarget | SubscriptionSwitchTarget,
    connection?: { apiKey?: string; baseUrl?: string; apiType?: string },
  ) => {
    if (target === "claude-subscription" && !claudeEnabled) return false;
    if (target === "cursor-subscription" && !cursorEnabled) return false;
    try {
      await switchSource.mutateAsync({
        source: target,
        ...(isSubscriptionTarget(target) ? { defaultOwnerId } : {}),
        apiKey: connection?.apiKey,
        ...(target === "custom" ? { baseUrl: connection?.baseUrl, apiType: connection?.apiType } : {}),
      });
      onSaved(target);
      setDialog(null);
      setSwitchedNotice(switchedNoticeFor(target));
      showSuccessToast("Model source saved.");
      return true;
    } catch (switchError) {
      const message = getApiErrorMessage(switchError, "Unable to switch the model source.");
      if (isSubscriptionTarget(target)) setSubscriptionError(message);
      showErrorToast(message);
      return false;
    }
  };

  return {
    dialog: revoked ? null : requestedDialog,
    revokedCursorSetup,
    clearRevokedCursorSetup: () => setRevokedCursorSetup(false),
    requiresClaude,
    setDialog,
    openDialog: (step: "choose" | SubscriptionSwitchTarget = "choose", ownerId?: string) => {
      if (revokedCursorSetup && step === "cursor-subscription") return;
      setDefaultOwnerId(ownerId ?? savedDefaultOwnerId);
      setSubscriptionError(null);
      setDialog({ step });
    },
    closeDialog: () => {
      setSubscriptionError(null);
      setDialog(null);
    },
    defaultOwnerId,
    setDefaultOwnerId: (ownerId: string) => {
      setSubscriptionError(null);
      setDefaultOwnerId(ownerId);
    },
    subscriptionError,
    switchedNotice,
    saveSwitch,
    saving: switchSource.isPending,
  };
}
