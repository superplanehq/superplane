import { useRef, useState, type ReactNode } from "react";
import { useLocation } from "react-router";
import type { OrganizationsBillingPlanOption, OrganizationsDescribeOrganizationBillingResponse } from "@/api-client";
import { organizationsSelectBillingPlan } from "@/api-client";
import { Button } from "@/components/ui/button";
import { TeamUpgradeDialog } from "./TeamUpgradeDialog";
import { usePermissions } from "@/contexts/usePermissions";
import { useTeamUpgradePlan, type TeamUpgradeFeature } from "@/hooks/useTeamUpgradePlan";
import { getApiErrorMessage } from "@/lib/errors";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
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
  budgets: ["Set a spend limit with Team", "Limit hosted usage in a workspace."],
  own_machines: ["Connect your machines with Team", "Run tasks on machines your organization manages."],
  custom_roles: ["Create a custom role with Team", "Choose which permissions to give a role."],
  groups: ["Manage groups with Team", "Organize members into groups."],
} as const;

type TeamUpgradeActionProps = {
  organizationId: string;
  feature: TeamUpgradeFeature;
  label: string;
  resumeAction?: string;
  returnPath?: string;
  onCheckoutStart?: () => void;
  fallback?: ReactNode;
  seatsForInvitation?: number;
};

export function TeamUpgradeAction(props: TeamUpgradeActionProps) {
  const { billing, plan, minimumSeats } = useTeamUpgradePlan(
    props.organizationId,
    props.feature,
    props.seatsForInvitation,
  );
  if (!plan || !billing) return props.fallback ?? null;
  return <TeamCheckoutOffer {...props} plan={plan} billing={billing} minimumSeats={minimumSeats} />;
}

function TeamCheckoutOffer({
  organizationId,
  feature,
  label,
  resumeAction = feature,
  returnPath,
  onCheckoutStart,
  plan,
  billing,
  minimumSeats,
}: TeamUpgradeActionProps & {
  plan: OrganizationsBillingPlanOption;
  billing: OrganizationsDescribeOrganizationBillingResponse;
  minimumSeats: number;
}) {
  const { canAct, isLoading } = usePermissions();
  const location = useLocation();
  const [open, setOpen] = useState(false);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const submitting = useRef(false);
  if (isLoading) return null;
  if (!canAct("org", "update"))
    return <p className="text-sm text-muted-foreground">Ask a billing manager to upgrade to Team.</p>;
  const [title, description] = offers[feature];
  const destination = teamUpgradeReturnPath(returnPath ?? location.pathname + location.search, resumeAction);
  const checkout = async (seats: number) => {
    if (submitting.current) return;
    submitting.current = true;
    setBusy(true);
    setError("");
    try {
      const response = await organizationsSelectBillingPlan(
        withOrganizationHeader({
          organizationId,
          path: { id: organizationId },
          body: { planKey: plan.key, seats, returnPath: destination },
        }),
      );
      if (!response.data?.checkoutUrl) throw new Error("Could not open Team checkout. Try again.");
      onCheckoutStart?.();
      rememberTeamCheckout(organizationId, destination, plan.key!, response.data.checkoutId);
      window.location.assign(response.data.checkoutUrl);
    } catch (cause) {
      setError(getApiErrorMessage(cause, "Could not open Team checkout. Try again."));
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
          busy={busy}
          error={error}
          onClose={() => setOpen(false)}
          onCheckout={checkout}
        />
      )}
    </>
  );
}
