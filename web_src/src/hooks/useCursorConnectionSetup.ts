import { useContext, useState } from "react";
import { AccountContext } from "@/contexts/accountContextState";
import { usePermissions } from "@/contexts/usePermissions";
import { getApiErrorReason } from "@/lib/errors";
import { useCursorConnection } from "./useCursorConnection";

function localAttemptToCancel(
  change: ReturnType<typeof useCursorConnection>["change"],
  action: ReturnType<typeof useCursorConnection>["change"]["variables"],
) {
  if (typeof action !== "object") return;
  const { type, attemptId } = action;
  if (type === "cancel") return attemptId;
  if (getApiErrorReason(change.error) === "CURSOR_ATTEMPT_ID_FUTURE") return;
  if (change.data && change.data.connection.attemptId !== attemptId) return;
  return attemptId;
}

function scopedCursorAction(
  change: ReturnType<typeof useCursorConnection>["change"],
  organizationId: string,
  memberId?: string,
) {
  const { context, variables } = change;
  return context && context.organizationId === organizationId && context.memberId === memberId ? variables : undefined;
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

export function useCursorConnectionSetup(organizationId: string, open: boolean, cancelResumedSignIn = false) {
  const { currentUserId } = usePermissions();
  const support = useContext(AccountContext)?.account?.support_session?.active;
  const enabled = open && !support;
  const { query, change, refresh } = useCursorConnection(organizationId, currentUserId ?? "", enabled);
  const resumeScope = cancelResumedSignIn && enabled && currentUserId ? `${organizationId}:${currentUserId}` : "";
  const { pendingId, resumedId, opening } = useResumedCursorAttempt(resumeScope, query);

  const action = scopedCursorAction(change, organizationId, currentUserId);
  const retryingCancellation = typeof action === "object" && action.type === "cancel";
  const attemptId = localAttemptToCancel(change, action) ?? resumedId;
  const canCancelPendingAttempt = Boolean(attemptId && pendingId === attemptId);
  const cancelSetup = async () => {
    if (!enabled || !currentUserId) return true;
    // Send the ID even if Start failed before the status read could confirm it.
    // The server leaves any other pending attempt alone.
    if (!attemptId) {
      change.reset();
      return true;
    }
    try {
      await change.mutateAsync({ type: "cancel", attemptId });
      change.reset();
      return true;
    } catch {
      // The sign-in form displays the mutation error and lets the user retry.
      return false;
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
