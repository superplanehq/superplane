import { useFactoryOwnerEligibility } from "@/hooks/useFactoryOwnerEligibility";
import { confirmedEligibleOwner, usesSubscriptionRoundRobin } from "@/lib/subscriptionAssignment";
import { useOptionalFactoriesLayout } from "../layout/factoriesLayoutContext";

export function CursorTriggerOwnerNotice({ organizationId, factoryId }: { organizationId: string; factoryId: string }) {
  const onboarding = useOptionalFactoriesLayout()?.factory?.onboarding;
  const rotating = usesSubscriptionRoundRobin(onboarding);
  const candidates = rotating ? onboarding?.codexAssignmentMemberIds : [onboarding?.codexDefaultOwnerId];
  const hasCandidates = candidates?.some(Boolean);
  const owners = useFactoryOwnerEligibility(organizationId, hasCandidates ? factoryId : "");
  if (candidates?.some((id) => confirmedEligibleOwner(owners, id))) return null;
  if (hasCandidates && owners.isLoading) return <p role="status">Checking Grok Build connections…</p>;
  const instruction = rotating
    ? "In Settings → Models → Round robin, select a member with a connected Grok Build subscription."
    : "In Settings → Models, select a default owner with a connected Grok Build subscription.";
  return (
    <p role="status" className="text-sm text-amber-700 dark:text-amber-400">
      {owners.isError
        ? "SuperPlane could not check Grok Build connections. Check the connection before you run this automation without a task."
        : `Runs without a task are disabled. ${instruction}`}
    </p>
  );
}
