import type { OrganizationsBillingPlanOption } from "@/api-client";
import { usePermissions } from "@/contexts/usePermissions";
import { onboardingBillingError } from "./onboardingBilling";
import { useOrganizationBilling } from "@/hooks/useOrganizationBilling";
import { billingPaymentBlocked } from "../../lib/billingPlans";

export type OnboardingCardStep = {
  /** The billing and permission lookups have answers. */
  ready: boolean;
  /** The billing lookup failed and no request is running. The user can retry. */
  failed: boolean;
  /** Billing is enabled and the user can manage the plan. */
  available: boolean;
  /** The user must complete billing during workspace setup. */
  required: boolean;
  /** An organization admin must finish billing before workspace setup. */
  requiresAdmin: boolean;
  subscriptionNeedsRecovery: boolean;
  payAsYouGo?: OrganizationsBillingPlanOption;
  planActive: boolean;
  activePlanKey?: string;
  hasPaymentMethod: boolean;
  welcomeCreditCents?: number;
  remainingCreditCents?: number;
  creditPurchaseAllowed?: boolean;
  refetch: () => Promise<unknown>;
};

/**
 * New organizations start on Pay-as-you-go. Organizations with an active
 * plan and a saved card can skip payment setup.
 */
export function useOnboardingCardStep(organizationId: string): OnboardingCardStep & { billingConfigured: boolean } {
  const billing = useOrganizationBilling(organizationId);
  const { data: currentBilling = {} } = billing;
  const { canAct, isLoading: permissionsLoading } = usePermissions();
  const payAsYouGo = currentBilling.availablePlans?.find(
    (plan) => plan.key === "pay_as_you_go" && !plan.perSeat && !plan.subscriptionRequired,
  );
  const canManageBilling = !permissionsLoading && canAct("org", "update");
  const billingConfigured = currentBilling.billingEnabled === true;
  const available = billingConfigured && canManageBilling;
  const planActive = currentBilling.planCategory === "paid";
  const billingRequired = billing.isSuccess && Boolean(onboardingBillingError(billing.data));
  return {
    ready: billing.isSuccess && !permissionsLoading,
    failed: billing.isError && !billing.isFetching,
    billingConfigured,
    available,
    required: available && billingRequired,
    requiresAdmin: !permissionsLoading && billingRequired && !canManageBilling,
    subscriptionNeedsRecovery: billingPaymentBlocked(currentBilling.polarSubscriptionStatus),
    payAsYouGo,
    planActive,
    activePlanKey: currentBilling.catalogKey,
    hasPaymentMethod: Boolean(currentBilling.hasPaymentMethod),
    welcomeCreditCents: Number(currentBilling.welcomeRemainingCents ?? 0),
    remainingCreditCents: Number(currentBilling.remainingCreditCents ?? 0),
    creditPurchaseAllowed: currentBilling.creditPurchaseAllowed === true,
    refetch: billing.refetch,
  };
}
