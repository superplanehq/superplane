import { FactoryTaskScope } from "../FactoryTaskScope";
import { TaskLabels } from "../TaskLabels";
import type { FactoriesFactoryPullRequest, FactoriesWorkOrder, FactoriesWorkOrderArtifact } from "@/api-client";
import { Button } from "@/components/ui/button";
import { usePermissions } from "@/contexts/usePermissions";
import { useFactoryBacklogAnalysis } from "@/hooks/useBacklogAnalysisRuns";
import { useFactoryAutomations, useWorkOrder, useWorkOrderArtifacts } from "@/hooks/useFactoryData";
import { useFactoryPRFeedbackHandlers } from "@/hooks/useFactoryPRFeedbackData";
import { useOrgUserLookup } from "@/hooks/useOrgUserLookup";
import { usePageTitle } from "@/hooks/usePageTitle";
import { useWorkOrderCardActions } from "@/hooks/useWorkOrderCardActions";
import { cn } from "@/lib/utils";
import { MarkdownContent } from "@/pages/app/Markdown";
import { ArrowLeft } from "lucide-react";
import { type ReactNode } from "react";
import { useLocation, useNavigate, useParams } from "react-router";

import { useFactoriesLayout } from "../layout/factoriesLayoutContext";
import { factoryOverviewPath, firstFactoryLineId, workOrderBoardLineIdFromSearch } from "../lib/factoryPagePaths";
import { factoryLineBoardPath, taskRecoveryBoardPath } from "../lib/boardColumnSearch";
import { latestBacklogAnalysisRun, planningRunFailure, type BacklogAnalysisRun } from "../lib/backlogAnalysis";
import {
  boardColumnKeyFromNavigationState,
  boardLineIdFromNavigationState,
  displayedBoardLineId,
} from "../lib/workOrderNumberResolution";
import { getWorkOrderDisplayStatus, getWorkOrderDisplayStatusMeta } from "../lib/workOrderProgress";
import { formatWorkOrderIdentifier } from "../lib/workspaceKey";
import { OwnerTimeCostRow } from "../pages/work-order-popup-redesign/popupShared";
import { SPLIT_RUN_ANALYZING_NOTE } from "../pages/work-order-split-run/splitRunFooter";
import { ANALYSIS_PLANNING_COPY } from "../pages/work-order-split-run/useAnalysisPlanningSession";
import { PlanningFailureAlert } from "../pages/work-order-split-run/PlanningFailureAlert";
import type { IntentAnalysisChat } from "../pages/work-order-split-run/intentAnalysisChat";
import { WorkOrderSplitRunOverview } from "../pages/work-order-split-run/WorkOrderSplitRunOverview";
import { useDraftStartModels } from "@/hooks/useDraftStartDefaults";
import { factoryPlanningEnabled } from "../pages/planningSettingsModel";
import {
  columnAppsFromFactoryApps,
  splitRunFixtureForWorkOrder,
  type SplitRunFixture,
} from "../pages/work-order-split-run/splitRunMocks";
import { useSplitRunFooterActions } from "../pages/work-order-split-run/useSplitRunFooterActions";
import { useSplitRunFooterCloser } from "../pages/work-order-split-run/useSplitRunFooterCloser";
import { useSplitRunWorkOrderEdits } from "../pages/work-order-split-run/useSplitRunWorkOrderEdits";
import { useWorkOrderStartFooter } from "../pages/work-order-split-run/useWorkOrderStartFooter";
import { draftStartAction, footerMutationHandlers } from "../pages/work-order-split-run/workOrderPopupActions";
import { useColumnAppCheckRuns } from "../pages/work-order-split-run/useColumnAppCheckRuns";
import { useWorkOrderPRFeedbackLog } from "../pages/useWorkOrderPRFeedbackRunHref";
import { MOBILE_TASK_COPY } from "./mobileCopy";
import { MobileDraftStartModelSelect } from "./MobileDraftStartModelSelect";
import { MobileTaskSections, PhoneTaskReview, Section } from "./MobileTaskSections";
import { useMobileRefineChat } from "./useMobileRefineChat";

