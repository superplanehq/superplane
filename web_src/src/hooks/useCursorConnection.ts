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
type SetupSignals = { lifetime?: AbortSignal; visible?: AbortSignal };
type ChangeContext = SetupSignals & {
  previous?: MeCursorConnection;
  signInSuppressed?: boolean;
  key: ReturnType<typeof cursorConnectionKey>;
  write: WriteConnection;
};
type SettledChange = { action: CursorChange; connection?: MeCursorConnection; context?: ChangeContext };
type WriteConnection = (action: CursorChange) => Promise<{ connection: MeCursorConnection }>;

function abandonedStartId(action: CursorChange, connection?: MeCursorConnection) {
  if (action === "disconnect" || action.type !== "start") return;
  if (!connection || (connection.status === "pending" && connection.attemptId === action.attemptId)) {
    return action.attemptId;
  }
}

export const cursorOfflineError = new Error("You are offline. Reconnect and try again.");

function readConnection(response: { data?: { connection?: MeCursorConnection } }) {
  if (!response.data?.connection) throw new Error("Missing Grok Build connection status");
  return response.data.connection;
}

async function waitForReconciliation(reconciliation: Promise<void>, setupLifetime?: AbortSignal) {
  if (!onlineManager.isOnline() || setupLifetime?.aborted) return;
  let unsubscribe = () => {};
  let stopWaiting = () => {};
  try {
    await Promise.race([
      reconciliation,
      new Promise<void>((resolve) => {
        stopWaiting = resolve;
        setupLifetime?.addEventListener("abort", stopWaiting, { once: true });
        unsubscribe = onlineManager.subscribe((online) => {
          if (!online) stopWaiting();
        });
      }),
    ]);
  } finally {
    setupLifetime?.removeEventListener("abort", stopWaiting);
    unsubscribe();
  }
}

export function cursorConnectionKey(organizationId: string, memberId: string) {
  return ["cursor-connection", organizationId, memberId] as const;
}

export function abandonedCursorAttemptKey(organizationId: string, memberId: string) {
  return ["cursor-abandoned-attempt", organizationId, memberId] as const;
}

function clearAbandonedAttempt(client: QueryClient, key: ReturnType<typeof cursorConnectionKey>, attemptId: string) {
  client.setQueryData<string | null>(abandonedCursorAttemptKey(key[1], key[2]), (stored) =>
    stored === attemptId ? null : stored,
  );
}

function abandonedCleanup(
  client: QueryClient,
  key: ReturnType<typeof cursorConnectionKey>,
  writeConnection: WriteConnection,
  attemptId: string,
  { connection, context }: SettledChange,
) {
  return async () => {
    try {
      await writeConnection({ type: "cancel", attemptId });
      clearAbandonedAttempt(client, key, attemptId);
    } catch {
      client.setQueryData(abandonedCursorAttemptKey(key[1], key[2]), attemptId);
      if (connection && client.getQueryData(key) === context?.previous) client.setQueryData(key, connection);
    } finally {
      // Another setup may have started while this Cancel was in flight.
      void client.invalidateQueries({ queryKey: key }, { cancelRefetch: false });
    }
  };
}

const unresolvedStarts = new WeakMap<AbortSignal, { attemptId: string; cancel: () => void }>();

function retainCleanup(lifetime: AbortSignal, attemptId: string, cleanup: () => Promise<void>) {
  const previous = unresolvedStarts.get(lifetime);
  if (previous) lifetime.removeEventListener("abort", previous.cancel);
  const cancel = () => {
    unresolvedStarts.delete(lifetime);
    void cleanup();
  };
  unresolvedStarts.set(lifetime, { attemptId, cancel });
  lifetime.addEventListener("abort", cancel, { once: true });
}

function forgetCleanup(lifetime: AbortSignal, attemptId: string) {
  const unresolved = unresolvedStarts.get(lifetime);
  if (unresolved?.attemptId !== attemptId) return;
  lifetime.removeEventListener("abort", unresolved.cancel);
  unresolvedStarts.delete(lifetime);
}

async function reconcileCursorChange(
  client: QueryClient,
  queryKey: ReturnType<typeof cursorConnectionKey>,
  write: WriteConnection,
  settled: SettledChange,
) {
  const { action, connection, context } = settled;
  const lifetime = context?.lifetime;
  if (connection) acknowledgeCancellation(client, queryKey, action, lifetime);
  const cleanup = bindAbandonedCleanup(client, queryKey, write, settled);
  if (lifetime?.aborted) {
    if (cleanup) await cleanup.run();
    else void client.invalidateQueries({ queryKey });
    return;
  }
  // A status request started before the write may still contain the old attempt.
  await client.cancelQueries({ queryKey });
  if (!connection) await waitForReconciliation(client.invalidateQueries({ queryKey }), lifetime);
  if (lifetime?.aborted) return cleanup?.run();
  if (cleanup) retainPendingCleanup(client, queryKey, settled, cleanup);
  if (connection) {
    refreshModelsForConnection(client, queryKey, connection);
    client.setQueryData(queryKey, connection);
    void client.invalidateQueries({ queryKey });
  }
}

function retainPendingCleanup(
  client: QueryClient,
  key: ReturnType<typeof cursorConnectionKey>,
  { connection, context }: SettledChange,
  { attemptId, run }: { attemptId: string; run: () => Promise<void> },
) {
  if (!context?.lifetime || (connection && !context.signInSuppressed)) return;
  retainCleanup(context.lifetime, attemptId, async () => {
    const latest = client.getQueryData<MeCursorConnection>(key);
    if (!connection || !latest || (latest.status === "pending" && latest.attemptId === attemptId)) await run();
  });
}

function acknowledgeCancellation(
  client: QueryClient,
  key: ReturnType<typeof cursorConnectionKey>,
  action: CursorChange,
  lifetime?: AbortSignal,
) {
  if (action === "disconnect" || action.type !== "cancel") return;
  clearAbandonedAttempt(client, key, action.attemptId);
  if (lifetime) forgetCleanup(lifetime, action.attemptId);
}

function bindAbandonedCleanup(
  client: QueryClient,
  key: ReturnType<typeof cursorConnectionKey>,
  write: WriteConnection,
  settled: SettledChange,
) {
  const attemptId = abandonedStartId(settled.action, settled.connection);
  if (attemptId) return { attemptId, run: abandonedCleanup(client, key, write, attemptId, settled) };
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
  getSetupSignals?: () => SetupSignals,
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
    onMutate: (): ChangeContext => ({
      ...getSetupSignals?.(),
      key: queryKey,
      write: writeConnection,
      previous: queryClient.getQueryData<MeCursorConnection>(queryKey),
    }),
    retry: false,
    onSuccess: ({ connection }, action, context) => {
      if (action === "disconnect" || action.type !== "start" || connection.status !== "pending") return;
      const visible = !getSetupSignals || (context?.visible && !context.visible.aborted);
      const loginUrl =
        connection.available && visible && canOpenSignIn?.() !== false && cursorLoginUrl(connection.loginUrl);
      if (loginUrl) window.open(loginUrl, "_blank", "noopener,noreferrer");
      else if (context) context.signInSuppressed = true;
    },
    onSettled: (result, error, action, context) => {
      if (!context || error === cursorOfflineError) return;
      return reconcileCursorChange(queryClient, context.key, context.write, {
        action,
        connection: result?.connection,
        context,
      });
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
