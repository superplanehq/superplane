import { useQuery, type QueryFilters } from "@tanstack/react-query";

import { meDescribeCursorUsage, type MeCursorConnection } from "@/api-client";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { cursorConnectionKey } from "./useCursorConnection";

export function useCursorUsage(
  organizationId: string,
  memberId: string,
  connection?: MeCursorConnection,
  enabled = true,
) {
  return useQuery({
    queryKey: [
      "me",
      organizationId,
      "cursor-usage",
      memberId,
      connection?.status,
      connection?.credentialExpiresAt,
      connection?.credentialRevision,
      connection?.available,
    ],
    enabled: enabled && Boolean(organizationId && memberId && connection),
    queryFn: async ({ signal, client }) => {
      const response = await meDescribeCursorUsage(
        withOrganizationHeader({
          organizationId,
          signal: AbortSignal.any([signal, AbortSignal.timeout(15000)]),
          throwOnError: true as const,
        }),
      );
      if (response.data.planPeriodEnd) {
        // The sidebar and Models can both be loading older snapshots.
        void client.invalidateQueries({ queryKey: cursorConnectionKey(organizationId, memberId) });
        const snapshots: QueryFilters = {
          queryKey: ["factories", organizationId],
          predicate: ({ queryKey }) => queryKey[3] === "cursor-usage",
        };
        await client.cancelQueries(snapshots);
        void client.invalidateQueries(snapshots);
      }
      return response.data;
    },
    retry: false,
    refetchOnWindowFocus: false,
    staleTime: 30000,
    // A new connection can use a different Cursor account.
    gcTime: 0,
  });
}