export function MobileTaskDetailPage() {
  const layout = useFactoriesLayout();
  const { organizationId, factoryId, routeSegment, factory } = layout;
  const { canAct } = usePermissions();
  const { orderNumber = "" } = useParams<{ orderNumber?: string }>();
  const { search, state: locationState } = useLocation();
  const navigate = useNavigate();
  const { data: order, isLoading, isError } = useWorkOrder(organizationId, factoryId, orderNumber);
  const taskPending = isLoading && !order;
  const firstLineId = firstFactoryLineId(factory);
  const boardLineId = displayedBoardLineId({
    queryLineId: workOrderBoardLineIdFromSearch(search),
    navigationLineId: boardLineIdFromNavigationState(locationState),
    lines: factory?.lines ?? [],
    order,
    fallbackLineId: taskPending ? undefined : firstLineId,
  });
  const boardColumnKey = boardColumnKeyFromNavigationState(locationState);
  const boardHref = factoryLineBoardPath(organizationId, routeSegment, {
    lineId: boardLineId,
    firstLineId,
    columnKey: boardColumnKey,
  });
  const backToBoard = () => navigate(boardHref);

  usePageTitle([order?.title ?? "Task", factory?.name ?? "Workspace"]);

  if (taskPending) {
    return (
      <MobileTaskFrame onBack={backToBoard} backDisabled={!boardLineId}>
        <p className="px-4 py-8 text-[13px] text-muted-foreground">{MOBILE_TASK_COPY.loading}</p>
      </MobileTaskFrame>
    );
  }
  if (!order?.id || isError) {
    const recoveryBoardHref = taskRecoveryBoardPath(layout, boardLineId, {
      canReadTasks: canAct("work_orders", "read"),
      columnKey: boardColumnKey,
    });
    return (
      <MobileTaskFrame
        onBack={() => navigate(recoveryBoardHref ?? factoryOverviewPath(organizationId, routeSegment))}
        backLabel={recoveryBoardHref ? MOBILE_TASK_COPY.back : MOBILE_TASK_COPY.backToWorkspace}
      >
        <div className="px-4 py-8" data-testid="mobile-task-not-found">
          <p className="text-[15px] font-semibold text-foreground">{MOBILE_TASK_COPY.notFound}</p>
          <p className="mt-1 text-[13px] text-muted-foreground">{MOBILE_TASK_COPY.notFoundHelp}</p>
        </div>
      </MobileTaskFrame>
    );
  }
  return (
    <FactoryTaskScope factoryId={factoryId} orderId={order.id}>
      <LoadedMobileTask
        key={order.id}
        order={order}
        orderId={order.id}
        lineId={boardLineId}
        lineName={factory?.lines?.find((line) => line.id === boardLineId)?.name}
        onBack={backToBoard}
        backDisabled={!boardLineId}
      />
    </FactoryTaskScope>
  );
}

type MobileTaskModel = {
  orderId: string;
  fixture: SplitRunFixture;
  analysisRuns: BacklogAnalysisRun[];
  artifacts: FactoriesWorkOrderArtifact[];
  artifactsLoading: boolean;
  pullRequests: FactoriesFactoryPullRequest[];
  canUpdate: boolean;
  lineName?: string;
  planningEnabled: boolean;
  dispatchDraft?: (model?: string, thinkingLevel?: string, cursorVariant?: string) => Promise<void>;
  onArchive: ReturnType<typeof footerMutationHandlers>["onArchive"];
  onReject: ReturnType<typeof footerMutationHandlers>["onReject"];
  onContinueFixes: ReturnType<typeof footerMutationHandlers>["onContinueFixes"];
  onStop: ReturnType<typeof footerMutationHandlers>["onStop"];
  startBusy: boolean;
  actionBusy: boolean;
  columnAppRunQueries: ReturnType<typeof useColumnAppCheckRuns>["queries"];
  footerActions: ReturnType<typeof useSplitRunFooterActions>;
  ownerEdits: Pick<
    ReturnType<typeof useSplitRunWorkOrderEdits>,
    "owner" | "assigneeIds" | "canEdit" | "ownerBusy" | "saveOwner"
  >;
};

