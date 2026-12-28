import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";

import type { FactoriesFactoryStageRun, FilesFile } from "@/api-client";
import { Button } from "@/components/ui/button";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useWorkOrder } from "@/hooks/useFactoryData";

import type { ManualCustomAutomation } from "../../lib/customAutomation";
import { TaskLabels } from "../../TaskLabels";
import type { IntentAnalysisChat } from "./WorkOrderIntentDocument";
import { phasesWithRunArtifacts } from "./attachStreamArtifacts";
import { AutomationsConsoleVariant } from "./redesign/AutomationsConsoleVariant";
import { BacklogCustomRunCards } from "./BacklogCustomRunCards";
import { useSplitRunStreamArtifacts } from "./useSplitRunStreamArtifacts";
import { SPLIT_RUN_ANALYZING_NOTE } from "./splitRunFooter";
import type { SplitRunFixture } from "./splitRunMocks";
import { refinePopupShowsAutomations } from "./splitRunPopupModel";
import type { SplitRunFooterActions } from "./useSplitRunFooterActions";
import type { useSplitRunPopupData } from "./useSplitRunPopupData";
import type { useSplitRunWorkOrderEdits } from "./useSplitRunWorkOrderEdits";
import { WorkOrderSplitRunOverview } from "./WorkOrderSplitRunOverview";
import { consoleColumnList } from "./redesign/consoleColumns";
import { phasesWithoutTaskRuns, placedTaskRuns } from "./taskRuns/taskRuns";
import { TaskChatPanel } from "./TaskChatPanel";
import { useExperimentalFeature } from "@/hooks/useExperimentalFeature";
import { FEATURE_TASK_CHAT } from "@/lib/experimentalFeatures";
import type { RenderConversation } from "./WorkOrderIntentRequest";
import type { ComposerCreditVerdict } from "./splitRunFooter";
import { TaskRunsLoadError } from "./taskRuns/TaskRunsLoadError";
import { TaskRunsProvider } from "./taskRuns/TaskRunsProvider";
import { useTaskRunsContext } from "./taskRuns/taskRunsContext";

type SplitRunPopupTabsProps = {
  fixture: SplitRunFixture;
  edits: ReturnType<typeof useSplitRunWorkOrderEdits>;
  popupData: ReturnType<typeof useSplitRunPopupData>;
  organizationId?: string;
  factoryId?: string;
  factoryKey?: string;
  orderId?: string;
  orderNumber?: string;
  lineId?: string;
  canUpdate: boolean;
  manualCustomAutomations?: readonly ManualCustomAutomation[];
  backlogCustomRunsStatus?: { isError: boolean; isFetching: boolean; retry: () => void };
  footerActions: SplitRunFooterActions;
  resultFooter?: ReactNode;
  sidebarNote?: ReactNode;
  analysis?: IntentAnalysisChat;
  sourceOnly?: boolean;
  creditVerdict?: ComposerCreditVerdict;
  /** Decision note and actions for the console summary panel. */
  panelReview?: ReactNode;
  header: (views: ReactNode, labelControl?: ReactNode) => ReactNode;
};

function SplitRunPopupOverview({
  fixture,
  edits,
  popupData,
  organizationId,
  factoryId,
  factoryKey,
  orderId,
  orderNumber,
  files,
  resultFooter,
  sidebarNote,
  analysis,
  sourceOnly,
  automationRuns,
  renderConversation,
}: Pick<
  SplitRunPopupTabsProps,
  | "fixture"
  | "edits"
  | "popupData"
  | "organizationId"
  | "factoryId"
  | "factoryKey"
  | "orderId"
  | "orderNumber"
  | "resultFooter"
  | "sidebarNote"
  | "analysis"
  | "sourceOnly"
> & { files?: FilesFile[]; automationRuns?: ReactNode; renderConversation?: RenderConversation }) {
  return (
    <WorkOrderSplitRunOverview
      title={edits.title}
      description={edits.description}
      artifacts={popupData.artifacts}
      artifactsLoading={popupData.artifactsLoading}
      pullRequests={popupData.pullRequests}
      pullRequestsLoading={popupData.pullRequestsLoading}
      pullRequestsError={popupData.pullRequestsError}
      checks={fixture.checks}
      isAnalyzing={fixture.footer.note?.headline === SPLIT_RUN_ANALYZING_NOTE.headline}
      organizationId={organizationId}
      factoryId={factoryId}
      factoryKey={factoryKey}
      orderId={orderId}
      orderNumber={orderNumber}
      files={files}
      expandFirstCheck={fixture.footer.kind === "draft"}
      resultFooter={resultFooter}
      analysis={analysis}
      source={fixture.source}
      showContextSidebar={sourceOnly || fixture.footer.kind !== "draft"}
      sourceOnly={sourceOnly}
      canEditDescription={sourceOnly ? edits.canEditDescription : undefined}
      descriptionBusy={sourceOnly ? edits.descriptionBusy : undefined}
      onDescriptionSave={sourceOnly ? edits.saveDescription : undefined}
      sidebarNote={sidebarNote}
      automationRuns={automationRuns}
      renderConversation={renderConversation}
    />
  );
}

