import { useCallback, useContext, useLayoutEffect, useRef, useState } from "react";
import { skipToken, useQuery, useQueryClient } from "@tanstack/react-query";
import type { MeCursorConnection } from "@/api-client";
import { AccountContext } from "@/contexts/accountContextState";
import { usePermissions } from "@/contexts/usePermissions";
import {
  abandonedCursorAttemptKey,
  cursorConnectionKey,
  cursorStartRejected,
  type CursorSetupSession,
  useCursorConnection,
} from "./useCursorConnection";

function localAttemptToCancel(
  change: ReturnType<typeof useCursorConnection>["change"],
  action: ReturnType<typeof useCursorConnection>["change"]["variables"],
) {
  if (typeof action !== "object") return;
  const { type, attemptId } = action;
  if (type === "cancel") return attemptId;
  if (cursorStartRejected(change.error)) return;
  if (change.data && change.data.connection.attemptId !== attemptId) return;
  return attemptId;
}

function scopedCursorAction(
  change: ReturnType<typeof useCursorConnection>["change"],
  organizationId: string,
  memberId: string,
) {
  const { context, variables } = change;
  return context?.key[1] === organizationId && context.key[2] === memberId ? variables : undefined;
}

function isCursorCancellation(action: ReturnType<typeof scopedCursorAction>) {
  return typeof action === "object" && action.type === "cancel";
}

function pausePendingAttemptCleanup(session: CursorSetupSession | undefined, attemptId: string) {
  const pending = session?.pending;
  if (!session || pending?.attemptId !== attemptId) return;
  session.pending = undefined;
  return () => {
    if (session.signal.aborted) {
      void pending.cancel();
      return;
    }
    session.pending = pending;
  };
}

function useSetupSignals(scope: string, visible: boolean) {
  const session = useRef<CursorSetupSession | undefined>(undefined);
  const visibility = useRef<AbortSignal | undefined>(undefined);
  useLayoutEffect(() => {
    const controller = new AbortController();
    const current: CursorSetupSession = { signal: controller.signal };
    session.current = current;
    return () => {
      controller.abort();
      void current.pending?.cancel();
    };
  }, [scope]);
  // Revoking access hides the sign-in step while its dialog still owns cancellation.
  useLayoutEffect(() => {
    if (!visible) return;
    const controller = new AbortController();
    visibility.current = controller.signal;
    return () => controller.abort();
  }, [scope, visible]);
  return useCallback(() => ({ session: session.current, visible: visibility.current }), []);
}

function useAbandonedAttempt(organizationId: string, memberId: string, pendingId?: string) {
  const { data } = useQuery<string | null>({
    queryKey: abandonedCursorAttemptKey(organizationId, memberId),
    queryFn: skipToken,
  });
  return pendingId === data ? pendingId : undefined;
}

function useResumedCursorAttempt(
  setupScope: string,
  query: ReturnType<typeof useCursorConnection>["query"],
  canResumeSignIn: boolean,
) {
  const scope = canResumeSignIn ? setupScope : "";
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
  visible = open,
) {
  const { currentUserId } = usePermissions();
  const queryClient = useQueryClient();
  const support = useContext(AccountContext)?.account?.support_session?.active;
  const enabled = open && !support;
  const memberId = currentUserId ?? "";
  const scope = JSON.stringify([organizationId, memberId]);
  const getSignals = useSetupSignals(scope, visible && !support);
  const { query, change, refresh } = useCursorConnection(organizationId, memberId, enabled, canOpenSignIn, getSignals);
  const connected = query.data?.status === "ready";
  useLayoutEffect(() => {
    const { session } = getSignals();
    if (connected && session) session.pending = undefined;
  }, [connected, getSignals]);
  const canResumeSignIn = cancelResumedSignIn && enabled && Boolean(memberId);
  const { pendingId, resumedId, opening } = useResumedCursorAttempt(scope, query, canResumeSignIn);
  const abandonedId = useAbandonedAttempt(organizationId, memberId, pendingId);
  const cancelling = useRef(false);

  const action = scopedCursorAction(change, organizationId, memberId);
  const attemptId = localAttemptToCancel(change, action) ?? resumedId ?? abandonedId;
  const canCancelPendingAttempt = Boolean(attemptId && pendingId === attemptId);
  const isReady = () =>
    queryClient.getQueryData<MeCursorConnection>(cursorConnectionKey(organizationId, memberId))?.status === "ready";
  const cancelSetup = async () => {
    if (cancelling.current || change.isPending) return false;
    if (!enabled || !currentUserId) return true;
    // Send the ID even if Start failed before the status read could confirm it.
    // The server leaves any other pending attempt alone.
    if (isReady() || !attemptId) {
      change.reset();
      return true;
    }
    const resumeCleanup = pausePendingAttemptCleanup(getSignals().session, attemptId);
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
      resumeCleanup?.();
      // The sign-in form displays the mutation error and lets the user retry.
      return false;
    } finally {
      cancelling.current = false;
    }
  };
  const leaveWithoutCanceling = () => {
    const { session } = getSignals();
    if (session && session.pending?.attemptId === attemptId) session.pending = undefined;
    change.reset();
  };
  return {
    currentUserId,
    support,
    query,
    change,
    refresh,
    cancelSetup,
    leaveWithoutCanceling,
    canCancelPendingAttempt,
    retryingCancellation: isCursorCancellation(action),
    opening,
  };
}
