import {
  Timeline,
  TimelineContent,
  TimelineHeader,
  TimelineIndicator,
  TimelineItem,
  TimelineSeparator,
  TimelineTitle,
} from "@/components/reui/timeline";
import { Badge } from "@/components/reui/badge";
import { cn } from "@/lib/utils";
import { Check, Circle, Clock, LoaderCircle, X } from "lucide-react";
import { type ReactNode } from "react";

import type {
  FactoriesFactoryPullRequest,
  FactoriesFactoryStageRun,
  FactoriesWorkOrderArtifact,
  FilesFile,
} from "@/api-client";
import type { ManualCustomAutomation } from "../../../lib/customAutomation";

import { type SplitRunFixture, type SplitRunPhase } from "../splitRunMocks";
import { eligibleColumnAutomations } from "../../../lib/customAutomationEligibility";
import type { SplitRunSource } from "../splitRunSource";
import { ConsoleSummaryPanel } from "./ConsoleSummaryPanel";
import { timingsForConsoleColumns, type ColumnTiming } from "./columnTiming";
import { ConsoleAutomationRunCard } from "./ConsoleAutomationRunCard";
import { ColumnTimingMeta } from "./consoleColumnTiming";
import { IntakeTimelineEvent } from "./consoleIntake";
import {
  allStages,
  automationsFromStages,
  isConsoleCreationStage,
  outcomeSummary,
  stagesByConsoleColumn,
  stagesFromFixture,
  type ConsoleAutomation,
  type ConsoleColumnId,
} from "./automationsViewModel";
import { META_TEXT_CLASSNAME, RAIL_LINE_CLASSNAME } from "./redesignFormat";
import { isActiveStageRun } from "@/hooks/useFactoryStageRuns";
import { backlogCollapsed, taskRunsForColumn } from "../taskRuns/taskRuns";
import { ColumnRunList, IdleManualAutomation } from "./consoleColumnRuns";
import { useTaskRunsContext } from "../taskRuns/taskRunsContext";

/**
 * Variant B: automation console. Backlog, Implement, Verify, and Done sit
 * on a timeline. Each card is the latest run of one automation, seen
 * through its agent. The header carries status and the summed duration. The
 * body is the same marker list on a finished run and on a running one. A
 * running step is the live row. The footer carries start time, live
 * spend, model, and Retry or Stop. Canvas nodes are not shown on this tab.
 * Columns the task has not reached read "Not started". A sticky Frame
 * holds the task status, spend, checks, and outputs.
 */
type AutomationsConsoleVariantProps = {
  fixture: SplitRunFixture;
  organizationId?: string;
  factoryId?: string;
  orderId?: string;
  factoryKey?: string;
  orderNumber?: string;
  lineId?: string;
  /** Task description markdown shown in the Intake event. */
  taskDescription?: string;
  canEditDescription?: boolean;
  descriptionBusy?: boolean;
  onDescriptionSave?: (next: string) => void | Promise<void>;
  owner?: SplitRunFixture["owner"];
  assigneeIds?: string[];
  canEditOwner?: boolean;
  ownerBusy?: boolean;
  onOwnerSave?: (assigneeIds: string[]) => Promise<void>;
  source?: SplitRunSource;
  files?: FilesFile[];
  /** Pull requests tracked on this task, for the summary panel. */
  pullRequests?: FactoriesFactoryPullRequest[];
  /** Every artifact on this task, for the summary panel. */
  artifacts?: FactoriesWorkOrderArtifact[];
  /** Decision note and actions for the summary panel. */
  panelReview?: ReactNode;
  /** True when this person can cancel a live canvas run. */
  canStopRun?: boolean;
  manualCustomAutomations?: readonly ManualCustomAutomation[];
  actionBusy?: boolean;
  onStopRun?: (run: { appId: string; runId: string }) => void;
  /** Reruns a failed line step. The card footer Retry uses this. */
  onRerunStep?: (phase: SplitRunPhase) => void;
};