/**
 * Unified task popup content. One timeline tells the task's life: creation
 * with the description, analysis, implement, verify, done. The sticky
 * summary panel carries status, owner, spend, outputs, and the decision
 * actions. A draft with Planning on keeps the refinement view instead.
 */
export function SplitRunPopupTabs(props: SplitRunPopupTabsProps) {
  const { organizationId, factoryId, factoryKey, orderId, orderNumber, lineId, canUpdate, fixture } = props;
  return (
    <TaskRunsProvider
      organizationId={organizationId}
      factoryId={factoryId}
      factoryKey={factoryKey}
      orderId={orderId}
      orderNumber={orderNumber}
      lineId={lineId}
      phases={fixture.phases}
      canRetry={canUpdate}
    >
      {(taskRuns) => <SplitRunPopupTabsContent {...props} taskRuns={taskRuns} />}
    </TaskRunsProvider>
  );
}

/** Phases with their stream artifacts. A run row replaces the card of a run that has a column. */
function useConsoleFixture(
  fixture: SplitRunFixture,
  taskRuns: FactoriesFactoryStageRun[],
  organizationId?: string,
  factoryId?: string,
  orderId?: string,
) {
  const artifactIndex = useSplitRunStreamArtifacts(organizationId, factoryId, orderId);
  return useMemo(() => {
    const withArtifacts = phasesWithRunArtifacts(fixture.phases, artifactIndex);
    const columnIds = consoleColumnList(fixture.stageColumns).map((column) => column.id);
    const placed = placedTaskRuns(taskRuns, columnIds);
    const phases = placed.length ? phasesWithoutTaskRuns(withArtifacts, placed) : withArtifacts;
    return phases === fixture.phases ? fixture : { ...fixture, phases };
  }, [artifactIndex, fixture, taskRuns]);
}

type PopupContentProps = SplitRunPopupTabsProps & {
  consoleFixture: SplitRunFixture;
  files?: FilesFile[];
  historyErrorNote: ReactNode;
  labelControl: ReactNode;
};

function SplitRunPopupTabsContent(props: SplitRunPopupTabsProps & { taskRuns: FactoriesFactoryStageRun[] }) {
  const {
    fixture,
    organizationId,
    factoryId,
    orderId,
    canUpdate,
    sourceOnly = false,
    backlogCustomRunsStatus,
    taskRuns,
  } = props;
  const liveWorkOrder = useWorkOrder(organizationId ?? "", factoryId ?? "", orderId ?? "");
  const files = liveWorkOrder.isSuccess ? liveWorkOrder.data?.files : undefined;
  const labels = liveWorkOrder.data ? liveWorkOrder.data.labels : fixture.labels;
  const labelControl = <TaskLabels {...{ organizationId, factoryId, orderId, canUpdate, labels }} />;
  const consoleFixture = useConsoleFixture(fixture, taskRuns, organizationId, factoryId, orderId);
  const contentProps: PopupContentProps = {
    ...props,
    sourceOnly,
    consoleFixture,
    files,
    historyErrorNote: backlogHistoryErrorNote(backlogCustomRunsStatus),
    labelControl,
  };
  if (!refinePopupShowsAutomations({ footerKind: fixture.footer.kind, sourceOnly })) {
    return <RefinePopupContent {...contentProps} />;
  }
  return <RunPopupContent {...contentProps} />;
}

