import { useState } from "react";
import { useSwitchFactoryModelSource } from "@/hooks/useLLMModelAllowlists";
import { getApiErrorMessage } from "@/lib/errors";
import { showErrorToast, showSuccessToast } from "@/lib/toast";
import type { LLMModelsSwitchDialog, LLMModelsSwitchTarget } from "./FactorySettingsLLMModelsSwitchPreview";
import { byokProviderProductName } from "./organizationLLMModelsCopy";

type ModelSourceDialog = { step: "choose" | "cursor" | "subscription" | "connect" } | LLMModelsSwitchDialog;
export type WorkspaceSwitchTarget = LLMModelsSwitchTarget | "subscription" | "cursor";

export function useModelSourceSwitch(
  organizationId: string,
  factoryId: string,
  onSaved: (target: WorkspaceSwitchTarget) => void,
  cursorAvailable: boolean,
  savedDefaultOwnerId = "",
) {
  const [defaultOwnerId, setDefaultOwnerId] = useState(savedDefaultOwnerId);
  const [subscriptionError, setSubscriptionError] = useState<string | null>(null);
  const [requestedDialog, setDialog] = useState<ModelSourceDialog>(null);
  const dialog = requestedDialog?.step === "cursor" && !cursorAvailable ? { step: "choose" as const } : requestedDialog;
  const [switchedNotice, setSwitchedNotice] = useState<string | null>(null);
  const switchSource = useSwitchFactoryModelSource(organizationId, factoryId);

  const saveSwitch = async (
    target: WorkspaceSwitchTarget,
    connection?: { apiKey?: string; baseUrl?: string; apiType?: string },
  ) => {
    if (target === "cursor" && !cursorAvailable) return false;
    try {
      await switchSource.mutateAsync({
        source: target,
        ...(target === "subscription" ? { defaultOwnerId } : {}),
        apiKey: connection?.apiKey,
        ...(target === "custom" ? { baseUrl: connection?.baseUrl, apiType: connection?.apiType } : {}),
      });
      onSaved(target);
      setDialog(null);
      setSwitchedNotice(
        target === "cursor"
          ? "Automations in this workspace now use Cursor."
          : target === "subscription"
            ? "Automations in this workspace now use Codex subscriptions."
            : target === "hosted"
              ? "Automations in this workspace now use the SuperPlane agent."
              : target === "custom"
                ? "Automations in this workspace now use your custom provider."
                : `Automations in this workspace now use the ${byokProviderProductName(target)} agent.`,
      );
      showSuccessToast("Model source saved.");
      return true;
    } catch (switchError) {
      const message = getApiErrorMessage(switchError, "Unable to switch the model source.");
      if (target === "subscription") setSubscriptionError(message);
      showErrorToast(message);
      return false;
    }
  };

  return {
    dialog,
    setDialog,
    openDialog: (step: "choose" | "subscription" = "choose", ownerId?: string) => {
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