function useMobileTaskModel(
  order: FactoriesWorkOrder,
  orderId: string,
  lineId: string | undefined,
  rawLineName: string | undefined,
  onDone: () => void,
): MobileTaskModel {
  const { organizationId, factoryId, factory } = useFactoriesLayout();
  const { canAct } = usePermissions();
  const canUpdate = canAct("work_orders", "update");
  const lineName = rawLineName?.trim() || undefined;
  const { data: artifacts = [], isLoading: artifactsLoading } = useWorkOrderArtifacts(
    organizationId,
    factoryId,
    orderId,
  );
  const { data: handlers = [] } = useFactoryPRFeedbackHandlers(organizationId, factoryId);
  const { data: apps = [] } = useFactoryAutomations(organizationId, factoryId);
  const pullRequests = order.pullRequests ?? [];
  const prFeedbackRuns = useWorkOrderPRFeedbackLog(pullRequests, handlers);
  const closer = useSplitRunFooterCloser(organizationId, factoryId, order);
  const { resolveUser } = useOrgUserLookup(organizationId);
  const backlogAnalysis = useFactoryBacklogAnalysis(organizationId, factoryId);
  const analysisRuns = backlogAnalysis.runsByWorkOrder.get(orderId) ?? [];
  const cardActions = useWorkOrderCardActions(organizationId, factoryId);
  const footerActions = useSplitRunFooterActions(organizationId, factoryId, orderId);
  const columnApps = columnAppsFromFactoryApps(apps);
  const columnAppCheckRuns = useColumnAppCheckRuns(order.checks, columnApps, pullRequests);

  const fixture = splitRunFixtureForWorkOrder(order, {
    checks: order.checks,
    artifacts,
    lineId,
    lineName,
    lineStages: factory?.lines?.find((line) => line.id === lineId)?.stages,
    demoArtifacts: false,
    prFeedbackRuns,
    analysisRuns,
    columnApps,
    isAnalyzing: backlogAnalysis.analyzingOrderIds.has(orderId),
    stoppedBy: closer.actor,
    closer,
    resolveUser,
    columnAppRuns: columnAppCheckRuns.lookup,
  });
  const ownerEdits = useSplitRunWorkOrderEdits({
    organizationId,
    factoryId,
    orderId,
    canUpdate,
    title: fixture.title,
    description: fixture.descriptionText ?? "",
    owner: fixture.owner,
    assigneeIds: fixture.assigneeIds ?? [],
    footerKind: fixture.footer.kind,
  });
  const mutations = footerMutationHandlers(canUpdate, footerActions, fixture, onDone);
  const dispatchDraft = lineName
    ? (model?: string, thinkingLevel?: string, cursorVariant?: string) =>
        cardActions.onDispatch(orderId, {
          lineName,
          model,
          thinkingLevel,
          ...(cursorVariant === undefined ? {} : { cursorVariant }),
        })
    : undefined;

  return {
    orderId,
    fixture,
    analysisRuns,
    artifacts,
    artifactsLoading,
    pullRequests,
    canUpdate,
    lineName,
    planningEnabled: factoryPlanningEnabled(factory),
    dispatchDraft,
    onArchive: mutations.onArchive,
    onReject: mutations.onReject,
    onContinueFixes: mutations.onContinueFixes,
    onStop: mutations.onStop,
    startBusy: cardActions.dispatchingOrderIds.has(orderId),
    actionBusy: footerActions.busy,
    columnAppRunQueries: columnAppCheckRuns.queries,
    footerActions,
    ownerEdits,
  };
}

