import { FramePanel } from "@/components/reui/frame";
import type { OrgUserDisplay } from "@/lib/orgUserDisplay";
import { cn } from "@/lib/utils";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/ui/tooltip";
import { type ReactNode } from "react";

import { EmptyOwnerMark } from "../../../OrgUserReference";
import { OwnerAssignTrigger } from "../../../WorkOrderAssigneesPopover";
import { OwnerSpendValue } from "../../work-order-popup-redesign/popupShared";
import type { SplitRunFixture } from "../splitRunMocks";

type OwnerProps = {
  organizationId?: string;
  assigneeIds: string[] | undefined;
  owner: OrgUserDisplay;
  canEditOwner: boolean;
  ownerBusy: boolean;
  onOwnerSave?: (assigneeIds: string[]) => Promise<void>;
};

/** Reference details at the bottom of the panel: owner, start, duration, and spend. */
export function ConsoleSummaryContext({
  labelControl,
  fixture,
  duration,
  spend,
  ...owner
}: OwnerProps & {
  labelControl?: ReactNode;
  fixture: SplitRunFixture;
  duration?: string;
  spend: { costUsd: string; tokensLabel: string };
}) {
  return (
    <FramePanel
      className={cn(
        "flex flex-col gap-2 py-3",
        "mx-3 rounded-none !border-t !border-t-border px-0 dark:!border-t-[#353A3D]",
      )}
      data-testid="redesign-console-context"
    >
      <SummaryRow label="Owner" truncate={false}>
        <OwnerSummaryValue {...owner} />
      </SummaryRow>
      {labelControl}
      <StartSummaryRow fixture={fixture} />
      {duration ? <SummaryRow label="Duration">{duration}</SummaryRow> : null}
      <SummaryRow label="Spend">
        <OwnerSpendValue
          costUsd={spend.costUsd}
          usageByModel={fixture.usageByModel}
          usageByMachineType={fixture.usageByMachineType}
        />{" "}
        <span>· {spend.tokensLabel}</span>
      </SummaryRow>
    </FramePanel>
  );
}

/** The stage board shows the start time alone. Its tooltip still names who started the run. */
function StartSummaryRow({ fixture }: { fixture: SplitRunFixture }) {
  const startedBy = fixture.startedBy && !fixture.autoStarted ? fixture.startedBy : undefined;
  const time = fixture.startedLabel.replace(/^Started\s+/i, "");
  return (
    <SummaryRow label={fixture.autoStarted ? "Auto-started" : "Started"} truncate={false}>
      <span className="inline-flex items-center gap-1.5 tabular-nums">
        {startedBy ? (
          <Tooltip>
            <TooltipTrigger asChild>
              <span
                tabIndex={0}
                role="img"
                aria-label={`${time}, started by ${startedBy.name}`}
                className="inline-flex shrink-0"
              >
                {time}
              </span>
            </TooltipTrigger>
            <TooltipContent>Started by {startedBy.name}</TooltipContent>
          </Tooltip>
        ) : (
          time
        )}
      </span>
    </SummaryRow>
  );
}

function OwnerSummaryValue({ organizationId, assigneeIds, owner, canEditOwner, ownerBusy, onOwnerSave }: OwnerProps) {
  const assigned = assigneeIds === undefined || assigneeIds.length > 0;
  const mark = assigned ? <span className="truncate">{owner.name}</span> : <EmptyOwnerMark />;

  if (!canEditOwner || !organizationId || !onOwnerSave) {
    return mark;
  }

  return (
    <OwnerAssignTrigger
      organizationId={organizationId}
      selectedIds={assigneeIds ?? []}
      canAssign
      isSaving={ownerBusy}
      onSave={onOwnerSave}
      align="end"
      label={assigneeIds && assigneeIds.length > 0 ? `Owner: ${owner.name}` : "Assign owner"}
      testId="task-edit-owner"
    >
      {mark}
    </OwnerAssignTrigger>
  );
}

function SummaryRow({ label, children, truncate = true }: { label: string; children: ReactNode; truncate?: boolean }) {
  return (
    <div className="flex items-baseline justify-between gap-3 text-[13px]">
      <span className="shrink-0 text-muted-foreground">{label}</span>
      <span
        className={cn(
          "min-w-0 max-w-full text-right text-foreground",
          truncate ? "truncate tabular-nums" : "flex justify-end overflow-x-hidden",
        )}
      >
        {children}
      </span>
    </div>
  );
}
