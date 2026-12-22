import { useId, useState } from "react";
import { ArrowDown, ArrowUp } from "lucide-react";
import type { SubscriptionMember } from "./WorkspaceSubscriptionMembers";
import type { FactoriesFactoryOnboarding } from "@/api-client";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { useFactoryOwnerEligibility } from "@/hooks/useFactoryOwnerEligibility";
import { getApiErrorMessage } from "@/lib/errors";
import type { OrgUserDisplay } from "@/lib/orgUserDisplay";
import { usesSubscriptionRoundRobin } from "@/lib/subscriptionAssignment";
import { useFactoryOnboarding } from "../onboarding/useFactoryOnboarding";
import { FactorySettingsCard } from "./FactorySettingsCard";

type Assignment = { enabled: boolean; memberIds: string[] };
type AssignmentProps = {
  organizationId: string;
  factoryId: string;
  onboarding?: FactoriesFactoryOnboarding;
  members?: SubscriptionMember[];
  users: Map<string, OrgUserDisplay>;
  canUpdate: boolean;
};

export function WorkspaceSubscriptionAssignment(props: AssignmentProps) {
  const { organizationId, factoryId, onboarding } = props;
  const key = JSON.stringify([
    organizationId,
    factoryId,
    onboarding?.codexSubscription,
    onboarding?.subscriptionProvider,
    onboarding?.codexAssignmentMode,
    onboarding?.codexAssignmentMemberIds,
  ]);
  return <AssignmentEditor key={key} {...props} />;
}

function AssignmentEditor(props: AssignmentProps) {
  const assignment = useSubscriptionAssignment(props);
  const nameFor = (id: string) => {
    const member = props.members?.find((member) => member.userId === id);
    return member?.displayName || member?.email || props.users.get(id)?.name || "Unavailable member";
  };
  return (
    <FactorySettingsCard
      title="Round robin"
      description="Selected members take turns for automatic tasks and taskless automations."
      action={
        <Switch
          aria-label="Round robin"
          checked={assignment.draft.enabled}
          disabled={!assignment.canToggle}
          onCheckedChange={(enabled) => assignment.setDraft({ ...assignment.draft, enabled })}
        />
      }
    >
      <AssignmentEligibilityNotice
        pending={assignment.eligibility.isPending}
        failed={assignment.eligibility.isError}
        empty={assignment.eligibleIds.length === 0}
        onRetry={() => void assignment.eligibility.refetch()}
      />
      {assignment.draft.enabled ? (
        <AssignmentMembers
          memberIds={assignment.draft.memberIds}
          eligibleIds={assignment.eligibleIds}
          editable={assignment.editable}
          nameFor={nameFor}
          onChange={(memberIds) => assignment.setDraft({ ...assignment.draft, memberIds })}
        />
      ) : null}
      {assignment.error ? (
        <p role="alert" className="mt-3 text-sm text-destructive">
          {assignment.error}
        </p>
      ) : null}
      <Button type="button" className="mt-3" size="sm" disabled={!assignment.canSave} onClick={assignment.save}>
        {assignment.pending ? "Saving…" : "Save assignment"}
      </Button>
    </FactorySettingsCard>
  );
}

function useSubscriptionAssignment({ organizationId, factoryId, onboarding, canUpdate }: AssignmentProps) {
  const [saved, setSaved] = useState<Assignment>({
    enabled: usesSubscriptionRoundRobin(onboarding),
    memberIds: onboarding?.codexAssignmentMemberIds ?? [],
  });
  const [draft, setDraft] = useState(saved);
  const [error, setError] = useState<string>();
  const eligibility = useFactoryOwnerEligibility(organizationId, factoryId);
  const update = useFactoryOnboarding(organizationId, factoryId);
  const eligibleIds = (eligibility.data?.members ?? [])
    .filter((member) => member.eligible && member.userId)
    .map((member) => member.userId!);
  const editable = canUpdate && !update.isPending;
  const poolReady = !eligibility.isPending && !eligibility.isError;
  const canEnable = poolReady && eligibleIds.length > 0;
  const selectionValid = poolReady && draft.memberIds.some((id) => eligibleIds.includes(id));
  const changed = JSON.stringify(draft) !== JSON.stringify(saved);
  const save = async () => {
    setError(undefined);
    try {
      await update.mutateAsync({
        codexAssignmentMode: draft.enabled ? "round_robin" : "",
        codexAssignmentMemberIds: draft.memberIds,
      });
      setSaved(draft);
    } catch (cause) {
      setError(getApiErrorMessage(cause, "SuperPlane could not save assignment settings. Try again."));
    }
  };
  return {
    draft,
    setDraft,
    error,
    eligibility,
    eligibleIds,
    editable,
    save,
    pending: update.isPending,
    canToggle: editable && (draft.enabled || canEnable),
    canSave: editable && changed && (!draft.enabled || selectionValid),
  };
}

