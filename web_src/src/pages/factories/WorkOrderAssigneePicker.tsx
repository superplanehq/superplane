import { useClaudeSubscriptionBlock } from "./subscriptions/subscriptionActionContext";
import { ClaudeSubscriptionAccessNotice } from "./subscriptions/ClaudeSubscriptionAccessNotice";
import { Avatar } from "@/components/Avatar/avatar";
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from "@/components/ui/command";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import {
  configuredWorkspaceSubscription,
  subscriptionName,
  workspaceSubscriptionProvider,
} from "@/lib/subscriptionAssignment";
import { usePermissions } from "@/contexts/usePermissions";
import { useOrganizationUsers } from "@/hooks/useOrganizationData";
import {
  buildOrgUserDisplayMap,
  getUserInitials,
  resolveOrgUserDisplay,
  type OrgUserDisplay,
} from "@/lib/orgUserDisplay";
import { cn } from "@/lib/utils";
import { Check } from "lucide-react";
import { useMemo, type KeyboardEvent } from "react";

import { useOptionalFactoriesLayout } from "./layout/factoriesLayoutContext";
import { useFactoryOwnerEligibility } from "@/hooks/useFactoryOwnerEligibility";
import type { FactoriesListFactoryOwnerEligibilityResponse } from "@/api-client";

import { useFactoryTaskIdentity } from "./factoryTaskContext";
import { EmptyOwnerMark } from "./OrgUserReference";

interface WorkOrderAssigneePickerProps {
  organizationId: string;
  factoryId?: string;
  orderId?: string;
  eligibility?: FactoriesListFactoryOwnerEligibilityResponse;
  selectedIds: string[];
  onChange: (assigneeIds: string[]) => void;
  disabled?: boolean;
}

export function WorkOrderAssigneePicker(props: WorkOrderAssigneePickerProps) {
  const layout = useOptionalFactoriesLayout();
  const subscription = configuredWorkspaceSubscription(layout?.factory?.onboarding);
  const accessBlock = useClaudeSubscriptionBlock(subscription);
  const task = useFactoryTaskIdentity();
  const factoryId = props.factoryId ?? task.factoryId ?? layout?.factoryId;
  if (accessBlock)
    return (
      <div className="p-3">
        <ClaudeSubscriptionAccessNotice {...accessBlock} />
      </div>
    );
  if (factoryId && subscription)
    return <ScopedWorkOrderAssigneePicker {...props} orderId={props.orderId ?? task.orderId} factoryId={factoryId} />;
  return <OwnerPickerOptions {...props} />;
}

function ScopedWorkOrderAssigneePicker(props: WorkOrderAssigneePickerProps & { factoryId: string }) {
  const eligibility = useFactoryOwnerEligibility(props.organizationId, props.factoryId, props.orderId);
  if (eligibility.isError)
    return (
      <p role="alert" className="p-3 text-sm">
        Could not load eligible owners. Close and reopen the picker.
      </p>
    );
  if (!eligibility.data)
    return (
      <p role="status" className="p-3 text-sm">
        Loading eligible owners…
      </p>
    );
  return <OwnerPickerOptions {...props} eligibility={eligibility.data} />;
}

