import type { OrganizationsBillingPlanOption, OrganizationsDescribeOrganizationBillingResponse } from "@/api-client";
import { useOrganizationBilling } from "./useOrganizationBilling";

export type TeamUpgradeFeature = "members" | "byo_key" | "parallelism";

export function useTeamUpgradePlan(
  organizationId: string | undefined,
  feature: TeamUpgradeFeature,
  seatsForInvitation = 0,
) {
  const { data: billing, refetch } = useOrganizationBilling(organizationId);
  const occupied = billing?.occupiedSeats ?? 0;
  // Billing and invitations refresh separately. Honor the higher reservation count.
  const minimumSeats =
    feature === "members"
      ? Math.max(seatsForInvitation, occupied + (billing?.pendingInvitationSeats ?? 0) + 1)
      : Math.max(1, occupied);
  return {
    billing,
    minimumSeats,
    refetch,
    plan: organizationId ? teamOffer(billing, feature, minimumSeats) : undefined,
  };
}

function teamOffer(
  billing: OrganizationsDescribeOrganizationBillingResponse | undefined,
  feature: TeamUpgradeFeature,
  minimumSeats: number,
): OrganizationsBillingPlanOption | undefined {
  if (!billing?.billingEnabled || billing.catalogKey !== "pay_as_you_go" || billing.occupiedSeats == null) return;
  const liveSubscription = ["active", "trialing", "past_due", "unpaid", "paused", "incomplete"];
  if (liveSubscription.includes(billing.polarSubscriptionStatus ?? "")) return;
  const currentLimit = billing.availablePlans?.find((plan) => plan.key === billing.catalogKey)?.parallelTaskLimit;
  return billing.availablePlans?.find((plan) => {
    const canReview = plan.checkoutUnavailable || (plan.checkoutAvailable && Number(plan.priceCents) > 0);
    if (plan.key !== "team" || !plan.perSeat || !canReview) return false;
    if (plan.seatMaximum != null && plan.seatMaximum < minimumSeats) return false;
    if (feature === "members") return true;
    if (feature === "parallelism")
      return currentLimit != null && (plan.parallelTaskLimit == null || plan.parallelTaskLimit > currentLimit);
    return (
      billing.productFeatures != null && !billing.productFeatures[feature] && plan.productFeatures?.includes(feature)
    );
  });
}
