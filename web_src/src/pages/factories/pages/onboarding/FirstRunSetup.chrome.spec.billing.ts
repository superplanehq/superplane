import { vi } from "bun:test";
import type { OrganizationsBillingPlanOption } from "@/api-client";

export const defaultBillingState = {
  enabled: false,
  planActive: false,
  hasPaymentMethod: false,
  catalogKey: "",
  lookup: "ready" as "ready" | "failed" | "retrying",
};
export const billingState: typeof defaultBillingState & { availablePlans?: OrganizationsBillingPlanOption[] } = {
  ...defaultBillingState,
};
const billingData = () => ({
  billingEnabled: billingState.enabled,
  availablePlans: billingState.availablePlans,
  productFeatures: { byo_key: true },
  planCategory: billingState.planActive ? "paid" : "none",
  creditPurchaseAllowed: billingState.planActive,
  catalogKey: billingState.catalogKey,
  hasPaymentMethod: billingState.hasPaymentMethod,
});
export const refetchBilling = vi.fn(async () => ({ data: billingData() }));
vi.mock("@/hooks/useOrganizationBilling", () => ({
  organizationBillingQueryKey: (id: string) => ["organizations", id, "billing"],
  useOrganizationBilling: () => ({
    data: billingState.lookup === "ready" ? billingData() : undefined,
    isPending: billingState.lookup === "retrying",
    isSuccess: billingState.lookup === "ready",
    isError: billingState.lookup === "failed",
    isFetching: billingState.lookup === "retrying",
    refetch: refetchBilling,
  }),
}));
