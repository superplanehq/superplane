import { useEffect } from "react";
import { useSearchParams } from "react-router";
import { useAccount } from "@/contexts/useAccount";
import { useOrganizationBilling } from "./useOrganizationBilling";

type SettingFeature = "budgets" | "own_machines" | "custom_roles" | "groups";

export function useSettingPlanAccess(organizationId: string, feature: SettingFeature) {
  const { account } = useAccount();
  const checkBilling = !!account && account.billing_enabled !== false;
  const billing = useOrganizationBilling(checkBilling ? organizationId : undefined);
  const features = billing.data?.productFeatures;
  return {
    loading: checkBilling && billing.isPending,
    restricted: checkBilling && features?.[feature] === false,
    granted: checkBilling && features?.[feature] === true,
  };
}

export function useResumeTeamAction(action: string | undefined, allowed: boolean, resume?: () => void) {
  const [params, setParams] = useSearchParams();
  useEffect(() => {
    if (!action || !resume || !allowed || params.has("subscribed") || params.get("team_action") !== action) return;
    const updated = new URLSearchParams(params);
    updated.delete("team_action");
    setParams(updated, { replace: true });
    resume();
  }, [action, allowed, params, resume, setParams]);
}
