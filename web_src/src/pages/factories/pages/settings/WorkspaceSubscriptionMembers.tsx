import type { ReactNode } from "react";
import type { UseQueryResult } from "@tanstack/react-query";
import { EllipsisVertical } from "lucide-react";
import type { FactoriesFactoryOnboarding } from "@/api-client";
import { subscriptionName, type SubscriptionProvider } from "@/lib/subscriptionAssignment";
import { buildOrgUserDisplayMap } from "@/lib/orgUserDisplay";
import { WorkspaceSubscriptionAssignment } from "./WorkspaceSubscriptionAssignment";
import { Avatar } from "@/components/Avatar/avatar";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/Table/table";
import { Button } from "@/components/ui/button";
import { usePermissions } from "@/contexts/usePermissions";
import { useOrganizationUsers } from "@/hooks/useOrganizationData";
import { getNameInitials } from "@/lib/nameInitials";
import { settingsTableCardClassName } from "@/pages/organization/settings/settingsPageStyles";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/ui/dropdownMenu";

export type SubscriptionMember = {
  userId?: string;
  displayName?: string;
  email?: string;
  observedAt?: string;
};

export type WorkspaceSubscriptionMemberProps = {
  organizationId: string;
  factoryId: string;
  canUpdate: boolean;
  defaultOwnerId?: string;
  onChangeDefaultOwner: (ownerId: string) => void;
  onboarding?: FactoriesFactoryOnboarding;
};

type MembersProps<Member extends SubscriptionMember> = WorkspaceSubscriptionMemberProps & {
  provider: SubscriptionProvider;
  query: Pick<UseQueryResult, "isSuccess" | "isPending" | "isError" | "refetch">;
  members: Member[];
  renderUsage: (member: Member) => ReactNode;
  renderDetails: (member: Member) => ReactNode;
};

export function WorkspaceSubscriptionMembers<Member extends SubscriptionMember>({
  organizationId,
  factoryId,
  onboarding,
  canUpdate,
  defaultOwnerId,
  onChangeDefaultOwner,
  provider,
  query,
  members,
  renderUsage,
  renderDetails,
}: MembersProps<Member>) {
  const name = subscriptionName[provider];
  const account = provider === "claude" ? "Claude subscription" : "ChatGPT account";
  const usageNote =
    provider === "claude"
      ? "Usage updates when Claude Code reports subscription limits during a run."
      : "Usage details show the last saved snapshot. SuperPlane checks usage during sign-in and Codex runs.";
  const { canAct } = usePermissions();
  const organizationUsers = useOrganizationUsers(organizationId, false, canAct("members", "read"));
  const avatarsByUserId = new Map(
    (organizationUsers.data ?? []).flatMap((user) => {
      const userId = user.metadata?.id;
      const avatarUrl = user.status?.accountProviders?.[0]?.avatarUrl;
      return userId && avatarUrl ? [[userId, avatarUrl] as const] : [];
    }),
  );

  const memberNames = new Map(
    [...buildOrgUserDisplayMap(organizationUsers.data ?? [])].map(([id, user]) => [id, user.name]),
  );

  return (
    <section aria-label={`Connected ${name} members`} className="space-y-3">
      <WorkspaceSubscriptionAssignment
        key={JSON.stringify([
          organizationId,
          factoryId,
          onboarding?.codexAssignmentMode,
          onboarding?.codexAssignmentMemberIds,
        ])}
        organizationId={organizationId}
        factoryId={factoryId}
        onboarding={onboarding}
        members={members}
        memberNames={memberNames}
        canUpdate={canUpdate}
      />
      {query.isPending ? (
        <p role="status" className="text-xs text-muted-foreground">
          Loading connected members...
        </p>
      ) : null}
      {query.isError ? (
        <div className="space-y-2">
          <p role="alert" className="text-xs text-muted-foreground">
            Could not load connected {name} members.
          </p>
          <Button type="button" variant="outline" size="sm" onClick={() => void query.refetch()}>
            Try again
          </Button>
        </div>
      ) : null}
      {query.isSuccess && members.length === 0 ? (
        <p role="status" className="text-xs text-muted-foreground">
          No members have a connected {account}.
        </p>
      ) : null}
      {members.length > 0 ? (
        <>
          <div className={`${settingsTableCardClassName} @container/members`}>
            <Table
              dense
              className="!mx-0 !w-full !whitespace-normal [&>div]:!w-full [&>div]:!px-0 [&_table]:!w-full [&_table]:min-w-[640px]"
            >
              <TableHead>
                <TableRow>
                  <TableHeader scope="col" className="!px-4 !py-3 !font-normal text-muted-foreground">
                    Member
                  </TableHeader>
                  <TableHeader scope="col" className="!px-4 !py-3 !font-normal text-muted-foreground">
                    Usage
                  </TableHeader>
                  <TableHeader scope="col" className="w-12 !px-2 !py-3 !font-normal text-muted-foreground">
                    <span className="sr-only">Actions</span>
                  </TableHeader>
                </TableRow>
              </TableHead>
              <TableBody>
                {members.map((member) => (
                  <ConnectedMember
                    key={member.userId}
                    member={member}
                    usage={renderUsage(member)}
                    details={renderDetails(member)}
                    avatarUrl={member.userId ? avatarsByUserId.get(member.userId) : undefined}
                    canUpdate={canUpdate}
                    defaultOwnerId={defaultOwnerId}
                    onChangeDefaultOwner={onChangeDefaultOwner}
                  />
                ))}
              </TableBody>
            </Table>
          </div>
          <p className="text-xs text-muted-foreground">{usageNote}</p>
        </>
      ) : null}
    </section>
  );
}