export function AutomationsConsoleVariant({
  fixture,
  organizationId,
  factoryId,
  orderId,
  factoryKey,
  orderNumber,
  taskDescription,
  canEditDescription = false,
  descriptionBusy = false,
  onDescriptionSave,
  owner,
  assigneeIds,
  canEditOwner = false,
  ownerBusy = false,
  onOwnerSave,
  source,
  files,
  pullRequests,
  artifacts,
  panelReview,
  canStopRun = false,
  manualCustomAutomations = [],
  actionBusy = false,
  onStopRun,
  onRerunStep,
}: AutomationsConsoleVariantProps) {
  const outcome = outcomeSummary(fixture);
  const groups = stagesFromFixture(fixture);
  const stages = allStages(groups);
  const taskRuns = useTaskRunsContext()?.runs;
  const columns = consoleColumns(groups, fixture.footer.run?.appId, fixture.stageColumns, taskRuns);
  const currentColumn = reachedColumns(columns);
  const markers = columns.map((column, index) => columnMarker(column, index, currentColumn));
  const anyLive = hasLiveAutomation(columns);
  const expandIdleCards = !anyLive && (fixture.lineStatus === "pending" || fixture.footerTone === "draft");
  const liveRun = liveRunTarget(fixture);
  const stopLiveRun = liveRunStop(canStopRun, onStopRun, liveRun);
  const showIntake = Boolean(source) || Boolean(taskDescription?.trim()) || canEditDescription;

  return (
    <div className="grid gap-5 lg:grid-cols-[minmax(0,1fr)_340px]" data-testid="redesign-console-variant">
      <ConsoleTimeline
        fixture={fixture}
        columns={columns}
        markers={markers}
        currentColumn={currentColumn}
        expandIdleCards={expandIdleCards}
        showIntake={showIntake}
        source={source}
        taskDescription={taskDescription}
        canEditDescription={canEditDescription}
        descriptionBusy={descriptionBusy}
        onDescriptionSave={onDescriptionSave}
        files={files}
        organizationId={organizationId}
        factoryId={factoryId}
        orderId={orderId}
        factoryKey={factoryKey}
        orderNumber={orderNumber}
        canStopRun={canStopRun}
        manualCustomAutomations={manualCustomAutomations}
        actionBusy={actionBusy}
        onStopRun={onStopRun}
        onRerunStep={onRerunStep}
      />
      <ConsoleSummaryPanel
        fixture={fixture}
        outcome={outcome}
        stages={stages}
        pullRequests={pullRequests}
        artifacts={artifacts}
        panelReview={panelReview}
        source={source}
        actionBusy={actionBusy}
        onStopLiveRun={stopLiveRun}
        organizationId={organizationId}
        assigneeIds={assigneeIds}
        owner={owner}
        canEditOwner={canEditOwner}
        ownerBusy={ownerBusy}
        onOwnerSave={onOwnerSave}
      />
    </div>
  );
}

const CONSOLE_COLUMNS = [
  { id: "backlog", title: "Backlog" },
  { id: "implement", title: "Implement" },
  { id: "verify", title: "Verify" },
  { id: "done", title: "Done" },
] as const;

interface ConsoleColumn {
  id: ConsoleColumnId;
  title: string;
  automations: ConsoleAutomation[];
  /** Automation runs on the task, one row each. Empty when the stage board redesign is off. */
  taskRuns: FactoriesFactoryStageRun[];
}

function liveRunStop(
  canStopRun: boolean,
  onStopRun: AutomationsConsoleVariantProps["onStopRun"],
  liveRun: { appId: string; runId: string } | undefined,
) {
  if (!canStopRun || !onStopRun || !liveRun) {
    return undefined;
  }
  return () => onStopRun(liveRun);
}

/**
 * Task stages sit in the column named after them. A column app uses the
 * column it is installed on. The create-task stage is omitted; the Intake
 * event shows it. Pull request activity sits in Verify, except factory
 * PR Closure and an app installed on another column.
 */
