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
import { RAIL_LINE_CLASSNAME } from "./redesignFormat";
import { useTaskRunsContext } from "../taskRuns/taskRunsContext";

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
      className="flex size-5 items-center justify-center border-none bg-emerald-500/15 text-emerald-700 dark:bg-emerald-400/15 dark:text-emerald-300"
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
}) {
  const inlineRuns = Boolean(useTaskRunsContext());
  return (
    <TimelineItem step={1} className="group/column" data-testid="redesign-console-column-intake">
      <TimelineHeader className="flex w-full items-center gap-2">
        <TimelineSeparator className={cn(inlineRuns && RAIL_LINE_CLASSNAME)} />
        {inlineRuns ? <IntakeCompletedIndicator /> : <IntakeSourceIndicator source={source} />}
        <TimelineTitle className="font-semibold">Intake</TimelineTitle>
        <ColumnTimingMeta columnId="intake" timing={timing} />
      </TimelineHeader>
      <TimelineContent className="mt-2 text-foreground">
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
  const stageRunDesign = useStageRunDesign(organizationId);
  const collapsible = Boolean(useTaskRunsContext());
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
      className="[--frame-radius:var(--radius-lg)]"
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
      <FrameHeader className="relative flex flex-row items-center justify-between gap-2">
        <CollapsibleTrigger
          className="absolute inset-0 z-10 cursor-pointer rounded-[inherit]"
          aria-label="Toggle task description"
        />
        <div className="flex min-w-0 flex-1 items-center justify-between gap-2 [&_a]:relative [&_a]:z-20">{header}</div>
        <ChevronRight
          className="size-4 shrink-0 text-muted-foreground transition-transform duration-200 group-data-[state=open]/collapsible:rotate-90"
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
      className="flex shrink-0 items-center gap-1 text-[11px] font-medium text-muted-foreground"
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
