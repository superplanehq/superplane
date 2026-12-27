import { FactoryTaskScope } from "../../FactoryTaskScope";
import { type ReactNode } from "react";

import type { FactoriesFactory, FactoriesFactoryPullRequest } from "@/api-client";
import { useFactory } from "@/hooks/useFactoryData";
import { useWorkOrderFileUpload } from "@/hooks/useWorkOrderFileUpload";

import { analysisFirstResultDelivered, hasAnalysisPlan, hasAnalysisScore } from "../../lib/analysisOutcome";
import { latestBacklogAnalysisRun } from "../../lib/backlogAnalysis";
import { formatWorkOrderIdentifier } from "../../lib/workspaceKey";
import { LiveHeaderSpendProvider } from "./liveHeaderSpendContext";
import { planningHeaderSpendActive } from "./planningHeaderSpend";
import { DraftStartModelSelect } from "./DraftStartModelSelect";
import type { DraftStartSelection } from "./draftStartModel";
import { useDraftStartModels, type DraftStartDefaults } from "@/hooks/useDraftStartDefaults";
import type { FactoryLineRunnerModels } from "@/hooks/useFactoryLineRunnerModels";
import { SplitRunPopupTabs } from "./SplitRunPopupTabs";
import { SplitRunReview } from "./SplitRunReview";
import { draftStripAnalysis } from "./draftStripAnalysis";
import { classicSplitRunFooter, isTaskResultFooter, SPLIT_RUN_ANALYZING_NOTE } from "./splitRunFooter";
import { refinePopupShowsAutomations, SPLIT_RUN_POPUP_DIALOG_CLASSNAME } from "./splitRunPopupModel";
import { isPullRequestReviewFooter } from "./splitRunPullRequestReview";
import { useSplitRunPopupData } from "./useSplitRunPopupData";
import { useSplitRunFooterActions } from "./useSplitRunFooterActions";
import { useSplitRunWorkOrderEdits } from "./useSplitRunWorkOrderEdits";
import { useCurrentPopupDismiss } from "./useCurrentPopupDismiss";
import { useAnalysisPlanningSession, planningSessionCanStart } from "./useAnalysisPlanningSession";
import { useBacklogPlanningRunRefresh } from "./useBacklogPlanningRunRefresh";
import { useWorkOrderFullPagePreference } from "./workOrderFullPagePreference";
import type { WorkOrderSplitRunPopupProps } from "./WorkOrderSplitRunBody";
import { draftStartAction, footerMutationHandlers } from "./workOrderPopupActions";
import { AnalysisPopupHeader, LoadingWorkOrderPopup } from "./workOrderPopupHeader";
import { workOrderPopupMode } from "./workOrderPopupMode";
import { factoryPlanningEnabled } from "../planningSettingsModel";
import { PopupShell } from "../work-order-popup-redesign/popupShared";
import { useWorkOrderStartFooter } from "./useWorkOrderStartFooter";
import { useCurrentPlanningRunFailure } from "./useSplitRunLiveCanvas";

export type { WorkOrderSplitRunPopupProps } from "./WorkOrderSplitRunBody";

/**
 * Work-order popup from a line-board card. Description and a phase log.
 * The automation canvas lives on the full run page, not here.
 */
