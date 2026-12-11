import { useEffect, useRef } from "react";
import { claudeConnectionReady, type ClaudeConnection } from "./useClaudeConnection";

export function useClaudeConnectionSetup(
  claude: ClaudeConnection,
  open: boolean,
  onConnected?: () => void | Promise<void>,
) {
  const ready = claudeConnectionReady(claude.query.data);
  const busy = claude.cancel.isPending || claude.start.isPending || claude.submitCode.isPending;
  const completed = useRef(false);
  useEffect(() => {
    if (!open) {
      completed.current = false;
      return;
    }
    if (ready && !claude.query.isFetching && !busy && onConnected && !completed.current) {
      completed.current = true;
      void onConnected();
    }
  }, [open, ready, claude.query.isFetching, busy, onConnected]);

  const cancelSetup = async () => {
    if (busy) return false;
    if (claude.query.data?.status !== "pending") return true;
    try {
      await claude.cancel.mutateAsync();
      return true;
    } catch {
      // The mutation shows the failure. Keep sign-in open so the member can retry.
      return false;
    }
  };
  return { ready, busy, cancelSetup };
}