function LoadedMobileTask({
  order,
  orderId,
  lineId,
  lineName,
  onBack,
  backDisabled,
}: {
  order: FactoriesWorkOrder;
  orderId: string;
  lineId?: string;
  lineName?: string;
  onBack: () => void;
  backDisabled?: boolean;
}) {
  const { organizationId, factoryId, routeSegment, factory } = useFactoriesLayout();
  const model = useMobileTaskModel(order, orderId, lineId, lineName, onBack);
  const { fixture, artifacts, pullRequests } = model;
  const draftStart = useMobileDraftStart(model, lineId);
  const refine = useMobileRefineChat({
    organizationId,
    factoryId,
    factoryKey: routeSegment,
    factory,
    orderId,
    fixture,
    artifacts,
    analysisRuns: model.analysisRuns,
    canUpdate: model.canUpdate,
    modelSelect: draftStart.modelSelect,
  });
  const planningFailure = planningRunFailure(latestBacklogAnalysisRun(model.analysisRuns)?.run);
  const review = (withModelSelect: boolean) => (
    <PhoneTaskReview
      model={model}
      draftStart={draftStart}
      scope={{ organizationId, factoryId, factoryKey: routeSegment, orderId, orderNumber: order.number }}
      withModelSelect={withModelSelect}
    />
  );
  const canStopRun = Boolean(model.canUpdate && organizationId && factoryId && orderId);
  const onStopRun = (run: { appId: string; runId: string }) => void model.footerActions.handleStopAutomation(run);
  const onRerunStep = (phase: { stepIndex?: number | null }) =>
    void model.footerActions.handleStop("rerun-step", {
      kind: "failed",
      lineName: fixture.lineName,
      stepIndex: phase.stepIndex ?? undefined,
    });
  if (refine.chat) {
    return (
      <MobileTaskFrame onBack={onBack} backDisabled={backDisabled} scroll={false}>
        {model.columnAppRunQueries}
        <MobileRefineBody
          order={order}
          orderId={orderId}
          model={model}
          chat={refine.chat}
          loadFailed={refine.loadFailed}
          review={review(false)}
          summary={
            <div className="mb-5" data-testid="mobile-task-detail">
              <MobileTaskHeader order={order} model={model} />
            </div>
          }
        />
      </MobileTaskFrame>
    );
  }

  return (
    <MobileTaskFrame onBack={onBack} backDisabled={backDisabled}>
      {model.columnAppRunQueries}
      <article className="flex flex-col gap-5 px-4 pt-3 pb-8" data-testid="mobile-task-detail">
        <MobileTaskHeader order={order} model={model} />
        {refine.sessionMissing && planningFailure ? (
          <PlanningFailureAlert
            failure={planningFailure}
            organizationId={organizationId}
            canEditModel={model.canUpdate}
          />
        ) : refine.sessionMissing ? (
          <p className="text-[13px] text-muted-foreground" role="status">
            {MOBILE_TASK_COPY.noRefinementSession}
          </p>
        ) : null}
        {review(true)}
        <Section title={MOBILE_TASK_COPY.description}>
          {fixture.descriptionText?.trim() ? (
            <MarkdownContent content={fixture.descriptionText} variant="workspace" organizationId={organizationId} />
          ) : (
            <p className="text-[13px] text-muted-foreground">{MOBILE_TASK_COPY.noDescription}</p>
          )}
        </Section>
        <MobileTaskSections
          order={order}
          orderId={orderId}
          fixture={fixture}
          artifacts={artifacts}
          pullRequests={pullRequests}
          factoryKey={routeSegment}
          orderNumber={order.number ? String(order.number) : undefined}
          canStopRun={canStopRun}
          actionBusy={model.actionBusy}
          onStopRun={onStopRun}
          onRerunStep={onRerunStep}
        />
      </article>
    </MobileTaskFrame>
  );
}

/**
 * Task overrides reset when the start line changes so Start cannot carry
 * another line's choices.
 */
function useMobileDraftStart(model: MobileTaskModel, startLineKey?: string) {
  const { organizationId, factoryId, factory } = useFactoriesLayout();
  const draft = useDraftStartModels({
    organizationId,
    factoryId,
    factory: factory ?? undefined,
    orderId: model.orderId,
    lineName: model.lineName,
    lineId: startLineKey || undefined,
    pendingHandoff: model.fixture.pendingHandoff,
    ownerIds: model.fixture.assigneeIds,
    planningEnabled: model.planningEnabled,
    footer: model.fixture.footer,
  });
  const { catalog, selection } = draft;
  const footer = useWorkOrderStartFooter(draft.footer, organizationId, factoryId, draft.startBilling);
  const startAllowed = model.canUpdate && !footer.actions.some((action) => action.kind === "start" && action.disabled);
  const onStart = draftStartAction(
    footer.kind,
    startAllowed ? model.dispatchDraft : undefined,
    selection.model,
    draft.startThinking,
    catalog?.catalogStatus ? { variant: selection.cursorVariant } : undefined,
  );
  const modelSelect = draft.showPicker ? (
    <MobileDraftStartModelSelect
      catalog={catalog}
      {...selection}
      defaults={draft.defaults}
      disabled={!startAllowed || model.startBusy}
      onChange={draft.onChange}
    />
  ) : undefined;
  return { onStart, modelSelect, footer };
}

/**
 * Refine chat for a Planning draft. The task header scrolls above the
 * request in the chat log. Like the desktop popup, the chat shows the
 * agent's live work, not the automation phase list or its log. The
 * composer, the question form, and Start stay at the bottom of the frame,
 * above the bottom bar.
 */