function WorkOrderSplitRunPopupContent(props: WorkOrderSplitRunPopupProps) {
  const {
    organizationId,
    factoryId,
    factoryKey,
    orderNumber,
    orderId,
    fixture,
    analysisRuns,
    fixed = false,
    onClose,
    canUpdate = true,
  } = props;
  const titlePrefix = popupTitlePrefix(fixture, factoryKey, orderNumber);
  const factoryQuery = useFactory(organizationId ?? "", factoryId ?? "");
  const { fullPage, toggleFullPage } = useWorkOrderFullPagePreference();
  const refinementEnabled = factoryPlanningEnabled(factoryQuery.data);
  const refinementFeature = { isLoading: factoryQuery.isPending };
  const isAnalyzing = fixture.footer.note?.headline === SPLIT_RUN_ANALYZING_NOTE.headline;
  const canLookupSession = Boolean(organizationId && factoryId && orderId);
  const hasLookupIdentity = Boolean(factoryId && orderId);
  const popupData = useSplitRunPopupData({ organizationId, factoryId, orderId, fixture });
  const fileUpload = useWorkOrderFileUpload({
    organizationId: organizationId ?? "",
    factoryId: factoryId ?? "",
    orderId,
  });
  const analysis = useAnalysisPlanningSession({
    organizationId,
    factoryId,
    workOrderId: orderId,
    enabled: canLookupSession,
    canUpdate,
    refinementCanStart: planningSessionCanStart({
      factoryLoaded: Boolean(factoryQuery.data),
      planningEnabled: refinementEnabled,
      isDraft: fixture.footer.kind === "draft",
      analysisActive: isAnalyzing,
    }),
    isUploading: fileUpload.isUploading,
    uploadFiles: fileUpload.uploadFiles,
    analysisDelivered: analysisFirstResultDelivered({
      checks: fixture.checks,
      artifacts: popupData.artifacts,
    }),
  });
  const planningFailure = useCurrentPlanningRunFailure(analysis.run, analysisRuns);
  useBacklogPlanningRunRefresh({
    organizationId,
    factoryId,
    orderId,
    isDraft: refinementEnabled && fixture.footer.kind === "draft",
    hasSession: Boolean(analysis.session),
    latestRun: latestBacklogAnalysisRun(analysisRuns ?? [])?.run,
  });
  const mode = workOrderPopupMode({
    hasPlanningSession: Boolean(analysis.session),
    hasAnalysisResult: popupHasAnalysisResult(fixture, popupData, planningFailure),
    refinementEnabled,
    refinementLoading: refinementFeature.isLoading,
    sessionLoading: analysis.isLoading,
    artifactsLoading: popupData.artifactsLoading,
    artifactsFailed: Boolean(popupData.artifactsError),
    analysisActive: isAnalyzing,
    hasLookupIdentity,
    isDraft: fixture.footer.kind === "draft",
  });

  const sourceOnly = popupSourceOnly(fixture.footer.kind, factoryQuery.isPending, refinementEnabled);
  const unified = refinePopupShowsAutomations({ footerKind: fixture.footer.kind, sourceOnly });
  const dismissCurrentPopup = useCurrentPopupDismiss(orderId, onClose);
  const footerActions = useSplitRunFooterActions(organizationId, factoryId, orderId);
  return (
    <PopupShell
      testId="work-order-split-run"
      fixed={fixed}
      fullPage={fullPage}
      className={analysisPopupClassName(fullPage, unified, sourceOnly)}
      onDismiss={onClose}
    >
      {mode === "loading" ? (
        <LoadingWorkOrderPopup
          title={fixture.title}
          titlePrefix={titlePrefix}
          onClose={onClose}
          fullPage={fullPage}
          toggleFullPage={toggleFullPage}
          chatSolo={!unified}
        />
      ) : (
        <AnalysisWorkOrderPopup
          {...props}
          onArchived={props.onArchived ?? dismissCurrentPopup}
          footerActions={footerActions}
          titlePrefix={titlePrefix}
          analysis={analysis}
          popupData={popupData}
          planningFailure={planningFailure}
          fullPage={fullPage}
          toggleFullPage={toggleFullPage}
        />
      )}
    </PopupShell>
  );
}

function popupSourceOnly(
  footerKind: WorkOrderSplitRunPopupProps["fixture"]["footer"]["kind"],
  factoryPending: boolean,
  refinementEnabled: boolean,
): boolean {
  return footerKind === "draft" && !factoryPending && !refinementEnabled;
}

function popupHasAnalysisResult(
  fixture: WorkOrderSplitRunPopupProps["fixture"],
  popupData: ReturnType<typeof useSplitRunPopupData>,
  planningFailure?: string,
): boolean {
  return Boolean(planningFailure) || hasAnalysisScore(fixture.checks) || hasAnalysisPlan(popupData.artifacts);
}

