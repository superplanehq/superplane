import { useContext } from "react";
import { AccountContext } from "@/contexts/accountContextState";
import { usePermissions } from "@/contexts/usePermissions";
import { useCursorConnection } from "./useCursorConnection";

export function useCursorConnectionSetup(organizationId: string, open: boolean) {
  const { currentUserId } = usePermissions();
  const support = useContext(AccountContext)?.account?.support_session?.active;
  const { query, change, refresh } = useCursorConnection(organizationId, currentUserId ?? "", open && !support);
  const cancelSetup = async () => {
    if (!open || support || !currentUserId) return true;
    // Leave a sign-in started in another tab or in account settings alone.
    const started = change.data;
    const active = query.data;
    if (
      started?.status !== "pending" ||
      active?.status !== "pending" ||
      started.attemptExpiresAt !== active.attemptExpiresAt
    )
      return true;
    try {
      await change.mutateAsync("cancel");
      return true;
    } catch {
      // The sign-in form displays the mutation error and lets the user retry.
      return false;
    }
  };
  return { currentUserId, support, query, change, refresh, cancelSetup };
}
