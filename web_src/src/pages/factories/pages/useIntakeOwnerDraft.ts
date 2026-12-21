import { useState } from "react";
import {
  configuredWorkspaceSubscription,
  usesSubscriptionRoundRobin,
  subscriptionAgent,
} from "@/lib/subscriptionAssignment";
import type { FactoriesFactoryIntakeSettings } from "@/api-client";
import { useOptionalFactoriesLayout } from "../layout/factoriesLayoutContext";

export function useIntakeOwnerDraft(organizationId: string, factoryId: string) {
  const layout = useOptionalFactoriesLayout();
  const subscription = configuredWorkspaceSubscription(layout?.factory?.onboarding);
  const rotationEnabled = usesSubscriptionRoundRobin(layout?.factory?.onboarding);
  const required = subscription && !rotationEnabled;
  const scope = `${organizationId}:${factoryId}`;
  const [choice, setChoice] = useState<{ scope: string; value: string } | null>(null);
  const defaultOwner =
    choice?.scope === scope ? choice.value : (layout?.factory?.onboarding?.codexDefaultOwnerId ?? "");
  const value = rotationEnabled ? "" : defaultOwner;
  const ownerMissing = Boolean(required && !value);
  const setValue = (next: string) => setChoice({ scope, value: next });
  return {
    organizationId,
    factoryId,
    required,
    ownerMissing,
    rotationEnabled,
    value,
    setValue,
    settings: (): Pick<FactoriesFactoryIntakeSettings, "defaultOwnerId"> => {
      if (!subscription) return {};
      if (ownerMissing)
        throw new Error(`Select a default task owner with ${subscriptionAgent[subscription]} connected.`);
      return value ? { defaultOwnerId: value } : {};
    },
  };
}

export type IntakeOwnerDraft = ReturnType<typeof useIntakeOwnerDraft>;
