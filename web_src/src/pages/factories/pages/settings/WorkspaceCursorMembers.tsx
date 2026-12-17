import type { ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { factoriesListFactoryCursorUsage } from "@/api-client";
import { Button } from "@/components/ui/button";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { CursorPlan } from "./CursorUsageCard";
import { FactorySettingsCard } from "./FactorySettingsCard";
import { WorkspaceSubscriptionMembers, type WorkspaceSubscriptionMemberProps } from "./WorkspaceSubscriptionMembers";

export function WorkspaceCursorMembers({
  accountLink,
  ...props
}: WorkspaceSubscriptionMemberProps & { accountLink: ReactNode }) {
  const { organizationId, factoryId, defaultOwnerId, canUpdate, onChangeDefaultOwner } = props;
  const query = useQuery({
    queryKey: ["factories", organizationId, factoryId, "cursor-usage"],
    // Other members can refresh their own plans while this page is closed.
    staleTime: 0,
    refetchOnWindowFocus: false,
    gcTime: 0,
    queryFn: async ({ signal }) => {
      const response = await factoriesListFactoryCursorUsage(
        withOrganizationHeader({ organizationId, path: { factoryId }, signal, throwOnError: true as const }),
      );
      return response.data.members ?? [];
    },
  });
  const members = query.data ?? [];
  const owner = members.find((member) => member.userId === defaultOwnerId);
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
        {query.isSuccess ? (
          <p className="text-sm">{owner?.displayName || owner?.email || "No available owner"}</p>
        ) : null}
        <p className="mt-2 text-xs text-muted-foreground">{accountLink}</p>
      </FactorySettingsCard>
    </>
  );
}
