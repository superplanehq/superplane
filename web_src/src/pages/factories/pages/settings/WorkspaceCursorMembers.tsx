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
  const canReadMembers = canAct("members", "read");
  const roster = organizationUsersOptions(organizationId);
  const users = useQuery({
    ...roster,
    // Enter a fresh query when this owner first goes missing from usage.
    queryKey: [...roster.queryKey, "cursor-default-owner", missingOwnerId ?? ""],
    enabled: canReadMembers && Boolean(missingOwnerId),
    staleTime: 30_000,
    gcTime: 0,
    refetchOnWindowFocus: true,
    refetchOnReconnect: true,
  });
  return {
    owner: users.data?.users?.find((member) => member.metadata?.id === missingOwnerId),
    rosterLoaded: canReadMembers && users.isFetchedAfterMount && users.isSuccess,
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
  const { owner, rosterLoaded } = useCursorOwnerRoster(
    organizationId,
    query.isSuccess && !ownerUsage ? defaultOwnerId : undefined,
  );
  const refreshing = query.isFetching || eligibility.isFetching;
  return {
    ownerName: cursorDefaultOwnerName(owner, ownerUsage),
    refreshing,
    refresh: () => Promise.all([query.refetch(), eligibility.refetch()]),
    ownerStatus:
      query.isSuccess && !refreshing
        ? defaultOwnerStatus(
            defaultOwnerId,
            Boolean(ownerUsage),
            rosterLoaded,
            Boolean(owner),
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
