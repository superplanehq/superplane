import { FramePanel } from "@/components/reui/frame";
import type { OrgUserDisplay } from "@/lib/orgUserDisplay";
import { cn } from "@/lib/utils";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/ui/tooltip";
import { type ReactNode } from "react";

import { EmptyOwnerMark, OrgUserReference } from "../../../OrgUserReference";
import { OwnerAssignTrigger } from "../../../WorkOrderAssigneesPopover";
import { OwnerSpendValue } from "../../work-order-popup-redesign/popupShared";
import type { SplitRunFixture } from "../splitRunMocks";
import { useStageBoardLayout } from "../taskRuns/taskRunsContext";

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
  fixture,
  duration,
  spend,
  ...owner
}: OwnerProps & {
  fixture: SplitRunFixture;
  duration?: string;
  spend: { costUsd: string; tokensLabel: string };
}) {
  const stageBoard = useStageBoardLayout();
  return (
    <FramePanel
      className={cn(
        "flex flex-col gap-2 py-3",
        stageBoard && "mx-3 rounded-none !border-t !border-t-border px-0 dark:!border-t-[#353A3D]",
      )}
      data-testid="redesign-console-context"
    >
      <SummaryRow label="Owner" truncate={false}>
        <OwnerSummaryValue {...owner} plain={stageBoard} />
      </SummaryRow>
      <StartSummaryRow fixture={fixture} plain={stageBoard} />
      {duration ? <SummaryRow label="Duration">{duration}</SummaryRow> : null}
      <SummaryRow label="Spend">
        <OwnerSpendValue
          costUsd={spend.costUsd}
          usageByModel={fixture.usageByModel}
          usageByMachineType={fixture.usageByMachineType}
        />{" "}
        <span className={stageBoard ? undefined : "text-muted-foreground"}>· {spend.tokensLabel}</span>
      </SummaryRow>
    </FramePanel>
  );
}

/** The stage board shows the start time alone. Its tooltip still names who started the run. */
function StartSummaryRow({ fixture, plain }: { fixture: SplitRunFixture; plain: boolean }) {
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
                aria-label={plain ? `${time}, started by ${startedBy.name}` : `Started by ${startedBy.name}`}
                className="inline-flex shrink-0"
              >
                {plain ? time : <OrgUserReference display={startedBy} size="xs" showName={false} />}
              </span>
            </TooltipTrigger>
            <TooltipContent>Started by {startedBy.name}</TooltipContent>
          </Tooltip>
        ) : null}
        {startedBy && plain ? null : time}
      </span>
    </SummaryRow>
  );
}

function OwnerSummaryValue({
  organizationId,
  assigneeIds,
  owner,
  canEditOwner,
  ownerBusy,
  onOwnerSave,
  plain,
}: OwnerProps & { plain: boolean }) {
  const assigned = assigneeIds === undefined || assigneeIds.length > 0;
  const mark = ownerMark(owner, assigned, plain);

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

function ownerMark(owner: OrgUserDisplay, assigned: boolean, plain: boolean): ReactNode {
  if (!assigned) return <EmptyOwnerMark />;
  if (plain) return <span className="truncate">{owner.name}</span>;
  return <OrgUserReference display={owner} size="xs" nameClassName="text-[13px]" />;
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
