import {
  configuredWorkspaceSubscription,
  subscriptionName,
  workspaceSubscriptionProvider,
} from "@/lib/subscriptionAssignment";
import { useOptionalFactoriesLayout } from "../layout/factoriesLayoutContext";
import { useContext } from "react";

import { usePermissions } from "@/contexts/usePermissions";
import { useFactoryOwnerEligibility } from "@/hooks/useFactoryOwnerEligibility";
import { showErrorToast } from "@/lib/toast";
import { useClaudeSubscriptionBlock, SubscriptionActionContext } from "../subscriptions/subscriptionActionContext";

export function useBacklogCreateConnection(organizationId: string, factoryId: string) {
  const { currentUserId } = usePermissions();
  const layout = useOptionalFactoriesLayout();
  const onboarding = layout?.factory?.onboarding;
  const provider = workspaceSubscriptionProvider(onboarding);
  const accessBlock = useClaudeSubscriptionBlock(configuredWorkspaceSubscription(onboarding));
  const eligibility = useFactoryOwnerEligibility(organizationId, accessBlock ? "" : factoryId);
  const connect = useContext(SubscriptionActionContext);

  return async () => {
    if (accessBlock) return reportAccessBlock(accessBlock);
    const result = await eligibility.refetch();
    const member = result.data?.members?.find((member) => member.userId === currentUserId);
    if (!result.isError && result.data?.subscription === false) return true;
    if (!result.isError && member?.eligible === true) return true;
    if (!result.isError && member?.eligible === false && connect) {
      const connected = await connect(organizationId, factoryId, provider);
      if (connected !== undefined) return connected;
    }
    showErrorToast(`SuperPlane could not check your ${subscriptionName[provider]} connection. Try again.`);
    return false;
  };
}

function reportAccessBlock({ message, retry }: NonNullable<ReturnType<typeof useClaudeSubscriptionBlock>>) {
  if (message) showErrorToast(retry ? `${message} Try again.` : message);
  retry?.();
  return false;
}
