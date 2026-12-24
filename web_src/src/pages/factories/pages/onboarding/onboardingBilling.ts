import type { OrganizationsDescribeOrganizationBillingResponse } from "@/api-client";

export function onboardingBillingError(
  billing: OrganizationsDescribeOrganizationBillingResponse | undefined,
): string | null {
  if (!billing) return "SuperPlane could not verify billing. Try again.";
  if (!billing.billingEnabled) return null;
  if (billing.planCategory !== "paid") return "Set up billing before you finish workspace setup.";
  if (billing.requirePaymentMethod && !billing.hasPaymentMethod)
    return "Add a payment method before you complete workspace setup.";
  return null;
}
