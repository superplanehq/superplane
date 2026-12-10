import { subscriptionName, workspaceSubscriptionProvider } from "@/lib/subscriptionAssignment";
import { useOptionalFactoriesLayout } from "../layout/factoriesLayoutContext";
import { useContext } from "react";

import { usePermissions } from "@/contexts/usePermissions";
import { useFactoryOwnerEligibility } from "@/hooks/useFactoryOwnerEligibility";
import { showErrorToast } from "@/lib/toast";
import {
  ClaudeSubscriptionEnabledContext,
  SubscriptionActionContext,
} from "../subscriptions/subscriptionActionContext";

export function useBacklogCreateConnection(organizationId: string, factoryId: string) {
  const { currentUserId } = usePermissions();
  const layout = useOptionalFactoriesLayout();
  const provider = workspaceSubscriptionProvider(layout?.factory?.onboarding);
  const claudeEnabled = useContext(ClaudeSubscriptionEnabledContext);
  const blocked = provider === "claude" && !claudeEnabled;
  const eligibility = useFactoryOwnerEligibility(organizationId, blocked ? "" : factoryId);
  const connect = useContext(SubscriptionActionContext);

  return async () => {
    if (blocked) return true;
    const result = await eligibility.refetch();
    const member = result.data?.members?.find((member) => member.userId === currentUserId);
    if (!result.isError && result.data?.subscription === false) return true;
    if (!result.isError && member?.eligible === true) return true;
    if (!result.isError && member?.eligible === false && connect) return connect(organizationId, factoryId, provider);
    showErrorToast(`SuperPlane could not check your ${subscriptionName[provider]} connection. Try again.`);
    return false;
  };
}
