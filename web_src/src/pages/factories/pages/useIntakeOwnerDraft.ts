import { useState } from "react";
import {
  usesSubscriptionRoundRobin,
  subscriptionAgent,
  workspaceSubscriptionProvider,
} from "@/lib/subscriptionAssignment";
import type { FactoriesFactoryIntakeSettings } from "@/api-client";
import { useOptionalFactoriesLayout } from "../layout/factoriesLayoutContext";

export function useIntakeOwnerDraft(organizationId: string, factoryId: string) {
  const layout = useOptionalFactoriesLayout();
  const subscription = layout?.factory?.onboarding?.codexSubscription === true;
  const rotationEnabled = usesSubscriptionRoundRobin(layout?.factory?.onboarding);
  const required = subscription && !rotationEnabled;
  const scope = `${organizationId}:${factoryId}`;
  const [choice, setChoice] = useState<{ scope: string; value: string } | null>(null);
  const defaultOwner =
    choice?.scope === scope ? choice.value : (layout?.factory?.onboarding?.codexDefaultOwnerId ?? "");
  const value = rotationEnabled ? "" : defaultOwner;
  const setValue = (next: string) => setChoice({ scope, value: next });
  return {
    organizationId,
    factoryId,
    required,
    rotationEnabled,
    value,
    setValue,
    settings: (): Pick<FactoriesFactoryIntakeSettings, "defaultOwnerId"> => {
      if (!subscription) return {};
      if (required && !value)
        throw new Error(
          `Select a default task owner with ${subscriptionAgent[workspaceSubscriptionProvider(layout?.factory?.onboarding)]} connected.`,
        );
      return value ? { defaultOwnerId: value } : {};
    },
  };
}

export type IntakeOwnerDraft = ReturnType<typeof useIntakeOwnerDraft>;