function consoleColumns(
  groups: ReturnType<typeof stagesFromFixture>,
  closerAppId?: string,
  stageColumns?: Array<{ id: string; title: string }>,
  taskRuns: FactoriesFactoryStageRun[] = [],
): ConsoleColumn[] {
  const orderedColumns = stageColumns?.length ? stageColumns : [...CONSOLE_COLUMNS];
  const byColumn = stagesByConsoleColumn(
    groups,
    closerAppId,
    orderedColumns.map((column) => column.id),
  );
  const columnIds = orderedColumns.map((column) => column.id);
  return orderedColumns.map((column) => ({
    id: column.id,
    title: column.title,
    automations: automationsFromStages(byColumn[column.id].filter((stage) => !isConsoleCreationStage(stage))),
    taskRuns: taskRunsForColumn(taskRuns, column.id, columnIds),
  }));
}

function ConsoleTimeline({
  fixture,
  columns,
  markers,
  currentColumn,
  expandIdleCards,
  showIntake,
  source,
  taskDescription,
  canEditDescription,
  descriptionBusy,
  onDescriptionSave,
  files,
  organizationId,
  factoryId,
  orderId,
  factoryKey,
  orderNumber,
  canStopRun,
  manualCustomAutomations,
  actionBusy,
  onStopRun,
  onRerunStep,
}: {
  fixture: SplitRunFixture;
  columns: ConsoleColumn[];
  markers: ColumnMarker[];
  currentColumn: number;
  expandIdleCards: boolean;
  showIntake: boolean;
  source?: SplitRunSource;
  taskDescription?: string;
  canEditDescription: boolean;
  descriptionBusy: boolean;
  onDescriptionSave?: (next: string) => void | Promise<void>;
  files?: FilesFile[];
  organizationId?: string;
  factoryId?: string;
  orderId?: string;
  factoryKey?: string;
  orderNumber?: string;
  canStopRun: boolean;
  manualCustomAutomations: readonly ManualCustomAutomation[];
  actionBusy: boolean;
  onStopRun?: (run: { appId: string; runId: string }) => void;
  onRerunStep?: (phase: SplitRunPhase) => void;
}) {
  const offset = showIntake ? 1 : 0;
  const timings = timingsForConsoleColumns(fixture);
  return (
    <section className="flex min-w-0 flex-col gap-4">
      <Timeline value={reachedColumnCount(markers) + offset} className="pl-1">
        {showIntake ? (
          <IntakeTimelineEvent
            source={source}
            description={taskDescription}
            canEdit={canEditDescription}
            busy={descriptionBusy}
            onSave={onDescriptionSave}
            files={files}
            organizationId={organizationId}
            factoryId={factoryId}
            orderId={orderId}
            timing={timings.intake}
          />
        ) : null}
        {columns.map((column, index) => (
          <ColumnTimelineItem
            key={column.id}
            column={column}
            index={index}
            step={index + 1 + offset}
            marker={markers[index]}
            currentColumn={currentColumn}
            timing={timings[column.id]}
            fixture={fixture}
            organizationId={organizationId}
            factoryId={factoryId}
            orderId={orderId}
            factoryKey={factoryKey}
            orderNumber={orderNumber}
            expandIdle={expandIdleCards && index + 1 === currentColumn}
            canStopRun={canStopRun}
            manualCustomAutomations={manualCustomAutomations}
            actionBusy={actionBusy}
            onStopRun={onStopRun}
            onRerunStep={onRerunStep}
          />
        ))}
      </Timeline>
    </section>
  );
}

