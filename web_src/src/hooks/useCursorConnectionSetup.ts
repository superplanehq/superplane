import { useContext, useLayoutEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import type { MeCursorConnection } from "@/api-client";
import { AccountContext } from "@/contexts/accountContextState";
import { usePermissions } from "@/contexts/usePermissions";
import { getApiErrorReason } from "@/lib/errors";
import { cursorConnectionKey, cursorOfflineError, useCursorConnection } from "./useCursorConnection";

function localAttemptToCancel(change: ReturnType<typeof useCursorConnection>["change"]) {
  if (typeof change.variables !== "object") return;
  const { type, attemptId } = change.variables;
  if (type === "cancel") return attemptId;
  if (change.error === cursorOfflineError) return;
  if (getApiErrorReason(change.error) === "CURSOR_ATTEMPT_ID_FUTURE") return;
  if (change.data && change.data.connection.attemptId !== attemptId) return;
  return attemptId;
}

function useResumedCursorAttempt(scope: string, query: ReturnType<typeof useCursorConnection>["query"]) {
  const [resumed, setResumed] = useState<{ scope: string; attemptId?: string }>();
  const pendingId = query.data?.status === "pending" ? query.data.attemptId : undefined;
  // Capture the first status for this setup, even when it has no pending attempt.
  if (resumed && resumed.scope !== scope) setResumed(undefined);
  else if (scope && !resumed && query.isFetchedAfterMount && query.isSuccess)
    setResumed({ scope, attemptId: pendingId });
  return {
    pendingId,
    resumedId: resumed?.scope === scope && resumed.attemptId === pendingId ? pendingId : undefined,
    opening: Boolean(scope) && !query.isFetchedAfterMount,
  };
}

export function useCursorConnectionSetup(
  organizationId: string,
  open: boolean,
  cancelResumedSignIn = false,
  canOpenSignIn?: () => boolean,
) {
  const { currentUserId } = usePermissions();
  const queryClient = useQueryClient();
  const support = useContext(AccountContext)?.account?.support_session?.active;
  const enabled = open && !support;
  const lifetime = useRef<AbortSignal>(null);
  useLayoutEffect(() => {
    const controller = new AbortController();
    lifetime.current = controller.signal;
    return () => controller.abort();
  }, []);
  const { query, change, refresh } = useCursorConnection(
    organizationId,
    currentUserId ?? "",
    enabled,
    canOpenSignIn,
    () => lifetime.current ?? undefined,
  );
  const resumeScope = cancelResumedSignIn && enabled && currentUserId ? `${organizationId}:${currentUserId}` : "";
  const { pendingId, resumedId, opening } = useResumedCursorAttempt(resumeScope, query);
  const cancelling = useRef(false);

  const action = change.variables;
  const retryingCancellation = typeof action === "object" && action.type === "cancel";
  const attemptId = localAttemptToCancel(change) ?? resumedId;
  const canCancelPendingAttempt = Boolean(attemptId && pendingId === attemptId);
  const isReady = () =>
    queryClient.getQueryData<MeCursorConnection>(cursorConnectionKey(organizationId, currentUserId ?? ""))?.status ===
    "ready";
  const cancelSetup = async () => {
    if (cancelling.current || change.isPending) return false;
    if (!enabled || !currentUserId) return true;
    // Send the ID even if Start failed before the status read could confirm it.
    // The server leaves any other pending attempt alone.
    if (isReady() || !attemptId) {
      change.reset();
      return true;
    }
    cancelling.current = true;
    try {
      await change.mutateAsync({ type: "cancel", attemptId });
      change.reset();
      return true;
    } catch {
      if (isReady()) {
        change.reset();
        return true;
      }
      // The sign-in form displays the mutation error and lets the user retry.
      return false;
    } finally {
      cancelling.current = false;
    }
  };
  return {
    currentUserId,
    support,
    query,
    change,
    refresh,
    cancelSetup,
    canCancelPendingAttempt,
    retryingCancellation,
    opening,
  };
}
