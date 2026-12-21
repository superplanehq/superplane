import { Frame, FrameHeader, FramePanel, FrameTitle } from "@/components/reui/frame";
import {
  TimelineContent,
  TimelineHeader,
  TimelineIndicator,
  TimelineItem,
  TimelineSeparator,
  TimelineTitle,
} from "@/components/reui/timeline";
import { cn } from "@/lib/utils";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/ui/collapsible";
import { Bot, Check, ChevronRight } from "lucide-react";
import { useState, type ReactNode } from "react";

import type { FilesFile } from "@/api-client";

import { addedByForSource, CREATED_MANUALLY, type SplitRunAddedBy, type SplitRunSource } from "../splitRunSource";
import { WorkOrderSplitRunDescription } from "../WorkOrderSplitRunDescription";
import { WorkOrderSourceRun, WorkOrderSplitRunSource } from "../WorkOrderSplitRunSource";
import { STAGE_COLUMN_LAYOUT, STAGE_MARKER, STAGE_OUTLINE_CARD } from "./stageBoardTone";

function IntakeCompletedIndicator() {
  return (
    <TimelineIndicator
      aria-hidden={false}
      className={cn("flex size-5 items-center justify-center border-none", STAGE_MARKER.completed)}
      data-testid="redesign-console-column-marker-intake"
      data-status="completed"
    >
      <span className="sr-only">Completed</span>
      <Check className="size-3" aria-hidden />
    </TimelineIndicator>
  );
}

export function IntakeTimelineEvent({
  source,
  description,
  canEdit,
  busy,
  onSave,
  files,
  organizationId,
  factoryId,
  orderId,
}: {
  source?: SplitRunSource;
  description?: string;
  canEdit: boolean;
  busy: boolean;
  onSave?: (next: string) => void | Promise<void>;
  files?: FilesFile[];
  organizationId?: string;
  factoryId?: string;
  orderId?: string;
}) {
  const layout = STAGE_COLUMN_LAYOUT;
  return (
    <TimelineItem step={1} className={cn("group/column", layout.item)} data-testid="redesign-console-column-intake">
      <TimelineHeader className="flex w-full items-center gap-2">
        <TimelineSeparator className={layout.rail} />
        <IntakeCompletedIndicator />
        <TimelineTitle className={layout.title}>Intake</TimelineTitle>
      </TimelineHeader>
      <TimelineContent className={cn("text-foreground", layout.content)}>
        <IntakeTaskDescription
          description={description}
          canEdit={canEdit}
          busy={busy}
          onSave={onSave}
          source={source}
          files={files}
          organizationId={organizationId}
          factoryId={factoryId}
          orderId={orderId}
        />
      </TimelineContent>
    </TimelineItem>
  );
}

/** Preview height so the timeline stays on screen. Show more reveals the rest. */
const TASK_DESCRIPTION_PREVIEW_PX = 160;

function IntakeTaskDescription({
  description,
  canEdit,
  busy,
  onSave,
  source,
  files,
  organizationId,
  factoryId,
  orderId,
}: {
  description?: string;
  canEdit: boolean;
  busy: boolean;
  onSave?: (next: string) => void | Promise<void>;
  source?: SplitRunSource;
  files?: FilesFile[];
  organizationId?: string;
  factoryId?: string;
  orderId?: string;
}) {
  const [open, setOpen] = useState(false);
  const hasBody = Boolean(description?.trim()) || canEdit;
  if (!hasBody && !source) {
    return null;
  }
  const header = (
    <>
      {source ? (
        <WorkOrderSplitRunSource compact source={source} />
      ) : (
        <FrameTitle className="text-[13px] font-medium">Task</FrameTitle>
      )}
      {source ? <IntakeAddedBy source={source} /> : null}
    </>
  );
  const panels = (
    <>
      {hasBody ? (
        <FramePanel>
          <WorkOrderSplitRunDescription
            description={description ?? ""}
            canEdit={canEdit}
            busy={busy}
            previewHeight={TASK_DESCRIPTION_PREVIEW_PX}
            fadeClassName="from-card via-card/90"
            onSave={onSave}
            files={files}
            organizationId={organizationId}
            factoryId={factoryId}
            orderId={orderId}
          />
        </FramePanel>
      ) : null}
      {source?.run ? (
        <FramePanel>
          <WorkOrderSourceRun source={source} />
        </FramePanel>
      ) : null}
    </>
  );
  return (
    <Frame
      variant="default"
      spacing="sm"
      stacked
      className={STAGE_OUTLINE_CARD}
      data-testid="redesign-console-task-description"
    >
      <CollapsibleIntake open={open} onOpenChange={setOpen} header={header} panels={panels} />
    </Frame>
  );
}

/** Keep Intake on one line until the user opens the description. */
function CollapsibleIntake({
  open,
  onOpenChange,
  header,
  panels,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  header: ReactNode;
  panels: ReactNode;
}) {
  return (
    <Collapsible open={open} onOpenChange={onOpenChange} className="group/collapsible">
      <FrameHeader className="group/intake relative flex flex-row items-center justify-between gap-2">
        <CollapsibleTrigger
          className="peer absolute inset-0 z-10 cursor-pointer rounded-[inherit] outline-none focus-visible:ring-2 focus-visible:ring-ring/50"
          aria-label="Toggle task description"
        />
        <div className="flex min-w-0 flex-1 items-center justify-between gap-2 [&_[data-testid=split-run-source]]:text-[13px] [&_a]:relative [&_a]:z-20">
          {header}
        </div>
        {/* The design shows a bare line. The chevron appears on hover, focus, and while open. */}
        <ChevronRight
          className="size-4 shrink-0 text-muted-foreground opacity-0 transition duration-200 group-hover/intake:opacity-100 group-data-[state=open]/collapsible:rotate-90 group-data-[state=open]/collapsible:opacity-100 peer-focus-visible:opacity-100"
          aria-hidden
        />
      </FrameHeader>
      <CollapsibleContent>{panels}</CollapsibleContent>
    </Collapsible>
  );
}

function IntakeAddedBy({ source }: { source: SplitRunSource }) {
  const addedBy = addedByForSource(source);
  return (
    <span
      className="flex shrink-0 items-center gap-1 text-[12px] font-normal text-muted-foreground"
      data-testid="redesign-console-intake-added-by"
    >
      {addedBy.kind === "intake" || addedBy.kind === "automation" ? <Bot className="size-3" aria-hidden /> : null}
      <span>{addedByLabel(addedBy)}</span>
    </span>
  );
}

function addedByLabel(addedBy: SplitRunAddedBy): string {
  if (addedBy.kind === "intake") {
    return `Intake ${addedBy.name}`;
  }
  if (addedBy.kind === "imported") {
    return `Imported by ${addedBy.personName}`;
  }
  if (addedBy.kind === "mcp" || addedBy.kind === "automation") {
    return addedBy.name;
  }
  return CREATED_MANUALLY;
}