function ColumnTimelineItem({
  column,
  index,
  step,
  marker,
  currentColumn,
  timing,
  fixture,
  organizationId,
  factoryId,
  orderId,
  factoryKey,
  orderNumber,
  expandIdle,
  canStopRun,
  manualCustomAutomations,
  actionBusy,
  onStopRun,
  onRerunStep,
}: {
  column: ConsoleColumn;
  index: number;
  step: number;
  marker: ColumnMarker;
  currentColumn: number;
  timing?: ColumnTiming;
  fixture: SplitRunFixture;
  organizationId?: string;
  factoryId?: string;
  orderId?: string;
  factoryKey?: string;
  orderNumber?: string;
  expandIdle: boolean;
  canStopRun: boolean;
  manualCustomAutomations: readonly ManualCustomAutomation[];
  actionBusy: boolean;
  onStopRun?: (run: { appId: string; runId: string }) => void;
  onRerunStep?: (phase: SplitRunPhase) => void;
}) {
  const emptyCopy = emptyColumnCopy(column.id, index, currentColumn, fixture);
  const eligibleManualAutomations = eligibleColumnAutomations(manualCustomAutomations, column.id, fixture);
  const manualById = new Map(eligibleManualAutomations.map((automation) => [automation.id, automation]));
  const runAppIds = new Set(
    column.automations.flatMap((automation) => automation.runs.flatMap((run) => run.appId ?? [])),
  );
  const idleManualAutomations = eligibleManualAutomations.filter((automation) => !runAppIds.has(automation.id));
  const automationCount = column.automations.length + idleManualAutomations.length + column.taskRuns.length;
  const runCount = column.automations.length + column.taskRuns.length;
  const canRunManual = Boolean(canStopRun && organizationId && factoryId && orderId);
  const inlineRuns = Boolean(useTaskRunsContext());
  return (
    <TimelineItem step={step} className="group/column" data-testid={`redesign-console-column-${column.id}`}>
      <TimelineHeader className="flex w-full items-center gap-2">
        <TimelineSeparator className={cn(inlineRuns && RAIL_LINE_CLASSNAME)} />
        <ColumnStatusIndicator marker={marker} columnId={column.id} tinted={inlineRuns} />
        <TimelineTitle className="font-semibold">{column.title}</TimelineTitle>
        {automationCount > 0 ? (
          <Badge variant="secondary" className="h-5 min-w-5 px-1.5">
            {automationCount}
          </Badge>
        ) : null}
        <ColumnTimingMeta columnId={column.id} timing={timing} />
      </TimelineHeader>
      <TimelineContent className="mt-2 flex flex-col gap-3 text-foreground">
        {automationCount === 0 ? (
          emptyCopy ? (
            <span className={META_TEXT_CLASSNAME}>{emptyCopy}</span>
          ) : null
        ) : (
          <ColumnRunList
            automations={column.automations}
            taskRuns={column.taskRuns}
            collapsed={inlineRuns && backlogCollapsed(column.id, index + 1 < currentColumn, runCount)}
            renderCard={(automation) => (
              <ConsoleAutomationRunCard
                key={automation.id}
                automation={automation}
                phase={fixture.phases.find((entry) => entry.id === automation.latest.id)}
                phases={fixture.phases}
                organizationId={organizationId}
                factoryId={factoryId}
                orderId={orderId}
                factoryKey={factoryKey}
                orderNumber={orderNumber}
                expandIdle={expandIdle}
                canStopRun={canStopRun}
                actionBusy={actionBusy}
                onStopRun={onStopRun}
                onRerunStep={onRerunStep}
                manualRun={canRunManual ? manualById.get(automation.latest.appId ?? "") : undefined}
              />
            )}
          />
        )}
        {canRunManual
          ? idleManualAutomations.map((automation) => (
              <IdleManualAutomation
                key={automation.id}
                automation={automation}
                organizationId={organizationId!}
                factoryId={factoryId!}
                orderId={orderId!}
              />
            ))
          : null}
      </TimelineContent>
    </TimelineItem>
  );
}

/** Empty Backlog after Intake is not skipped; the creation stage already ran. */
function emptyColumnCopy(
  columnId: ConsoleColumnId,
  index: number,
  currentColumn: number,
  fixture: SplitRunFixture,
): string | undefined {
  if (columnId === "backlog" && fixture.phases.some((phase) => isConsoleCreationStage(phase))) {
    return undefined;
  }
  return index + 1 < currentColumn ? "Skipped" : "Not started";
}

/** Timeline steps to fill: through the last column that has a run. */
function reachedColumns(columns: ConsoleColumn[]): number {
  const reached = columns
    .map((column) => column.automations.length > 0 || column.taskRuns.length > 0)
    .lastIndexOf(true);
  return reached + 1;
}

