import type { ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { factoriesListFactoryCursorUsage } from "@/api-client";
import { Button } from "@/components/ui/button";
import { usePermissions } from "@/contexts/usePermissions";
import { useFactoryOwnerEligibility } from "@/hooks/useFactoryOwnerEligibility";
import { organizationUsersOptions } from "@/hooks/useOrganizationData";
import { getOrgUserDisplayFromUser, UNKNOWN_ORG_USER_NAME } from "@/lib/orgUserDisplay";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { CursorPlan } from "./CursorUsageCard";
import { FactorySettingsCard } from "./FactorySettingsCard";
import { WorkspaceSubscriptionMembers, type WorkspaceSubscriptionMemberProps } from "./WorkspaceSubscriptionMembers";

function defaultOwnerStatus(
  ownerId: string | undefined,
  ready: boolean,
  rosterLoaded: boolean,
  currentMember: boolean,
  eligible: boolean | undefined,
) {
  if (!ownerId) return;
  if (ready) return eligible === false ? "This owner has no usable Grok Build models in this workspace." : undefined;
  if (rosterLoaded && !currentMember) return "This owner is no longer a member. Select a different owner.";
  return "This owner does not have a ready Grok Build connection.";
}

function useCursorOwnerRoster(organizationId: string, missingOwnerId: string | undefined) {
  const { canAct } = usePermissions();
  const enabled = Boolean(organizationId && missingOwnerId && canAct("members", "read"));
  const users = useQuery({
    ...organizationUsersOptions(organizationId, false, enabled),
    // Confirm an absent owner before reporting that they have left.
    staleTime: ({ state }) =>
      state.data?.users?.some((member) => member.metadata?.id === missingOwnerId) ? 30_000 : 0,
  });
  return {
    owner: enabled ? users.data?.users?.find((member) => member.metadata?.id === missingOwnerId) : undefined,
    rosterLoaded: enabled && users.isSuccess && users.fetchStatus === "idle",
    refreshing: enabled && users.isFetching,
    refresh: () => (enabled ? users.refetch({ cancelRefetch: false }) : undefined),
  };
}

function cursorDefaultOwnerName(
  owner: ReturnType<typeof useCursorOwnerRoster>["owner"],
  usage: NonNullable<ReturnType<typeof useCursorMemberUsage>["data"]>[number] | undefined,
) {
  return owner ? getOrgUserDisplayFromUser(owner)?.name : usage?.displayName || usage?.email;
}

function useCursorDefaultOwner(
  { organizationId, factoryId, defaultOwnerId }: WorkspaceSubscriptionMemberProps,
  query: ReturnType<typeof useCursorMemberUsage>,
) {
  const ownerUsage = query.data?.find((member) => member.userId === defaultOwnerId);
  const eligibility = useFactoryOwnerEligibility(organizationId, defaultOwnerId ? factoryId : "", undefined, false, {
    refreshOnReturn: true,
  });
  const ownerEligibility = eligibility.isSuccess
    ? eligibility.data.members?.find((member) => member.userId === defaultOwnerId)
    : undefined;
  const roster = useCursorOwnerRoster(organizationId, query.isSuccess && !ownerUsage ? defaultOwnerId : undefined);
  const refreshing = query.isFetching || eligibility.isFetching;
  return {
    ownerName: cursorDefaultOwnerName(roster.owner, ownerUsage),
    refreshing: refreshing || roster.refreshing,
    refresh: () => Promise.all([query.refetch(), eligibility.refetch(), roster.refresh()]),
    ownerStatus:
      query.isSuccess && !refreshing
        ? defaultOwnerStatus(
            defaultOwnerId,
            Boolean(ownerUsage),
            roster.rosterLoaded,
            Boolean(roster.owner),
            ownerEligibility?.eligible,
          )
        : undefined,
  };
}

function useCursorMemberUsage(organizationId: string, factoryId: string) {
  return useQuery({
    queryKey: ["factories", organizationId, factoryId, "cursor-usage"],
    // Other members can refresh their own plans while this page is closed.
    staleTime: 0,
    refetchOnWindowFocus: "always",
    refetchOnReconnect: "always",
    gcTime: 0,
    queryFn: async ({ signal }) => {
      const response = await factoriesListFactoryCursorUsage(
        withOrganizationHeader({ organizationId, path: { factoryId }, signal, throwOnError: true as const }),
      );
      return response.data.members ?? [];
    },
  });
}

export function WorkspaceCursorMembers({
  accountLink,
  ...props
}: WorkspaceSubscriptionMemberProps & { accountLink: ReactNode }) {
  const { organizationId, factoryId, defaultOwnerId, canUpdate, onChangeDefaultOwner } = props;
  const query = useCursorMemberUsage(organizationId, factoryId);
  const members = query.data ?? [];
  const owner = useCursorDefaultOwner(props, query);
  return (
    <>
      <WorkspaceSubscriptionMembers
        {...props}
        provider="cursor"
        query={query}
        members={members}
        renderUsage={(member) => <CursorPlan usage={member} summary />}
        renderDetails={(member) => (
          <div className="px-2 py-1.5 text-sm">
            <CursorPlan usage={member} />
          </div>
        )}
      />
      <FactorySettingsCard
        title="Default task owner"
        description="Automation editors show this member’s Grok Build models. When round robin is off, intakes use this owner unless they specify another member."
        action={
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={!canUpdate}
            onClick={() => onChangeDefaultOwner(defaultOwnerId ?? "")}
          >
            Change default task owner
          </Button>
        }
      >
        <p className="text-sm">
          {defaultOwnerId ? owner.ownerName || UNKNOWN_ORG_USER_NAME : "No default task owner set"}
        </p>
        {owner.ownerStatus && <p className="mt-2 text-xs text-muted-foreground">{owner.ownerStatus}</p>}
        {defaultOwnerId && (
          <Button
            type="button"
            variant="link"
            size="sm"
            className="px-0"
            disabled={owner.refreshing}
            onClick={() => void owner.refresh()}
          >
            Refresh owner status
          </Button>
        )}
        <p className="mt-2 text-xs text-muted-foreground">{accountLink}</p>
      </FactorySettingsCard>
    </>
  );
}
