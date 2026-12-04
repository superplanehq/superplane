import { useMemo, useState, type ReactNode } from "react";
import { TaskAssistantChat } from "./TaskAssistantChat";
import { TaskViewToggle } from "./TaskViewToggle";

import type { FactoriesFactoryStageRun, FilesFile } from "@/api-client";
import { Button } from "@/components/ui/button";
import { useWorkOrder } from "@/hooks/useFactoryData";
import { useStageRunDesign } from "@/hooks/useStageRunDesign";

import type { ManualCustomAutomation } from "../../lib/customAutomation";
import type { IntentAnalysisChat } from "./WorkOrderIntentDocument";
import { phasesWithRunArtifacts } from "./attachStreamArtifacts";
import { AutomationsConsoleVariant } from "./redesign/AutomationsConsoleVariant";
import { BacklogCustomRunCards } from "./BacklogCustomRunCards";
import { ANALYSIS_PLANNING_COPY } from "./useAnalysisPlanningSession";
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
import { TaskRunsLoadError } from "./taskRuns/TaskRunsLoadError";
import { TaskRunsProvider } from "./taskRuns/TaskRunsProvider";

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
  chatFooter?: ReactNode;
  sidebarNote?: ReactNode;
  analysis?: IntentAnalysisChat;
  sourceOnly?: boolean;
  sessionLookupError?: string;
  /** Decision note and actions for the console summary panel. */
  panelReview?: ReactNode;
  forceTimeline?: boolean;
  header: (views: ReactNode) => ReactNode;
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
> & { files?: FilesFile[]; automationRuns?: ReactNode }) {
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
    />
  );
}

/**
 * Unified task popup content. One timeline tells the task's life: creation
 * with the description, analysis, implement, verify, done. The sticky
 * summary panel carries status, owner, spend, outputs, and the decision
 * actions. A draft with Planning on keeps the refinement view instead.
 */
function TaskTimelineView(props: SplitRunPopupTabsProps) {
  const { organizationId, factoryId, factoryKey, orderId, orderNumber, lineId, canUpdate, fixture } = props;
  const stageRunDesign = useStageRunDesign(organizationId);
  return (
    <TaskRunsProvider
      enabled={stageRunDesign}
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

function SplitRunPopupTabsContent({
  forceTimeline = false,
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
  backlogCustomRunsStatus,
  footerActions,
  resultFooter,
  sidebarNote,
  analysis,
  sourceOnly = false,
  sessionLookupError,
  panelReview,
  header,
  taskRuns,
}: SplitRunPopupTabsProps & { taskRuns: FactoriesFactoryStageRun[] }) {
  const liveWorkOrder = useWorkOrder(organizationId ?? "", factoryId ?? "", orderId ?? "");
  const files = liveWorkOrder.isSuccess ? liveWorkOrder.data?.files : undefined;
  const consoleFixture = useConsoleFixture(fixture, taskRuns, organizationId, factoryId, orderId);
  const showAutomations = forceTimeline || refinePopupShowsAutomations({ footerKind: fixture.footer.kind, sourceOnly });
  const lookupErrorNote = sessionLookupErrorNote(sessionLookupError);
  const historyErrorNote = backlogHistoryErrorNote(backlogCustomRunsStatus);
  if (!showAutomations) {
    return (
      <>
        {header(null)}
        <div className="flex min-h-0 min-w-0 flex-1 flex-col">
          {lookupErrorNote}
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
            automationRuns={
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
            }
          />
        </div>
      </>
    );
  }

  return (
    <>
      {header(null)}
      <div className="min-h-0 min-w-0 flex-1 overflow-y-auto px-5 py-4">
        {lookupErrorNote}
        {historyErrorNote}
        <TaskRunsLoadError />
        <AutomationsConsoleVariant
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
      </div>
    </>
  );
}

function sessionLookupErrorNote(error?: string) {
  if (!error) {
    return null;
  }
  return (
    <p className="shrink-0 px-8 pt-4 text-[13px] text-destructive" role="alert">
      {ANALYSIS_PLANNING_COPY.failedLoadRefinement}
    </p>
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

export function SplitRunPopupTabs(props: SplitRunPopupTabsProps) {
  const { organizationId, factoryId, orderId, edits, fixture, canUpdate, header } = props;
  const [view, setView] = useState<"chat" | "timeline">("chat");
  const liveWorkOrder = useWorkOrder(organizationId ?? "", factoryId ?? "", orderId ?? "");
  if (!organizationId || !factoryId || !orderId) return <TaskTimelineView {...props} />;
  const navigation = <TaskViewToggle view={view} onChange={setView} />;
  if (view === "timeline") {
    return <TaskTimelineView {...props} forceTimeline header={() => header(navigation)} />;
  }
  return (
    <>
      {header(navigation)}
      <TaskAssistantChat
        phases={fixture.phases}
        footer={props.chatFooter}
        factoryKey={props.factoryKey}
        orderNumber={props.orderNumber}
        key={orderId}
        organizationId={organizationId}
        factoryId={factoryId}
        workOrderId={orderId}
        title={edits.title}
        description={edits.description}
        files={liveWorkOrder.isSuccess ? liveWorkOrder.data?.files : undefined}
        source={fixture.source}
        canUpdate={canUpdate && fixture.footer.kind !== "done" && fixture.footer.kind !== "stopped"}
      />
    </>
  );
}
