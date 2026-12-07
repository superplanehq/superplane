import { useId, useState, type Dispatch, type SetStateAction } from "react";
import { usesCodexRoundRobin } from "@/lib/codexAssignment";
import { useFactoryOwnerEligibility } from "@/hooks/useFactoryOwnerEligibility";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useOptionalFactoriesLayout } from "../layout/factoriesLayoutContext";
import type { IntakeOwnerDraft } from "./useIntakeOwnerDraft";
import { Button } from "@/components/ui/button";
import { useOrganizationUsers } from "@/hooks/useOrganizationData";
import { buildOrgUserDisplayMap } from "@/lib/orgUserDisplay";
import { usePermissions } from "@/contexts/usePermissions";
import { useQueryClient } from "@tanstack/react-query";
import { CodexConnectionSetupDialog } from "../codex/CodexConnectionSetupDialog";
import { ClaudeConnectionDialog } from "../claude/ClaudeConnectionDialog";
import { useClaudeConnection } from "../claude/useClaudeConnection";
import { factoryOwnerEligibilityKey } from "@/hooks/useFactoryOwnerEligibility";
import { WorkOrderAssigneesPopover } from "../WorkOrderAssigneesPopover";
import { intakeSourceSupportsDefaultOwner, type IntakeSourceSettings } from "./intakeSourceSettingsModel";

export function IntakeDefaultOwnerField({
  organizationId,
  value,
  onChange,
  disabled = false,
  factoryId,
  required = false,
  prospectiveSubscription = false,
  title = "Default task owner",
  description = "Assign this person when intake creates a task.",
  onConnectCodex,
  subscriptionProvider,
}: {
  organizationId: string;
  value: string;
  onChange: (ownerId: string) => void;
  disabled?: boolean;
  factoryId?: string;
  required?: boolean;
  prospectiveSubscription?: boolean;
  title?: string;
  description?: string;
  onConnectCodex?: () => void;
  /** The owner's subscription. Defaults to the workspace subscription. */
  subscriptionProvider?: SubscriptionProvider;
}) {
  const layout = useOptionalFactoriesLayout();
  const provider = subscriptionProvider ?? workspaceSubscriptionProvider(layout?.factory?.onboarding);
  const labelId = useId();
  const helpId = useId();
  return (
    <section className="flex flex-col gap-2" aria-label={title}>
      <p className="text-sm font-medium" id={labelId}>
        {title}
        {required ? " (required)" : ""}
      </p>
      <p className="text-sm text-muted-foreground" id={helpId}>
        {description}
      </p>
      {required && factoryId ? (
        <ConnectedOwnerSelect
          organizationId={organizationId}
          factoryId={factoryId}
          value={value}
          onChange={onChange}
          disabled={disabled}
          prospectiveSubscription={prospectiveSubscription}
          provider={provider}
          labelId={labelId}
          helpId={helpId}
          onConnectCodex={onConnectCodex}
        />
      ) : (
        <OptionalOwnerSelect
          organizationId={organizationId}
          value={value}
          onChange={onChange}
          disabled={disabled}
          labelId={labelId}
          helpId={helpId}
        />
      )}
    </section>
  );
}

export function IntakeSourceDefaultOwner({
  sourceId,
  organizationId,
  draft,
  disabled,
  onDraftChange,
}: {
  sourceId: string;
  organizationId?: string;
  draft: IntakeSourceSettings;
  disabled?: boolean;
  onDraftChange: Dispatch<SetStateAction<IntakeSourceSettings>>;
}) {
  const layout = useOptionalFactoriesLayout();
  if (
    !layout?.factory?.onboarding?.codexSubscription ||
    !intakeSourceSupportsDefaultOwner(sourceId) ||
    !organizationId
  ) {
    return null;
  }

  if (usesCodexRoundRobin(layout.factory.onboarding)) return <WorkspaceRotationAssignmentNotice />;

  return (
    <IntakeDefaultOwnerField
      organizationId={organizationId}
      factoryId={layout.factoryId}
      required
      value={draft.defaultOwnerId}
      disabled={disabled}
      onChange={(defaultOwnerId) => onDraftChange((current) => ({ ...current, defaultOwnerId }))}
    />
  );
}