function OwnerPickerOptions({
  organizationId,
  selectedIds,
  eligibility,
  onChange,
  disabled = false,
}: WorkOrderAssigneePickerProps) {
  const { data: users = [], isLoading } = useOrganizationUsers(organizationId);
  const layout = useOptionalFactoriesLayout();
  const providerName = subscriptionName[workspaceSubscriptionProvider(layout?.factory?.onboarding)];
  const { currentUserId } = usePermissions();

  disabled = disabled || eligibility?.ownershipChangeAllowed === false;

  const userOptions = useMemo(() => {
    const usersById = buildOrgUserDisplayMap(users);

    const listed = users
      .filter((user) => user.metadata?.id)
      .map((user) => {
        const id = user.metadata!.id!;
        const display = resolveOrgUserDisplay(usersById, id) ?? {
          id,
          name: user.metadata?.email || id,
          initials: getUserInitials(user.metadata?.email || id),
        };

        return {
          id,
          label: display.name,
          display,
        };
      })
      .sort((left, right) => {
        const leftIsSignedInUser = left.id === currentUserId;
        const rightIsSignedInUser = right.id === currentUserId;
        if (leftIsSignedInUser !== rightIsSignedInUser) {
          return leftIsSignedInUser ? -1 : 1;
        }

        return left.label.localeCompare(right.label);
      });
    for (const id of selectedIds) {
      if (!listed.some((user) => user.id === id)) {
        listed.push({ id, label: "Unavailable member", display: { id, name: "Unavailable member", initials: "?" } });
      }
    }
    return listed;
  }, [currentUserId, users, selectedIds]);

  const selectUser = (userId: string) => {
    if (disabled) {
      return;
    }
    onChange([userId]);
  };

  const clearOwner = () => {
    if (disabled) {
      return;
    }
    onChange([]);
  };

  return (
    <Command>
      {eligibility?.restrictionReason ? <p className="p-3 text-sm">{eligibility.restrictionReason}</p> : null}
      <CommandInput placeholder="Search people" autoFocus disabled={disabled} />
      <CommandList>
        {isLoading ? (
          <p className="py-6 text-center text-sm text-muted-foreground">Loading members…</p>
        ) : (
          <>
            <CommandEmpty>No people found.</CommandEmpty>
            <CommandGroup>
              <CommandItem value="No owner" onSelect={clearOwner} disabled={disabled}>
                <EmptyOwnerMark />
                <span className="min-w-0 flex-1 truncate">No owner</span>
                {selectedIds.length === 0 ? <Check className="size-4" aria-hidden /> : null}
              </CommandItem>
              {userOptions.map((user) => {
                const member = eligibility?.members?.find((member) => member.userId === user.id);
                const ineligible = eligibility?.subscription === true && member?.eligible !== true;
                const isCurrentUser = user.id === currentUserId;
                return (
                  <OwnerPickerOption
                    key={user.id}
                    user={user.display}
                    selected={selectedIds.includes(user.id)}
                    disabled={disabled}
                    unavailableReason={
                      ineligible && !isCurrentUser
                        ? `This user must connect a ${providerName} subscription in this workspace to be eligible.`
                        : undefined
                    }
                    hint={
                      ineligible && isCurrentUser
                        ? member?.reason || `Connect a ${providerName} subscription.`
                        : undefined
                    }
                    onSelect={selectUser}
                  />
                );
              })}
            </CommandGroup>
          </>
        )}
      </CommandList>
    </Command>
  );
}

function OwnerPickerOption({
  user,
  selected,
  disabled,
  unavailableReason,
  hint,
  onSelect,
}: {
  user: OrgUserDisplay;
  selected: boolean;
  disabled: boolean;
  unavailableReason?: string;
  hint?: string;
  onSelect: (userId: string) => void;
}) {
  const ineligible = Boolean(unavailableReason);
  const optionContent = (
    <>
      <Avatar src={user.avatarUrl} initials={user.initials} alt="" className="size-6" />
      <span className="min-w-0 flex-1">
        <span className="block truncate">{user.name}</span>
        {hint ? <span className="block text-xs text-muted-foreground">{hint}</span> : null}
      </span>
      <Check className={cn("size-4", selected ? "opacity-100" : "opacity-0")} aria-hidden />
    </>
  );
  const option = (
    <CommandItem
      value={`${user.name} ${user.id}`}
      onSelect={() => onSelect(user.id)}
      disabled={disabled || ineligible}
      asChild={ineligible}
      className={ineligible ? "data-[disabled=true]:pointer-events-auto" : undefined}
    >
      {ineligible ? (
        <TooltipTrigger
          asChild
          tabIndex={0}
          onKeyDown={(event: KeyboardEvent<HTMLElement>) => {
            if (event.key === "Enter") event.preventDefault();
          }}
        >
          <div>{optionContent}</div>
        </TooltipTrigger>
      ) : (
        optionContent
      )}
    </CommandItem>
  );
  if (!ineligible) return option;
  return (
    <Tooltip>
      {option}
      <TooltipContent side="right" className="z-[80] max-w-64">
        {unavailableReason}
      </TooltipContent>
    </Tooltip>
  );
}