/** Refinement: one timeline with the task content and the chat, and the composer at the bottom. */
function RefinePopupContent({
  fixture,
  edits,
  popupData,
  organizationId,
  factoryId,
  factoryKey,
  orderId,
  orderNumber,
  canUpdate,
  manualCustomAutomations,
  footerActions,
  resultFooter,
  sidebarNote,
  analysis,
  sourceOnly,
  creditVerdict,
  header,
  consoleFixture,
  files,
  historyErrorNote,
  labelControl,
}: PopupContentProps) {
  const automationRuns = (
    <BacklogCustomRunCards
      fixture={consoleFixture}
      organizationId={organizationId}
      factoryId={factoryId}
      factoryKey={factoryKey}
      orderId={orderId}
      orderNumber={orderNumber}
      canUpdate={canUpdate}
      footerActions={footerActions}
      manualCustomAutomations={manualCustomAutomations}
    />
  );
  const renderConversation: RenderConversation | undefined =
    organizationId && factoryId && orderId
      ? ({ leading, footer }) => (
          <TaskChatPanel
            key={orderId}
            organizationId={organizationId}
            factoryId={factoryId}
            factoryKey={factoryKey}
            workOrderId={orderId}
            canUpdate={canUpdate}
            creditVerdict={creditVerdict}
            fill
            leading={
              <>
                {leading}
                <div className="px-5">{automationRuns}</div>
              </>
            }
            footer={footer}
          />
        )
      : undefined;
  return (
    <>
      {header(null, labelControl)}
      <div className="flex min-h-0 min-w-0 flex-1 flex-col">
        {historyErrorNote}
        <TaskRunsLoadError />
        <SplitRunPopupOverview
          fixture={fixture}
          edits={edits}
          popupData={popupData}
          organizationId={organizationId}
          factoryId={factoryId}
          factoryKey={factoryKey}
          orderId={orderId}
          orderNumber={orderNumber}
          files={files}
          resultFooter={resultFooter}
          sidebarNote={sidebarNote}
          analysis={analysis}
          sourceOnly={sourceOnly}
          automationRuns={renderConversation ? undefined : automationRuns}
          renderConversation={renderConversation}
        />
      </div>
    </>
  );
}

/** After refinement: a toggle switches between the task chat and the run summary. */
function RunPopupContent({
  consoleFixture,
  organizationId,
  factoryId,
  factoryKey,
  orderId,
  canUpdate,
  creditVerdict,
  header,
  historyErrorNote,
  ...rest
}: PopupContentProps) {
  const [view, setView] = useState<TaskPopupView>("chat");
  const [targetRunId, setTargetRunId] = useState<string>();
  const summary = useRef<HTMLDivElement>(null);
  const taskRuns = useTaskRunsContext()?.runs;
  const columnIds = consoleColumnList(consoleFixture.stageColumns).map((column) => column.id);
  // After Backlog, only the task chat feature shows the chat.
  const taskChat = useExperimentalFeature(organizationId);
  const hasChat = Boolean(organizationId && factoryId && orderId) && taskChat.has(FEATURE_TASK_CHAT);
  const showSummary = !hasChat || view === "summary";
  useEffect(() => {
    if (!showSummary || !targetRunId) return;
    const frame = requestAnimationFrame(() => {
      findRunPhase(summary.current, targetRunId)?.scrollIntoView({ block: "start", behavior: "smooth" });
      setTargetRunId(undefined);
    });
    return () => cancelAnimationFrame(frame);
  }, [showSummary, targetRunId]);
  return (
    <>
      {header(hasChat ? <TaskPopupViewToggle view={view} onChange={setView} /> : null)}
      <div className="flex min-h-0 min-w-0 flex-1 flex-col">
        {historyErrorNote}
        {hasChat ? (
          <div className={showSummary ? "hidden" : "flex min-h-0 flex-1 flex-col"} data-testid="task-popup-chat-view">
            <TaskChatSlot
              onOpenRun={(runId) => {
                const revealable =
                  taskRuns && placedTaskRuns(taskRuns, columnIds).some((entry) => entry.run?.id === runId);
                if (!revealable && !findRunPhase(summary.current, runId)) return false;
                setTargetRunId(runId);
                setView("summary");
                return true;
              }}
              organizationId={organizationId}
              factoryId={factoryId}
              factoryKey={factoryKey}
              orderId={orderId}
              canUpdate={canUpdate}
              creditVerdict={creditVerdict}
            />
          </div>
        ) : null}
        <div
          ref={summary}
          className={showSummary ? "min-h-0 flex-1 overflow-y-auto px-5 py-4" : "hidden"}
          data-testid="task-popup-summary-view"
        >
          <TaskRunsLoadError />
          <RunSummary
            targetRunId={targetRunId}
            {...rest}
            consoleFixture={consoleFixture}
            organizationId={organizationId}
            factoryId={factoryId}
            factoryKey={factoryKey}
            orderId={orderId}
            canUpdate={canUpdate}
          />
        </div>
      </div>
    </>
  );
}