function ConnectedOwnerSelect({
  organizationId,
  factoryId,
  value,
  onChange,
  disabled,
  prospectiveSubscription,
  provider,
  labelId,
  helpId,
  onConnectCodex,
}: {
  organizationId: string;
  factoryId: string;
  value: string;
  onChange: (value: string) => void;
  disabled: boolean;
  prospectiveSubscription: boolean;
  provider: SubscriptionProvider;
  labelId: string;
  helpId: string;
  onConnectCodex?: () => void;
}) {
  const eligibility = useFactoryOwnerEligibility(
    organizationId,
    factoryId,
    undefined,
    prospectiveSubscription,
    provider,
  );
  const copy = SUBSCRIPTION_OWNER_COPY[provider];
  const { data: users = [] } = useOrganizationUsers(organizationId);
  const displays = buildOrgUserDisplayMap(users);
  const { currentUserId } = usePermissions();
  const members = eligibility.data?.members ?? [];
  const hasConnectedMembers = members.some((member) => member.userId && member.eligible);
  const selected = members.find((member) => member.userId === value);
  return (
    <>
      <Select
        value={value}
        onValueChange={onChange}
        disabled={disabled || eligibility.isPending || eligibility.isError || !hasConnectedMembers}
        required
      >
        <SelectTrigger aria-labelledby={labelId} aria-describedby={helpId}>
          <SelectValue placeholder="Select a connected member" />
        </SelectTrigger>
        <SelectContent>
          {value && !members.some((member) => member.userId === value) ? (
            <SelectItem value={value} disabled>
              Unavailable member
            </SelectItem>
          ) : null}
          {members
            .filter((member) => member.userId && (member.eligible || member.userId === value))
            .map((member) => (
              <SelectItem key={member.userId} value={member.userId!} disabled={!member.eligible}>
                {displays.get(member.userId!)?.name ?? "Unavailable member"}
              </SelectItem>
            ))}
        </SelectContent>
      </Select>
      <ConnectedOwnerStatusNotices
        isPending={eligibility.isPending}
        isError={eligibility.isError}
        hasConnectedMembers={hasConnectedMembers}
        value={value}
        selected={selected}
        onRetry={() => void eligibility.refetch()}
        noMembersText={copy.noMembers}
        reconnectText={copy.reconnect}
      />
      {!eligibility.isPending &&
      !eligibility.isError &&
      !members.some((member) => member.userId === currentUserId && member.eligible) ? (
        <ConnectSubscriptionPrompt
          provider={provider}
          organizationId={organizationId}
          factoryId={factoryId}
          disabled={disabled}
          onConnectCodex={onConnectCodex}
          onConnected={async () => {
            // Setup refreshes eligibility before invoking this continuation.
            if (currentUserId) onChange(currentUserId);
          }}
        />
      ) : null}
    </>
  );
}

function ConnectedOwnerStatusNotices({
  isPending,
  isError,
  hasConnectedMembers,
  value,
  selected,
  onRetry,
  noMembersText,
  reconnectText,
}: {
  isPending: boolean;
  isError: boolean;
  hasConnectedMembers: boolean;
  value: string;
  selected: { eligible?: boolean } | undefined;
  onRetry: () => void;
  noMembersText: string;
  reconnectText: string;
}) {
  return (
    <>
      {!isPending && !isError && !hasConnectedMembers ? (
        <p className="text-sm text-muted-foreground">{noMembersText}</p>
      ) : null}
      {isError ? (
        <p role="alert" className="text-sm text-destructive">
          SuperPlane could not load connected members.{" "}
          <Button variant="link" onClick={onRetry}>
            Try again
          </Button>
        </p>
      ) : null}
      {value && selected && !selected.eligible ? (
        <p className="text-sm text-muted-foreground">{reconnectText}</p>
      ) : null}
    </>
  );
}

function ConnectSubscriptionPrompt({
  provider,
  ...props
}: Parameters<typeof ConnectCodexPrompt>[0] & { provider: SubscriptionProvider }) {
  if (provider === "claude") {
    return (
      <ConnectClaudePrompt
        organizationId={props.organizationId}
        factoryId={props.factoryId}
        disabled={props.disabled}
      />
    );
  }
  return <ConnectCodexPrompt {...props} />;
}

function ConnectCodexPrompt({
  organizationId,
  factoryId,
  disabled,
  onConnected,
  onConnectCodex,
}: {
  organizationId: string;
  factoryId: string;
  disabled: boolean;
  onConnected: () => Promise<void>;
  onConnectCodex?: () => void;
}) {
  const [open, setOpen] = useState(false);
  return (
    <div className="flex flex-wrap items-center gap-2 text-sm text-muted-foreground">
      <p>Connect Codex before you select a default task owner.</p>
      <Button
        type="button"
        size="sm"
        variant="outline"
        disabled={disabled}
        onClick={onConnectCodex ?? (() => setOpen(true))}
      >
        Connect Codex
      </Button>
      {!onConnectCodex && open ? (
        <CodexConnectionSetupDialog
          organizationId={organizationId}
          factoryId={factoryId}
          open
          onOpenChange={setOpen}
          onConnected={async () => {
            await onConnected();
            setOpen(false);
          }}
        />
      ) : null}
    </div>
  );
}

