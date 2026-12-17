import { onlineManager, useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";

import {
  meCancelCursorConnection,
  meDescribeCursorConnection,
  meDisconnectCursorConnection,
  meStartCursorConnection,
  meRefreshCursorModels,
  type MeCursorConnection,
} from "@/api-client";
import { getApiErrorMessage, getApiErrorReason } from "@/lib/errors";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";

import { invalidateCursorModels } from "./workspaceModelQueries";

export function cursorLoginUrl(value: string | undefined) {
  if (!value || !URL.canParse(value)) return undefined;
  const url = new URL(value);
  return url.protocol === "https:" && !url.username && !url.password ? value : undefined;
}

export function newCursorAttemptId() {
  const random = crypto.randomUUID();
  // UUIDv7 uses the first 48 bits for the Unix timestamp in milliseconds.
  const timestamp = Date.now().toString(16).padStart(12, "0");
  return `${timestamp.slice(0, 8)}-${timestamp.slice(8)}-7${random.slice(15)}`;
}

export function cursorSignInErrorMessage(error: unknown, fallback: string) {
  if (error === cursorOfflineError) return cursorOfflineError.message;
  switch (getApiErrorReason(error)) {
    case "CURSOR_ATTEMPT_ID_EXPIRED":
    case "CURSOR_ATTEMPT_ID_FUTURE":
    case "CURSOR_ATTEMPT_ID_LIMIT":
      return getApiErrorMessage(error, fallback);
    default:
      return fallback;
  }
}

type CursorChange = "disconnect" | { type: "start" | "cancel"; attemptId: string };

export const cursorOfflineError = new Error("You are offline. Reconnect and try again.");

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
    previous.credentialRevision !== connection.credentialRevision ||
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

export function useCursorConnection(
  organizationId: string,
  memberId: string,
  enabled = true,
  canOpenSignIn?: () => boolean,
  isSetupUnmounted?: () => boolean,
) {
  const queryClient = useQueryClient();
  const queryKey = cursorConnectionKey(organizationId, memberId);
  const query = useCursorStatus(organizationId, memberId, enabled, "manage");

  const writeConnection = async (action: CursorChange) => {
    if (!onlineManager.isOnline()) throw cursorOfflineError;
    const options = withOrganizationHeader({
      organizationId,
      signal: AbortSignal.timeout(15000),
      throwOnError: true as const,
    });
    if (action === "disconnect") return { connection: readConnection(await meDisconnectCursorConnection(options)) };
    const operation = action.type === "start" ? meStartCursorConnection : meCancelCursorConnection;
    const response = await operation({ ...options, body: { attemptId: action.attemptId } });
    return { connection: readConnection(response) };
  };
  const change = useMutation({
    mutationKey: queryKey,
    // Connection changes must not run later when the browser reconnects.
    networkMode: "always",
    mutationFn: writeConnection,
    retry: false,
    onSuccess: ({ connection }, action) => {
      if (
        action === "disconnect" ||
        action.type !== "start" ||
        connection.status !== "pending" ||
        !connection.available ||
        canOpenSignIn?.() === false
      )
        return;
      const loginUrl = cursorLoginUrl(connection.loginUrl);
      if (loginUrl) window.open(loginUrl, "_blank", "noopener,noreferrer");
    },
    onSettled: async (result, error, action) => {
      if (error === cursorOfflineError) return;
      let connection = result?.connection;
      if (
        action !== "disconnect" &&
        action.type === "start" &&
        isSetupUnmounted?.() &&
        (connection ? connection.status === "pending" && connection.attemptId === action.attemptId : true)
      ) {
        // Even if Start lost its response, Cancel targets only this attempt ID.
        connection = (await writeConnection({ type: "cancel", attemptId: action.attemptId }).catch(() => undefined))
          ?.connection;
      }
      // A status request started before the write may still contain the old attempt.
      await queryClient.cancelQueries({ queryKey });
      if (connection) {
        refreshModelsForConnection(queryClient, queryKey, connection);
        queryClient.setQueryData(queryKey, connection);
        void queryClient.invalidateQueries({ queryKey });
        return;
      }
      // Reconcile a lost response, but do not block dismissal on a paused status retry.
      const reconciliation = queryClient.invalidateQueries({ queryKey });
      if (!onlineManager.isOnline()) return;
      let unsubscribe = () => {};
      try {
        await Promise.race([
          reconciliation,
          new Promise<void>((resolve) => {
            unsubscribe = onlineManager.subscribe((online) => {
              if (!online) resolve();
            });
          }),
        ]);
      } finally {
        unsubscribe();
      }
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

  const busyAction: "disconnect" | "start" | "cancel" | undefined = change.isPending
    ? change.variables === "disconnect"
      ? "disconnect"
      : change.variables?.type
    : undefined;
  return { query, change, refresh, busyAction };
}
