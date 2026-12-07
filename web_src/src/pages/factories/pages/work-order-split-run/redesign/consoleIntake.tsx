import { Frame, FrameHeader, FramePanel, FrameTitle } from "@/components/reui/frame";
import {
  TimelineContent,
  TimelineHeader,
  TimelineIndicator,
  TimelineItem,
  TimelineSeparator,
  TimelineTitle,
} from "@/components/reui/timeline";
import superplaneMark from "@/assets/superplane-mark.svg";
import { logoDarkInvertClass } from "@/lib/logoDarkMode";
import { cn } from "@/lib/utils";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/ui/collapsible";
import { Bot, Check, ChevronRight } from "lucide-react";
import { useState, type ReactNode } from "react";

import type { FilesFile } from "@/api-client";

import {
  addedByForSource,
  CREATED_MANUALLY,
  type SplitRunAddedBy,
  type SplitRunSource,
  isMonochromeSourceLogo,
} from "../splitRunSource";
import { WorkOrderSplitRunDescription } from "../WorkOrderSplitRunDescription";
import { WorkOrderSourceRun, WorkOrderSplitRunSource } from "../WorkOrderSplitRunSource";
import { useStageRunDesign } from "@/hooks/useStageRunDesign";
import type { ColumnTiming } from "./columnTiming";
import { ColumnTimingMeta } from "./consoleColumnTiming";
import { CLASSIC_COLUMN_LAYOUT, STAGE_COLUMN_LAYOUT, STAGE_MARKER, STAGE_OUTLINE_CARD } from "./stageBoardTone";
import { useStageBoardLayout } from "../taskRuns/taskRunsContext";

function intakeSourceIcon(source?: SplitRunSource): { src: string; alt: string } {
  if (source?.kind === "intake" || source?.kind === "mcp" || source?.kind === "automation") {
    return { src: source.iconSrc, alt: source.iconAlt };
  }
  return { src: superplaneMark, alt: "SuperPlane" };
}

/** Invert a dark logo on the foreground disk. The disk is light in dark mode. */
function intakeMarkerIconClass(icon: { src: string; alt: string }): string | undefined {
  if (!isMonochromeSourceLogo(icon.alt) && !logoDarkInvertClass(icon.src)) {
    return undefined;
  }
  return "brightness-0 invert dark:brightness-100 dark:invert-0";
}

function IntakeSourceIndicator({ source }: { source?: SplitRunSource }) {
  const icon = intakeSourceIcon(source);
  return (
    <TimelineIndicator
      aria-hidden={false}
      className="flex size-5 items-center justify-center overflow-hidden border-none bg-foreground"
      data-testid="redesign-console-column-marker-intake"
    >
      <img src={icon.src} alt="" className={cn("size-3.5 object-contain", intakeMarkerIconClass(icon))} />
      <span className="sr-only">{icon.alt}</span>
    </TimelineIndicator>
  );
}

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
  timing,
  relationships,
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
  timing?: ColumnTiming;
  relationships?: ReactNode;
}) {
  const inlineRuns = useStageBoardLayout();
  const layout = inlineRuns ? STAGE_COLUMN_LAYOUT : CLASSIC_COLUMN_LAYOUT;
  return (
    <TimelineItem step={1} className={cn("group/column", layout.item)} data-testid="redesign-console-column-intake">
      <TimelineHeader className="flex w-full items-center gap-2">
        <TimelineSeparator className={layout.rail} />
        {inlineRuns ? <IntakeCompletedIndicator /> : <IntakeSourceIndicator source={source} />}
        <TimelineTitle className={layout.title}>Intake</TimelineTitle>
        {layout.timing ? <ColumnTimingMeta columnId="intake" timing={timing} /> : null}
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
        {relationships}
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
  const stageRunDesign = useStageRunDesign(organizationId);
  const collapsible = useStageBoardLayout();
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
      {source ? (
        <IntakeAddedBy source={source} className={collapsible ? "text-[12px] font-normal" : undefined} />
      ) : null}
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
      {source?.run && stageRunDesign ? (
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
      className={collapsible ? STAGE_OUTLINE_CARD : "[--frame-radius:var(--radius-lg)]"}
      data-testid="redesign-console-task-description"
    >
      {collapsible ? (
        <CollapsibleIntake open={open} onOpenChange={setOpen} header={header} panels={panels} />
      ) : (
        <>
          <FrameHeader className="flex flex-row items-center justify-between gap-2">{header}</FrameHeader>
          {panels}
        </>
      )}
    </Frame>
  );
}

/** The task-runs layout shows Intake as one line. The description opens on request. */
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

function IntakeAddedBy({ source, className }: { source: SplitRunSource; className?: string }) {
  const addedBy = addedByForSource(source);
  return (
    <span
      className={cn("flex shrink-0 items-center gap-1 text-[11px] font-medium text-muted-foreground", className)}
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
