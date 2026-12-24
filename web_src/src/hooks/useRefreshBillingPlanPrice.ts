import { useMutation, useQueryClient } from "@tanstack/react-query";
import { organizationsSyncOrganizationBilling } from "@/api-client";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { organizationBillingQueryKey } from "./useOrganizationBilling";

export function useRefreshBillingPlanPrice(organizationId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    retry: false,
    mutationFn: async (planKey: string) => {
      const response = await organizationsSyncOrganizationBilling(
        withOrganizationHeader({
          organizationId,
          path: { id: organizationId },
          body: { refreshPlanPriceKey: planKey },
        }),
      );
      if (!response.data) throw new Error("Could not check the plan price. Try again.");
      const queryKey = organizationBillingQueryKey(organizationId);
      await queryClient.cancelQueries({ queryKey });
      queryClient.setQueryData(queryKey, response.data);
    },
  });
}