function ConnectedMember({
  member,
  usage,
  details,
  avatarUrl,
  canUpdate,
  defaultOwnerId,
  onChangeDefaultOwner,
}: {
  member: SubscriptionMember;
  usage: ReactNode;
  details: ReactNode;
  avatarUrl?: string;
  canUpdate: boolean;
  defaultOwnerId?: string;
  onChangeDefaultOwner: (ownerId: string) => void;
}) {
  const name = member.displayName || member.email || "Workspace member";
  return (
    <TableRow className="last:[&>td]:!border-b-0">
      <TableCell className="min-w-[220px] !px-4 !py-3">
        <div className="flex min-w-0 items-center gap-3">
          <Avatar src={avatarUrl} initials={getNameInitials(name)} className="size-8 shrink-0" />
          <div className="min-w-0 space-y-0.5 @min-[44rem]/members:space-y-1">
            <p className="break-words font-medium leading-5 [overflow-wrap:anywhere] @min-[44rem]/members:leading-6">
              {name}
            </p>
            {member.displayName && member.email ? (
              <p className="whitespace-normal break-all text-xs leading-4 text-muted-foreground @min-[44rem]/members:leading-6">
                {member.email}
              </p>
            ) : null}
          </div>
        </div>
      </TableCell>
      <TableCell className="min-w-[220px] !px-4 !py-3 align-middle">{usage}</TableCell>
      <TableCell className="w-12 !px-2 !py-2 text-right">
        {member.userId ? (
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" size="icon-sm" aria-label={`Options for ${name}`}>
                <EllipsisVertical className="size-4" aria-hidden />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-72">
              <DropdownMenuLabel>Subscription details</DropdownMenuLabel>
              {details}
              {member.observedAt ? (
                <p className="px-2 py-1.5 text-xs text-muted-foreground">
                  Last updated {new Date(member.observedAt).toLocaleString()}
                </p>
              ) : null}
              <DropdownMenuSeparator />
              <DropdownMenuItem
                disabled={!canUpdate || member.userId === defaultOwnerId}
                onSelect={() => member.userId && onChangeDefaultOwner(member.userId)}
              >
                {member.userId === defaultOwnerId ? "Default task owner" : "Set as default task owner"}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        ) : null}
      </TableCell>
    </TableRow>
  );
}