function RunSummary({
  targetRunId,
  fixture,
  edits,
  popupData,
  organizationId,
  factoryId,
  factoryKey,
  orderId,
  orderNumber,
  lineId,
  canUpdate,
  manualCustomAutomations,
  footerActions,
  panelReview,
  consoleFixture,
  files,
  labelControl,
}: Omit<PopupContentProps, "header" | "historyErrorNote"> & { targetRunId?: string }) {
  return (
    <AutomationsConsoleVariant
      targetRunId={targetRunId}
      labelControl={labelControl}
      fixture={consoleFixture}
      organizationId={organizationId}
      factoryId={factoryId}
      orderId={orderId}
      factoryKey={factoryKey}
      orderNumber={orderNumber}
      lineId={lineId}
      taskDescription={edits.description}
      canEditDescription={edits.canEditDescription}
      descriptionBusy={edits.descriptionBusy}
      onDescriptionSave={edits.saveDescription}
      owner={edits.owner}
      assigneeIds={edits.assigneeIds}
      canEditOwner={edits.canEdit}
      ownerBusy={edits.ownerBusy}
      onOwnerSave={edits.saveOwner}
      source={fixture.source}
      files={files}
      pullRequests={popupData.pullRequests}
      artifacts={popupData.artifacts}
      panelReview={panelReview}
      canStopRun={Boolean(canUpdate && organizationId && factoryId && orderId)}
      manualCustomAutomations={manualCustomAutomations}
      actionBusy={footerActions.busy}
      onStopRun={(run) => void footerActions.handleStopAutomation(run)}
      onRerunStep={(phase) =>
        void footerActions.handleStop("rerun-step", {
          kind: "failed",
          lineName: fixture.lineName,
          stepIndex: phase.stepIndex,
        })
      }
    />
  );
}

function TaskChatSlot({
  organizationId,
  factoryId,
  factoryKey,
  orderId,
  canUpdate,
  creditVerdict,
  onOpenRun,
}: {
  organizationId?: string;
  factoryId?: string;
  factoryKey?: string;
  orderId?: string;
  canUpdate: boolean;
  creditVerdict?: ComposerCreditVerdict;
  onOpenRun?: (runId: string) => boolean;
}) {
  if (!organizationId || !factoryId || !orderId) return null;
  return (
    <TaskChatPanel
      onOpenRun={onOpenRun}
      key={orderId}
      organizationId={organizationId}
      factoryId={factoryId}
      factoryKey={factoryKey}
      workOrderId={orderId}
      canUpdate={canUpdate}
      creditVerdict={creditVerdict}
      fill
    />
  );
}

type TaskPopupView = "chat" | "summary";

/** The summary's phase log for a run. The summary stays mounted while the chat shows. */
function findRunPhase(summary: HTMLDivElement | null, runId: string): Element | null | undefined {
  return summary?.querySelector(`[data-run-id="${CSS.escape(runId)}"]`);
}

/** After refinement the popup switches between the task chat and the run summary. */
function TaskPopupViewToggle({ view, onChange }: { view: TaskPopupView; onChange: (view: TaskPopupView) => void }) {
  return (
    <Tabs value={view} onValueChange={(next) => onChange(next === "summary" ? "summary" : "chat")}>
      <TabsList aria-label="Task view">
        <TabsTrigger value="chat" data-testid="task-popup-view-chat">
          Chat
        </TabsTrigger>
        <TabsTrigger value="summary" data-testid="task-popup-view-summary">
          Summary
        </TabsTrigger>
      </TabsList>
    </Tabs>
  );
}

function backlogHistoryErrorNote(status: SplitRunPopupTabsProps["backlogCustomRunsStatus"]) {
  if (!status?.isError) return null;
  return (
    <div role="alert" className="flex shrink-0 items-center justify-between gap-3 px-5 py-3 text-sm text-destructive">
      <span>Could not load Backlog automation runs. Retry to update the run history.</span>
      <Button variant="outline" size="sm" disabled={status.isFetching} onClick={status.retry}>
        {status.isFetching ? "Retrying…" : "Retry"}
      </Button>
    </div>
  );
}