function AnalysisWorkOrderPopup({
  organizationId,
  factoryId,
  factoryKey,
  orderId,
  orderNumber,
  lineId,
  fixture,
  onClose,
  onArchived,
  footerActions,
  onDispatch,
  isDispatching = false,
  canDispatch = false,
  canUpdate = true,
  manualCustomAutomations,
  backlogCustomRunsStatus,
  analysis,
  popupData,
  titlePrefix,
  planningFailure,
  fullPage,
  toggleFullPage,
}: WorkOrderSplitRunPopupProps & {
  footerActions: ReturnType<typeof useSplitRunFooterActions>;
  analysis: ReturnType<typeof useAnalysisPlanningSession>;
  popupData: ReturnType<typeof useSplitRunPopupData>;
  titlePrefix?: string;
  planningFailure?: string;
  fullPage: boolean;
  toggleFullPage: () => void;
}) {
  const mutations = footerMutationHandlers(canUpdate, footerActions, fixture, onArchived);
  const edits = useAnalysisPopupEdits({ organizationId, factoryId, orderId, canUpdate, fixture, popupData });
  const factory = useFactory(organizationId ?? "", factoryId ?? "").data;
  const { sourceOnly, viewFixture: originalViewFixture } = analysisPopupView(fixture, factory);
  const {
    selection,
    onChange,
    defaults,
    catalog,
    startBilling,
    footer: draftFooter,
    showPicker,
    startThinking,
  } = useDraftStartModels({
    organizationId,
    factoryId,
    factory,
    orderId,
    lineId,
    lineName: fixture.lineName,
    pendingHandoff: fixture.pendingHandoff,
    ownerIds: fixture.assigneeIds,
    planningEnabled: factoryPlanningEnabled(factory),
    footer: originalViewFixture.footer,
  });
  const footer = useWorkOrderStartFooter(draftFooter, organizationId, factoryId, startBilling);
  const viewFixture = { ...originalViewFixture, footer };
  const startAllowed = canDispatch && !footer.actions.some((action) => action.kind === "start" && action.disabled);
  const draftStart = draftStartAction(
    fixture.footer.kind,
    startAllowed ? onDispatch : undefined,
    selection.model,
    startThinking,
    catalog?.catalogStatus ? { variant: selection.cursorVariant } : undefined,
  );
  const showPullRequestReview = isPullRequestReviewFooter(fixture.footer);
  const showSidebarNote = showPullRequestReview || isTaskResultFooter(fixture.footer);
  const unified = refinePopupShowsAutomations({ footerKind: viewFixture.footer.kind, sourceOnly });
  const { footerModelSelect, stripAnalysis } = analysisDraftChrome({
    factory,
    organizationId,
    factoryId,
    factoryKey,
    orderId,
    lineId,
    fixture: viewFixture,
    analysis,
    planningFailure,
    canUpdate,
    selection,
    catalog,
    defaults,
    showPicker,
    onDraftStartChange: onChange,
    disabled: isDispatching || !startAllowed,
  });
  const reviewArgs = analysisReviewArgs({
    viewFixture,
    organizationId,
    factoryId,
    factoryKey,
    orderId,
    orderNumber,
    pullRequests: popupData.pullRequests,
    canUpdate,
    draftStart,
    mutations,
    isDispatching,
    footerBusy: footerActions.busy,
    canDispatch: startAllowed,
    compact: analysisReviewCompact(showSidebarNote, viewFixture.footer.kind, sourceOnly),
    modelSelect: footerModelSelect,
    factory,
  });
  const { reviewActions, panelReview, descriptionReview, sidebarNote } = analysisReviewPlacement(reviewArgs, {
    unified,
    showPullRequestReview,
    showSidebarNote,
  });
  return (
    <LiveHeaderSpendProvider>
      <SplitRunPopupTabs
        fixture={viewFixture}
        edits={edits}
        popupData={popupData}
        organizationId={organizationId}
        factoryId={factoryId}
        factoryKey={factoryKey}
        orderId={orderId}
        orderNumber={orderNumber}
        lineId={lineId}
        canUpdate={canUpdate}
        manualCustomAutomations={manualCustomAutomations}
        backlogCustomRunsStatus={backlogCustomRunsStatus}
        footerActions={footerActions}
        resultFooter={descriptionReview}
        sidebarNote={sidebarNote}
        analysis={stripAnalysis}
        sourceOnly={sourceOnly}
        sessionLookupError={analysis.queryError?.message}
        panelReview={panelReview}
        header={(views, labelControl) => (
          <AnalysisPopupHeader
            labelControl={labelControl}
            edits={edits}
            fixture={fixture}
            titlePrefix={titlePrefix}
            organizationId={organizationId}
            factoryKey={factoryKey}
            orderNumber={orderNumber}
            lineId={lineId}
            onClose={onClose}
            fullPage={fullPage}
            toggleFullPage={toggleFullPage}
            onArchive={mutations.onArchive}
            footerBusy={footerActions.busy}
            reviewActions={reviewActions}
            showOwnerRow={!unified}
            planningSpend={draftPlanningHeaderSpend(fixture, analysis.view)}
            views={views}
          />
        )}
      />
    </LiveHeaderSpendProvider>
  );
}

