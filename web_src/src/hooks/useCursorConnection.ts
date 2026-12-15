import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import {
  meCancelCursorConnection,
  meDescribeCursorConnection,
  meDisconnectCursorConnection,
  meStartCursorConnection,
  type MeCursorConnection,
} from "@/api-client";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";

type CursorAction = "start" | "cancel" | "disconnect";

function readConnection(response: { data?: { connection?: MeCursorConnection } }) {
  if (!response.data?.connection) throw new Error("Missing Cursor connection status");
  return response.data.connection;
}

export function useCursorConnection(organizationId: string, memberId: string, enabled = true) {
  const queryClient = useQueryClient();
  // Sibling workspaces share this status. Workspace model queries do not consume Cursor yet.
  const queryKey = ["cursor-connection", organizationId, memberId] as const;
  const query = useQuery({
    queryKey,
    enabled: enabled && Boolean(organizationId && memberId),
    queryFn: async ({ signal }) =>
      readConnection(
        await meDescribeCursorConnection(
          withOrganizationHeader({
            organizationId,
            signal: AbortSignal.any([signal, AbortSignal.timeout(15000)]),
            throwOnError: true as const,
          }),
        ),
      ),
    retry: 1,
    refetchOnMount: "always",
    refetchOnWindowFocus: "always",
    refetchInterval: ({ state }) => (state.status !== "error" && state.data?.status === "pending" ? 2000 : false),
  });

  const change = useMutation({
    mutationFn: async (action: CursorAction) => {
      const options = withOrganizationHeader({
        organizationId,
        signal: AbortSignal.timeout(15000),
        throwOnError: true as const,
      });
      if (action === "disconnect") return readConnection(await meDisconnectCursorConnection(options));
      const operation = action === "start" ? meStartCursorConnection : meCancelCursorConnection;
      return readConnection(await operation({ ...options, body: {} }));
    },
    retry: false,
    onSettled: async (connection) => {
      // A status request started before the write may still contain the old attempt.
      await queryClient.cancelQueries({ queryKey });
      if (connection) {
        queryClient.setQueryData(queryKey, connection);
        void queryClient.invalidateQueries({ queryKey });
        return;
      }
      // A missing response does not mean the write failed. Reconcile before another action.
      await queryClient.invalidateQueries({ queryKey });
    },
  });

  return { query, change };
}
