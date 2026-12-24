import { useRef, useState, type ReactNode } from "react";
import { useLocation } from "react-router";
import type { OrganizationsBillingPlanOption, OrganizationsDescribeOrganizationBillingResponse } from "@/api-client";
import { organizationsSelectBillingPlan } from "@/api-client";
import { Button } from "@/components/ui/button";
import { TeamUpgradeDialog } from "./TeamUpgradeDialog";
import { usePermissions } from "@/contexts/usePermissions";
import { useTeamUpgradePlan, type TeamUpgradeFeature } from "@/hooks/useTeamUpgradePlan";
import { useRefreshBillingPlanPrice } from "@/hooks/useRefreshBillingPlanPrice";
import { getApiErrorMessage } from "@/lib/errors";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { BILLING_CHECKOUT_PENDING_COPY } from "@/pages/factories/lib/billingPlans";
import { rememberTeamCheckout, teamUpgradeReturnPath } from "./teamCheckoutReturn";

const offers = {
  members: [
    "Invite another member with Team",
    "Choose enough seats for your current members, pending invitations, and the new member.",
  ],
  byo_key: ["Connect your API key with Team", "Use your organization's provider credentials to run agents."],
  parallelism: [
    "Run more tasks at once with Team",
    "Your queued tasks start automatically when capacity becomes available.",
  ],
} as const;

type TeamUpgradeActionProps = {
  organizationId: string;
  feature: TeamUpgradeFeature;
  label: string;
  resumeAction?: string;
  onCheckoutStart?: () => void;
  fallback?: ReactNode;
  seatsForInvitation?: number;
};

export function TeamUpgradeAction(props: TeamUpgradeActionProps) {
  const { billing, plan, minimumSeats, refetch } = useTeamUpgradePlan(
    props.organizationId,
    props.feature,
    props.seatsForInvitation,
  );
  if (!plan || !billing) return props.fallback ?? null;
  return <TeamCheckoutOffer {...props} plan={plan} billing={billing} minimumSeats={minimumSeats} refetch={refetch} />;
}

function TeamCheckoutOffer({
  organizationId,
  feature,
  label,
  resumeAction = feature,
  onCheckoutStart,
  plan,
  billing,
  minimumSeats,
  refetch,
}: TeamUpgradeActionProps & {
  plan: OrganizationsBillingPlanOption;
  billing: OrganizationsDescribeOrganizationBillingResponse;
  minimumSeats: number;
  refetch: () => Promise<unknown>;
}) {
  const { canAct, isLoading } = usePermissions();
  const location = useLocation();
  const [open, setOpen] = useState(false);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const priceCheck = useRefreshBillingPlanPrice(organizationId);
  const submitting = useRef(false);
  const checkoutPending = billing.subscriptionCheckoutPending === true;
  if (isLoading) return null;
  if (!canAct("org", "update"))
    return <p className="text-sm text-muted-foreground">Ask a billing manager to upgrade to Team.</p>;
  const [title, description] = offers[feature];
  const destination = teamUpgradeReturnPath(location.pathname + location.search, resumeAction);
  const checkout = async (seats: number) => {
    if (submitting.current || checkoutPending || plan.checkoutUnavailable) return;
    submitting.current = true;
    setBusy(true);
    setError("");
    try {
      const response = await organizationsSelectBillingPlan(
        withOrganizationHeader({
          organizationId,
          path: { id: organizationId },
          body: { planKey: plan.key, seats, expectedPriceCents: plan.priceCents, returnPath: destination },
        }),
      );
      if (response.data?.checkoutPending) throw new Error(BILLING_CHECKOUT_PENDING_COPY);
      if (!response.data?.checkoutUrl) throw new Error("Could not open Team checkout. Try again.");
      onCheckoutStart?.();
      rememberTeamCheckout(organizationId, destination, plan.key!, response.data.checkoutId);
      window.location.assign(response.data.checkoutUrl);
    } catch (cause) {
      setError(getApiErrorMessage(cause, "Could not open Team checkout. Try again."));
      await refetch().catch(() => undefined);
      submitting.current = false;
      setBusy(false);
    }
  };
  return (
    <>
      <Button
        type="button"
        variant="link"
        size="sm"
        className="pointer-events-auto h-auto p-0"
        onClick={() => {
          setError("");
          priceCheck.reset();
          setOpen(true);
        }}
      >
        {label}
      </Button>
      {open && billing.occupiedSeats != null && (
        <TeamUpgradeDialog
          title={title}
          description={
            feature === "parallelism"
              ? (plan.parallelTaskLimit == null
                  ? "Team removes this plan's task limit. "
                  : `Team runs up to ${plan.parallelTaskLimit} tasks at once. `) + description
              : description
          }
          plan={plan}
          occupied={billing.occupiedSeats}
          pending={billing.pendingInvitationSeats ?? 0}
          minimumSeats={minimumSeats}
          busy={busy || priceCheck.isPending}
          checkoutPending={checkoutPending}
          error={
            checkoutPending
              ? BILLING_CHECKOUT_PENDING_COPY
              : priceCheck.error
                ? getApiErrorMessage(priceCheck.error, "Could not check the plan price.")
                : error
          }
          onCheckPrice={() => {
            if (!plan.key) return;
            setError("");
            priceCheck.mutate(plan.key);
          }}
          onClose={() => setOpen(false)}
          onCheckout={checkout}
        />
      )}
    </>
  );
}
