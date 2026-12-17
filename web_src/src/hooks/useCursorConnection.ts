import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";

import {
  meCancelCursorConnection,
  meDescribeCursorConnection,
  meDisconnectCursorConnection,
  meStartCursorConnection,
  meRefreshCursorModels,
  type MeCursorConnection,
} from "@/api-client";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";

import { invalidateCursorModels } from "./workspaceModelQueries";

export function cursorLoginUrl(value: string | undefined) {
  if (!value || !URL.canParse(value)) return undefined;
  const url = new URL(value);
  return url.protocol === "https:" && !url.username && !url.password ? value : undefined;
}

type CursorAction = "start" | "cancel" | "disconnect";

function readConnection(response: { data?: { connection?: MeCursorConnection } }) {
  if (!response.data?.connection) throw new Error("Missing Grok Build connection status");
  return response.data.connection;
}

export function cursorConnectionKey(organizationId: string, memberId: string) {
  return ["cursor-connection", organizationId, memberId] as const;
}

function refreshModelsForConnection(
  client: QueryClient,
  key: ReturnType<typeof cursorConnectionKey>,
  connection: MeCursorConnection,
) {
  const previous = client.getQueryData<MeCursorConnection>(key);
  if (!previous) return;
  // A reconnect in another tab can replace the account without a visible status change.
  if (
    previous.status !== connection.status ||
    previous.credentialExpiresAt !== connection.credentialExpiresAt ||
    previous.available !== connection.available
  ) {
    void invalidateCursorModels(client, key[1]);
  }
}

export function useCursorStatus(
  organizationId: string,
  memberId: string,
  enabled: boolean,
  mode: "navigation" | "manage",
) {
  return useQuery({
    queryKey: cursorConnectionKey(organizationId, memberId),
    enabled: enabled && Boolean(organizationId && memberId),
    queryFn: async ({ signal, client, queryKey }) => {
      const connection = readConnection(
        await meDescribeCursorConnection(
          withOrganizationHeader({
            organizationId,
            signal: AbortSignal.any([signal, AbortSignal.timeout(15000)]),
            throwOnError: true as const,
          }),
        ),
      );
      refreshModelsForConnection(client, queryKey, connection);
      return connection;
    },
    retry: 1,
    staleTime: mode === "navigation" ? 60000 : 0,
    refetchInterval: ({ state }) =>
      mode === "manage" && state.status !== "error" && state.data?.status === "pending" ? 2000 : false,
  });
}

export function useCursorConnection(organizationId: string, memberId: string, enabled = true) {
  const queryClient = useQueryClient();
  const queryKey = cursorConnectionKey(organizationId, memberId);
  const query = useCursorStatus(organizationId, memberId, enabled, "manage");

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
    onSuccess: (connection, action) => {
      if (action !== "start" || connection.status !== "pending") return;
      const loginUrl = cursorLoginUrl(connection.loginUrl);
      if (loginUrl) window.open(loginUrl, "_blank", "noopener,noreferrer");
    },
    onSettled: async (connection) => {
      // A status request started before the write may still contain the old attempt.
      await queryClient.cancelQueries({ queryKey });
      if (connection) {
        refreshModelsForConnection(queryClient, queryKey, connection);
        queryClient.setQueryData(queryKey, connection);
        void queryClient.invalidateQueries({ queryKey });
        return;
      }
      // A missing response does not mean the write failed. Reconcile before another action.
      await queryClient.invalidateQueries({ queryKey });
    },
  });

  const refresh = useMutation({
    mutationFn: async () => {
      const response = await meRefreshCursorModels(
        withOrganizationHeader({
          organizationId,
          body: {},
          signal: AbortSignal.timeout(20000),
          throwOnError: true as const,
        }),
      );
      if (!response.data?.status) throw new Error("Missing Grok Build refresh status");
      return response.data;
    },
    retry: false,
    onSettled: async () => {
      await Promise.all([
        invalidateCursorModels(queryClient, organizationId),
        queryClient.invalidateQueries({ queryKey }),
      ]);
    },
  });

  return { query, change, refresh };
}
