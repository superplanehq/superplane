import { subscriptionName, workspaceSubscriptionProvider } from "@/lib/subscriptionAssignment";
import { useOptionalFactoriesLayout } from "../layout/factoriesLayoutContext";
import { useContext } from "react";

import { usePermissions } from "@/contexts/usePermissions";
import { useFactoryOwnerEligibility } from "@/hooks/useFactoryOwnerEligibility";
import { showErrorToast } from "@/lib/toast";
import { SubscriptionActionContext } from "../subscriptions/subscriptionActionContext";

export function useBacklogCreateConnection(organizationId: string, factoryId: string) {
  const { currentUserId } = usePermissions();
  const layout = useOptionalFactoriesLayout();
  const onboarding = layout?.factory?.onboarding;
  const provider = workspaceSubscriptionProvider(onboarding);
  const eligibility = useFactoryOwnerEligibility(organizationId, factoryId);
  const connect = useContext(SubscriptionActionContext);

  return async () => {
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
