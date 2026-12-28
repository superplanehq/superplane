import { useEffect, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useLocation, useNavigate, useParams } from "react-router";
import { Button } from "@/components/ui/button";
import { usePermissions } from "@/contexts/usePermissions";
import {
  organizationBillingQueryKey,
  invalidateOrganizationModelAccess,
  syncOrganizationBilling,
} from "@/hooks/useOrganizationBilling";
import { forgetTeamCheckout, pendingTeamCheckout } from "./teamCheckoutReturn";

export function TeamUpgradeReturn({ organizationId }: { organizationId: string }) {
  const { organizationId: routeId } = useParams();
  const { pathname, search } = useLocation();
  const navigate = useNavigate();
  const client = useQueryClient();
  const permissions = usePermissions();
  const canSync = permissions.canAct("org", "update");
  const [retry, setRetry] = useState(0);
  const [incomplete, setIncomplete] = useState(false);
  useEffect(() => {
    const params = new URLSearchParams(search);
    if (!organizationId || !canSync || params.get("subscribed") !== "1") return;
    const checkoutId = params.get("checkout_id");
    const key = routeId && pendingTeamCheckout(routeId, checkoutId) ? routeId : organizationId;
    const pending = pendingTeamCheckout(key, checkoutId);
    if (!pending && !params.has("team_action")) return;
    let stopped = false;
    let timer: ReturnType<typeof setTimeout>;
    const deadline = Date.now() + 30000;
    async function refresh() {
      try {
        const billing = await syncOrganizationBilling(organizationId, client);
        if (stopped) return;
        const rightPlan = pending ? billing.catalogKey === pending.plan : billing.catalogKey === "team";
        if (rightPlan && ["active", "trialing"].includes(billing.polarSubscriptionStatus ?? "")) {
          // Routes can use the slug while billing reconciles the organization's UUID.
          if (routeId && routeId !== organizationId) {
            client.setQueryData(organizationBillingQueryKey(routeId), billing);
            await invalidateOrganizationModelAccess(client, routeId);
          }
          await client.invalidateQueries({
            predicate: ({ queryKey }) =>
              (queryKey[0] === "organization" && (queryKey[2] === organizationId || queryKey[2] === routeId)) ||
              (queryKey[0] === "me" && (queryKey[1] === organizationId || queryKey[1] === routeId)),
          });
          if (stopped) return;
          if (pending) forgetTeamCheckout(key);
          params.delete("subscribed");
          params.delete("checkout_id");
          navigate(pending?.path ?? pathname + "?" + params.toString(), { replace: true });
          return;
        }
      } catch {
        // The webhook and the Polar synchronization may complete after the browser returns.
      }
      if (stopped) return;
      if (Date.now() >= deadline) setIncomplete(true);
      else timer = setTimeout(refresh, 2000);
    }
    void refresh();
    return () => {
      stopped = true;
      clearTimeout(timer);
    };
  }, [organizationId, routeId, canSync, pathname, search, client, navigate, retry]);
  if (!incomplete || new URLSearchParams(search).get("subscribed") !== "1") return null;
  return (
    <div role="status" className="flex items-center justify-center gap-3 p-3 text-sm">
      Your Team subscription has not been confirmed yet.
      <Button
        type="button"
        size="sm"
        variant="outline"
        onClick={() => {
          setIncomplete(false);
          setRetry(retry + 1);
        }}
      >
        Check subscription
      </Button>
    </div>
  );
}