function popupTitlePrefix(
  fixture: WorkOrderSplitRunPopupProps["fixture"],
  factoryKey?: string,
  orderNumber?: string,
): string | undefined {
  const stored = fixture.identifier?.trim();
  if (stored) {
    return stored;
  }
  return formatWorkOrderIdentifier(factoryKey, orderNumber) || undefined;
}

function draftPlanningHeaderSpend(
  fixture: WorkOrderSplitRunPopupProps["fixture"],
  view: ReturnType<typeof useAnalysisPlanningSession>["view"],
) {
  if (!planningHeaderSpendActive(fixture.footer.kind, view)) {
    return undefined;
  }
  return {
    view,
    savedTokens: fixture.savedTokens ?? 0,
    savedCostCents: fixture.savedCostCents ?? 0,
  };
}

/** Title, owner, and assignee edits for the popup header, fed from the fixture and loaded description. */
function useAnalysisPopupEdits(args: {
  organizationId?: string;
  factoryId?: string;
  orderId?: string;
  canUpdate: boolean;
  fixture: WorkOrderSplitRunPopupProps["fixture"];
  popupData: ReturnType<typeof useSplitRunPopupData>;
}) {
  const { fixture, popupData, ...ids } = args;
  return useSplitRunWorkOrderEdits({
    ...ids,
    title: fixture.title,
    description: popupData.sourceDescription,
    owner: fixture.owner,
    assigneeIds: fixture.assigneeIds ?? [],
    footerKind: fixture.footer.kind,
  });
}

function analysisReviewArgs(args: {
  viewFixture: WorkOrderSplitRunPopupProps["fixture"];
  organizationId?: string;
  factoryId?: string;
  factoryKey?: string;
  orderId?: string;
  orderNumber?: string;
  pullRequests?: FactoriesFactoryPullRequest[];
  canUpdate: boolean;
  draftStart: ReturnType<typeof draftStartAction>;
  mutations: ReturnType<typeof footerMutationHandlers>;
  isDispatching: boolean;
  footerBusy: boolean;
  canDispatch: boolean;
  compact: boolean;
  modelSelect?: ReactNode;
  factory?: FactoriesFactory;
}) {
  const { viewFixture, factory, ...reviewArgs } = args;
  return { ...reviewArgs, fixture: viewFixture, confirmUnclearStart: factoryPlanningEnabled(factory) };
}

function analysisReviewPlacement(
  reviewArgs: ReturnType<typeof analysisReviewArgs>,
  placement: { unified: boolean; showPullRequestReview: boolean; showSidebarNote: boolean },
) {
  const { unified, showPullRequestReview, showSidebarNote } = placement;
  const review = unified ? undefined : analysisPopupReview(reviewArgs);
  return {
    reviewActions: showPullRequestReview ? analysisPopupReview({ ...reviewArgs, actionsOnly: true }) : undefined,
    panelReview: unified ? analysisPopupReview({ ...reviewArgs, compact: "stacked" }) : undefined,
    descriptionReview: showSidebarNote ? undefined : review,
    sidebarNote: showSidebarNote ? review : undefined,
  };
}

