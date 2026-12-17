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

function useCursorDefaultOwner(
  { organizationId, factoryId, defaultOwnerId }: WorkspaceSubscriptionMemberProps,
  query: ReturnType<typeof useCursorMemberUsage>,
) {
  const ownerUsage = query.data?.find((member) => member.userId === defaultOwnerId);
  const eligibility = useFactoryOwnerEligibility(organizationId, defaultOwnerId ? factoryId : "");
  const ownerEligibility = eligibility.data?.members?.find((member) => member.userId === defaultOwnerId);
  const { owner, rosterLoaded } = useCursorOwnerRoster(
    organizationId,
    query.isSuccess && !ownerUsage ? defaultOwnerId : undefined,
  );
  return {
    ownerName: owner ? getOrgUserDisplayFromUser(owner)?.name : ownerUsage?.displayName || ownerUsage?.email,
    ownerStatus: query.isSuccess
      ? defaultOwnerStatus(
          defaultOwnerId,
          Boolean(ownerUsage),
          rosterLoaded,
          Boolean(owner),
          query.isFetching || eligibility.isFetching ? undefined : ownerEligibility?.eligible,
        )
      : undefined,
  };
}

function useCursorMemberUsage(organizationId: string, factoryId: string) {
  return useQuery({
    queryKey: ["factories", organizationId, factoryId, "cursor-usage"],
    // Refresh readiness on focus alongside owner eligibility.
    staleTime: 0,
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
  const { ownerName, ownerStatus } = useCursorDefaultOwner(props, query);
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
        <p className="text-sm">{defaultOwnerId ? ownerName || UNKNOWN_ORG_USER_NAME : "No default task owner set"}</p>
        {ownerStatus && <p className="mt-2 text-xs text-muted-foreground">{ownerStatus}</p>}
        <p className="mt-2 text-xs text-muted-foreground">{accountLink}</p>
      </FactorySettingsCard>
    </>
  );
}