/** The run the summary-panel Stop cancels: the running phase, else the footer's live run. */
function liveRunTarget(fixture: SplitRunFixture): { appId: string; runId: string } | undefined {
  const phase = fixture.phases.find((entry) => entry.status === "running" && entry.appId && entry.runId);
  if (phase?.appId && phase.runId) {
    return { appId: phase.appId, runId: phase.runId };
  }
  return fixture.footer.kind === "running" ? fixture.footer.run : undefined;
}

function hasLiveAutomation(columns: ConsoleColumn[]): boolean {
  return columns.some((column) =>
    column.automations.some((automation) => {
      const status = automation.latest.status;
      return status === "running" || status === "waiting";
    }),
  );
}

type ColumnMarker = "completed" | "running" | "waiting" | "failed" | "cancelled" | "pending";

/**
 * Rail marker for one console column. Composition matches ReUI
 * solution-agents-3: size-5 disk, size-3 icon, indicator in the header.
 */
function columnMarker(column: ConsoleColumn, index: number, currentColumn: number): ColumnMarker {
  // A failed automation run is optional work. Only a live run changes the marker.
  if (column.taskRuns.some(isActiveStageRun)) return "running";
  if (column.automations.length === 0) {
    return index + 1 < currentColumn || column.taskRuns.length > 0 ? "completed" : "pending";
  }
  const statuses = column.automations.map((automation) => automation.latest.status);
  if (statuses.some((status) => status === "running")) return "running";
  if (statuses.some((status) => status === "waiting")) return "waiting";
  if (statuses.some((status) => status === "failed")) return "failed";
  if (statuses.some((status) => status === "cancelled")) return "cancelled";
  if (statuses.every((status) => status === "pending")) return "pending";
  return "completed";
}

/** Fill the rail through every started column, including failed and running. */
function reachedColumnCount(markers: ColumnMarker[]): number {
  const firstPending = markers.findIndex((marker) => marker === "pending");
  return firstPending === -1 ? markers.length : firstPending;
}

const COLUMN_MARKER_LABEL: Record<ColumnMarker, string> = {
  completed: "Completed",
  running: "Running",
  waiting: "Waiting",
  failed: "Failed",
  cancelled: "Stopped",
  pending: "Not started",
};

const TINTED_MARKER_CLASSNAME: Record<ColumnMarker, string> = {
  completed: "bg-emerald-500/15 text-emerald-700 dark:bg-emerald-400/15 dark:text-emerald-300",
  running: "bg-sky-500/15 text-sky-700 dark:bg-sky-400/15 dark:text-sky-300",
  waiting: "bg-amber-500/15 text-amber-700 dark:bg-amber-400/15 dark:text-amber-300",
  failed: "bg-red-500/15 text-red-700 dark:bg-red-400/15 dark:text-red-300",
  cancelled: "bg-muted text-muted-foreground",
  pending: "bg-muted text-muted-foreground/60 ring-1 ring-inset ring-border",
};

function markerClassName(marker: ColumnMarker, tinted: boolean) {
  if (tinted) return TINTED_MARKER_CLASSNAME[marker];
  if (marker === "pending") return "bg-muted text-muted-foreground";
  return "bg-foreground text-background group-data-completed/timeline-item:bg-foreground group-data-completed/timeline-item:text-background";
}

function ColumnStatusIndicator({
  marker,
  columnId,
  tinted,
}: {
  marker: ColumnMarker;
  columnId: string;
  tinted: boolean;
}) {
  return (
    <TimelineIndicator
      aria-hidden={false}
      className={cn("flex size-5 items-center justify-center border-none", markerClassName(marker, tinted))}
      data-testid={`redesign-console-column-marker-${columnId}`}
      data-status={marker}
    >
      <span className="sr-only">{COLUMN_MARKER_LABEL[marker]}</span>
      {marker === "completed" ? <Check className="size-3" aria-hidden /> : null}
      {marker === "running" ? <LoaderCircle className="size-3 animate-spin" aria-hidden /> : null}
      {marker === "waiting" ? <Clock className="size-3" aria-hidden /> : null}
      {marker === "failed" || marker === "cancelled" ? <X className="size-3" aria-hidden /> : null}
      {marker === "pending" ? <Circle className="size-3" aria-hidden /> : null}
    </TimelineIndicator>
  );
}