function analysisPopupReview(args: {
  fixture: WorkOrderSplitRunPopupProps["fixture"];
  organizationId?: string;
  factoryId?: string;
  factoryKey?: string;
  orderId?: string;
  orderNumber?: string;
  pullRequests?: FactoriesFactoryPullRequest[];
  canUpdate: boolean;
  draftStart: ReturnType<typeof draftStartAction>;
  mutations: ReturnType<typeof footerMutationHandlers>;
  isDispatching: boolean;
  footerBusy: boolean;
  canDispatch: boolean;
  compact: boolean | "stacked";
  actionsOnly?: boolean;
  ctaOnly?: boolean;
  modelSelect?: ReactNode;
  confirmUnclearStart?: boolean;
}) {
  return (
    <SplitRunReview
      footer={args.fixture.footer}
      organizationId={args.organizationId}
      factoryId={args.factoryId}
      factoryKey={args.factoryKey}
      orderId={args.orderId}
      orderNumber={args.orderNumber}
      pullRequests={args.pullRequests}
      canAct={args.canUpdate}
      onStart={args.draftStart}
      onArchive={args.mutations.onArchive}
      onReject={args.mutations.onReject}
      onContinueFixes={args.mutations.onContinueFixes}
      onStop={args.mutations.onStop}
      startBusy={args.isDispatching}
      actionBusy={args.footerBusy}
      startDisabled={!args.canDispatch}
      compact={args.compact}
      actionsOnly={args.actionsOnly}
      ctaOnly={args.ctaOnly}
      confirmUnclearStart={args.confirmUnclearStart}
      modelSelect={args.modelSelect}
    />
  );
}

type AnalysisDraftChromeArgs = {
  factory?: FactoriesFactory;
  organizationId?: string;
  factoryId?: string;
  orderId?: string;
  factoryKey?: string;
  lineId?: string;
  fixture: WorkOrderSplitRunPopupProps["fixture"];
  analysis: ReturnType<typeof useAnalysisPlanningSession>;
  planningFailure?: string;
  canUpdate: boolean;
  selection: DraftStartSelection;
  catalog?: FactoryLineRunnerModels;
  defaults: DraftStartDefaults;
  showPicker: boolean;
  onDraftStartChange: (next: DraftStartSelection) => void;
  disabled: boolean;
};

function analysisDraftChrome(args: AnalysisDraftChromeArgs) {
  const select = {
    catalog: args.catalog,
    ...args.selection,
    defaults: args.defaults,
    onChange: args.onDraftStartChange,
    disabled: args.disabled,
  };

  return {
    footerModelSelect: args.showPicker ? <DraftStartModelSelect {...select} appearance="labeled" /> : undefined,
    stripAnalysis: factoryPlanningEnabled(args.factory)
      ? draftStripAnalysis(args, args.showPicker ? <DraftStartModelSelect {...select} appearance="ghost" /> : undefined)
      : undefined,
  };
}

/** A draft with Planning on uses the compact review; a source-only draft keeps the classic one. */
function analysisReviewCompact(
  showSidebarNote: boolean,
  footerKind: WorkOrderSplitRunPopupProps["fixture"]["footer"]["kind"],
  sourceOnly: boolean,
) {
  return showSidebarNote || (footerKind === "draft" && !sourceOnly);
}

/** The console is wide. A Planning draft and a source-only draft keep the refine widths. */
function analysisPopupClassName(fullPage: boolean, unified: boolean, sourceOnly: boolean) {
  if (fullPage || sourceOnly) {
    return undefined;
  }
  if (unified) {
    return "h-[min(52rem,calc(100vh-5rem))] w-[min(72rem,calc(100vw-5rem))]";
  }
  return SPLIT_RUN_POPUP_DIALOG_CLASSNAME;
}

/**
 * The refine strip only shows for a draft.
 */
function analysisPopupView(fixture: WorkOrderSplitRunPopupProps["fixture"], factory: FactoriesFactory | undefined) {
  const sourceOnly = fixture.footer.kind === "draft" && !factoryPlanningEnabled(factory);
  return {
    sourceOnly,
    viewFixture: sourceOnly ? { ...fixture, footer: classicSplitRunFooter(fixture.footer) } : fixture,
  };
}

export function WorkOrderSplitRunPopup(props: WorkOrderSplitRunPopupProps) {
  return (
    <FactoryTaskScope factoryId={props.factoryId} orderId={props.orderId}>
      <WorkOrderSplitRunPopupContent {...props} />
    </FactoryTaskScope>
  );
}