export type SubscriptionProvider = "codex" | "claude";

const SUBSCRIPTION_OWNER_COPY: Record<SubscriptionProvider, { noMembers: string; reconnect: string }> = {
  codex: {
    noMembers: "No members have ChatGPT connected.",
    reconnect: "This owner must reconnect Codex before tasks can run.",
  },
  claude: {
    noMembers: "No members have Claude connected.",
    reconnect: "This owner must reconnect Claude before tasks can run.",
  },
};

function workspaceSubscriptionProvider(
  onboarding: { subscriptionProvider?: string } | undefined,
): SubscriptionProvider {
  return onboarding?.subscriptionProvider === "claude" ? "claude" : "codex";
}

/** The Claude dialog has its own sign-in steps. Close it to load the new eligibility. */
function ConnectClaudePrompt({
  organizationId,
  factoryId,
  disabled,
}: {
  organizationId: string;
  factoryId: string;
  disabled: boolean;
}) {
  const [open, setOpen] = useState(false);
  const claude = useClaudeConnection(organizationId, open);
  const queryClient = useQueryClient();
  return (
    <div className="flex flex-wrap items-center gap-2 text-sm text-muted-foreground">
      <p>Connect Claude before you select a default task owner.</p>
      <Button type="button" size="sm" variant="outline" disabled={disabled} onClick={() => setOpen(true)}>
        Connect Claude
      </Button>
      {open ? (
        <ClaudeConnectionDialog
          claude={claude}
          open
          onOpenChange={(next) => {
            setOpen(next);
            if (!next) {
              void queryClient.invalidateQueries({
                queryKey: factoryOwnerEligibilityKey(organizationId, factoryId).slice(0, 4),
              });
            }
          }}
        />
      ) : null}
    </div>
  );
}

export function IntakeSetupDefaultOwner({ owner, disabled }: { owner: IntakeOwnerDraft; disabled?: boolean }) {
  if (owner.rotationEnabled) return <WorkspaceRotationAssignmentNotice />;
  if (!owner.required) return null;
  return (
    <IntakeDefaultOwnerField
      organizationId={owner.organizationId}
      factoryId={owner.factoryId}
      required
      value={owner.value}
      onChange={owner.setValue}
      disabled={disabled}
    />
  );
}

function OptionalOwnerSelect({
  organizationId,
  factoryId,
  value,
  onChange,
  disabled,
  labelId,
  helpId,
}: {
  organizationId: string;
  factoryId?: string;
  value: string;
  onChange: (value: string) => void;
  disabled: boolean;
  labelId: string;
  helpId: string;
}) {
  const { data: users = [], isLoading, isError } = useOrganizationUsers(organizationId);
  const owner = buildOrgUserDisplayMap(users).get(value);
  const label = value ? (isLoading ? "Loading member…" : (owner?.name ?? "Unavailable member")) : "No owner";
  return (
    <>
      <WorkOrderAssigneesPopover
        organizationId={organizationId}
        factoryId={factoryId}
        selectedIds={value ? [value] : []}
        align="start"
        disabled={disabled}
        onChange={(ids) => onChange(ids[0] ?? "")}
      >
        <Button
          type="button"
          variant="outline"
          className="w-72 max-w-full justify-start"
          aria-labelledby={labelId}
          aria-describedby={helpId}
          disabled={disabled}
        >
          {label}
        </Button>
      </WorkOrderAssigneesPopover>
      {isError ? (
        <p className="text-sm text-destructive" role="alert">
          SuperPlane could not load members. Close and reopen the settings to try again.
        </p>
      ) : null}
      {value && !isLoading && !owner ? (
        <p className="text-sm text-muted-foreground">This member is unavailable. Select another member.</p>
      ) : null}
    </>
  );
}

export function WorkspaceRotationAssignmentNotice() {
  return (
    <p role="status" className="text-sm text-muted-foreground">
      Workspace round robin controls task assignment. Manage the rotation in Workspace Settings → Models.
    </p>
  );
}