function MobileRefineBody({
  order,
  orderId,
  model,
  chat,
  loadFailed,
  review,
  summary,
}: {
  order: FactoriesWorkOrder;
  orderId: string;
  model: MobileTaskModel;
  chat: IntentAnalysisChat;
  loadFailed: boolean;
  review: ReactNode;
  summary: ReactNode;
}) {
  const { organizationId, factoryId, routeSegment } = useFactoriesLayout();
  const { fixture } = model;
  return (
    <>
      {loadFailed ? (
        <p className="shrink-0 px-4 pt-3 text-[13px] text-destructive" role="alert">
          {ANALYSIS_PLANNING_COPY.failedLoadRefinement}
        </p>
      ) : null}
      <WorkOrderSplitRunOverview
        title={fixture.title}
        description={fixture.descriptionText ?? ""}
        artifacts={model.artifacts}
        artifactsLoading={model.artifactsLoading}
        pullRequests={model.pullRequests}
        checks={fixture.checks}
        isAnalyzing={fixture.footer.note?.headline === SPLIT_RUN_ANALYZING_NOTE.headline}
        organizationId={organizationId}
        factoryId={factoryId}
        factoryKey={routeSegment}
        orderId={orderId}
        orderNumber={order.number}
        files={order.files}
        expandFirstCheck
        resultFooter={review}
        analysis={{ ...chat, leading: summary }}
        source={fixture.source}
      />
    </>
  );
}

function MobileTaskHeader({ order, model }: { order: FactoriesWorkOrder; model: MobileTaskModel }) {
  const { fixture, ownerEdits } = model;
  const { factoryKey, factoryId, organizationId } = useFactoriesLayout();
  const labelEditor = { organizationId, factoryId, orderId: order.id, canUpdate: model.canUpdate };
  const statusMeta = getWorkOrderDisplayStatusMeta(getWorkOrderDisplayStatus(order));
  const identifier = fixture.identifier?.trim() || formatWorkOrderIdentifier(factoryKey, order.number);

  return (
    <header className="flex flex-col gap-2">
      <div className="flex items-center gap-2 text-[12px]">
        {identifier ? (
          <span className="font-mono text-muted-foreground" data-testid="mobile-task-key">
            {identifier}
          </span>
        ) : null}
        <span
          className={cn("inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 font-medium", statusMeta.className)}
          data-testid="mobile-task-status"
        >
          <span className={cn("size-1.5 rounded-full", statusMeta.dotClassName)} aria-hidden />
          {statusMeta.label}
        </span>
      </div>
      <h1 className="text-[20px] leading-snug font-semibold tracking-[-0.02em] text-foreground break-words">
        {fixture.title}
      </h1>
      <OwnerTimeCostRow
        fixture={{ ...fixture, owner: ownerEdits.owner }}
        className="mt-0"
        organizationId={organizationId}
        canEditOwner={ownerEdits.canEdit}
        assigneeIds={ownerEdits.assigneeIds}
        ownerBusy={ownerEdits.ownerBusy}
        onOwnerSave={ownerEdits.saveOwner}
        usageByModel={fixture.usageByModel}
        usageByMachineType={fixture.usageByMachineType}
      >
        <span className="text-muted-foreground">
          {fixture.lineName} · {fixture.startedLabel}
        </span>
      </OwnerTimeCostRow>
      <TaskLabels {...labelEditor} labels={order.labels} />
    </header>
  );
}

function MobileTaskFrame({
  onBack,
  backDisabled = false,
  backLabel = MOBILE_TASK_COPY.back,
  scroll = true,
  children,
}: {
  onBack: () => void;
  backDisabled?: boolean;
  backLabel?: string;
  scroll?: boolean;
  children: ReactNode;
}) {
  return (
    <div className="flex h-full min-h-0 flex-col" data-testid="mobile-task-page">
      <div className="flex h-12 shrink-0 items-center border-b border-border px-2 pt-[env(safe-area-inset-top)]">
        <Button
          type="button"
          variant="ghost"
          size="sm"
          onClick={onBack}
          disabled={backDisabled}
          className="gap-1.5 text-muted-foreground"
          data-testid="mobile-task-back"
        >
          <ArrowLeft className="size-4" aria-hidden />
          {backLabel}
        </Button>
      </div>
      <div
        className={cn(
          "min-h-0 flex-1 pr-[env(safe-area-inset-right)] pl-[env(safe-area-inset-left)]",
          scroll ? "overflow-y-auto" : "flex flex-col overflow-hidden",
        )}
        data-testid="mobile-task-body"
      >
        {children}
      </div>
    </div>
  );
}