function AssignmentEligibilityNotice({
  pending,
  failed,
  empty,
  onRetry,
}: {
  pending: boolean;
  failed: boolean;
  empty: boolean;
  onRetry: () => void;
}) {
  if (failed)
    return (
      <p role="alert" className="text-sm text-destructive">
        SuperPlane could not load connected members.{" "}
        <Button type="button" variant="link" onClick={onRetry}>
          Try again
        </Button>
      </p>
    );
  if (!pending && empty)
    return <p className="text-sm text-muted-foreground">Connect at least one member to enable round robin.</p>;
  return null;
}

function AssignmentMembers({
  memberIds,
  eligibleIds,
  editable,
  nameFor,
  onChange,
}: {
  memberIds: string[];
  eligibleIds: string[];
  editable: boolean;
  nameFor: (id: string) => string;
  onChange: (memberIds: string[]) => void;
}) {
  const labelPrefix = useId();
  const availableIds = eligibleIds.filter((id) => !memberIds.includes(id));
  const hasEligibleSelection = memberIds.some((id) => eligibleIds.includes(id));
  const move = (index: number, offset: number) => {
    const next = [...memberIds];
    [next[index], next[index + offset]] = [next[index + offset], next[index]];
    onChange(next);
  };
  return (
    <div className="space-y-3">
      <p className="text-xs text-muted-foreground">Rotation order</p>
      <ol aria-label="Rotation order" className="space-y-2">
        {memberIds.map((id, index) => (
          <AssignmentMember
            key={id}
            name={nameFor(id)}
            position={index + 1}
            eligible={eligibleIds.includes(id)}
            editable={editable}
            last={index === memberIds.length - 1}
            onRemove={() => onChange(memberIds.filter((memberId) => memberId !== id))}
            onMove={(offset) => move(index, offset)}
          />
        ))}
      </ol>
      {availableIds.map((id) => (
        <Label key={id} htmlFor={`${labelPrefix}-${id}`} className="flex items-center gap-2 text-sm">
          <Checkbox
            id={`${labelPrefix}-${id}`}
            aria-label={`Include ${nameFor(id)}`}
            checked={false}
            disabled={!editable}
            onChange={() => onChange([...memberIds, id])}
          />
          {nameFor(id)}
        </Label>
      ))}
      {!hasEligibleSelection ? (
        <p className="text-sm text-muted-foreground">Select at least one connected member.</p>
      ) : null}
    </div>
  );
}

function AssignmentMember({
  name,
  position,
  eligible,
  editable,
  last,
  onRemove,
  onMove,
}: {
  name: string;
  position: number;
  eligible: boolean;
  editable: boolean;
  last: boolean;
  onRemove: () => void;
  onMove: (offset: number) => void;
}) {
  const checkboxId = useId();
  return (
    <li className="flex items-center gap-2">
      <Label htmlFor={checkboxId} className="flex min-w-0 flex-1 items-center gap-2 text-sm">
        <Checkbox id={checkboxId} aria-label={`Include ${name}`} checked disabled={!editable} onChange={onRemove} />
        <span>
          {position}. {name}
        </span>
        {!eligible ? <span className="text-xs text-muted-foreground">Unavailable; skipped</span> : null}
      </Label>
      <Button
        type="button"
        variant="ghost"
        size="icon-sm"
        aria-label={`Move ${name} up`}
        disabled={!editable || position === 1}
        onClick={() => onMove(-1)}
      >
        <ArrowUp className="size-4" aria-hidden />
      </Button>
      <Button
        type="button"
        variant="ghost"
        size="icon-sm"
        aria-label={`Move ${name} down`}
        disabled={!editable || last}
        onClick={() => onMove(1)}
      >
        <ArrowDown className="size-4" aria-hidden />
      </Button>
    </li>
  );
}
