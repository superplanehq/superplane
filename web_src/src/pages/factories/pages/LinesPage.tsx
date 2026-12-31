import { useWorkspaceSubscription } from "../subscriptions/subscriptionActionContext";
import { configuredWorkspaceSubscription, usesSubscriptionRoundRobin } from "@/lib/subscriptionAssignment";
import { FactoryConfigurationNotice } from "../components/FactoryConfigurationNotice";
import { WorkspaceSubscriptionBadge } from "../components/WorkspaceSubscriptionBadge";
import { FactorySavePopover } from "./FactorySavePopover";
import { useFactoryPullRequestTarget } from "./useFactoryPullRequestTarget";
import { useFactoryConfigurationReadOnly } from "@/hooks/useFactoryConfigurationReadOnly";
import { PullRequestImportPicker } from "./PullRequestImportPicker";
import { IntakeOwnerCreationDialog } from "./IntakeOwnerCreationDialog";
import { SubscriptionIntakeOwnerRecovery } from "./SubscriptionIntakeOwnerRecovery";
import type {
  FactoriesFactory,
  FactoriesFactoryIntake,
  FactoriesFactoryLine,
  FactoriesFactoryPrFeedbackHandler,
  FactoriesWorkOrder,
  FactoriesWorkOrderSummary,
} from "@/api-client";
import { usePermissions } from "@/contexts/usePermissions";
import { useFactoryBacklogAnalysis } from "@/hooks/useBacklogAnalysisRuns";
import { useBacklogCustomRuns } from "@/hooks/useBacklogCustomRuns";
import {
  useDeleteFactoryAutomation,
  useFactoryAutomations,
  useFactoryBoardWorkOrders,
  type FactoryBoardWorkOrdersOptions,
  useUpdateFactoryLine,
  useWorkOrder,
  useWorkOrderArtifacts,
} from "@/hooks/useFactoryData";
import { useFactoryPRFeedbackHandlers } from "@/hooks/useFactoryPRFeedbackData";
import { useFactoryCustomAutomations } from "@/hooks/useFactoryCustomAutomationData";
import { useIntegration, useIntegrationResources } from "@/hooks/useIntegrations";
import { githubHostFromIntegration, isGitHubEnterpriseServerHost } from "@/lib/githubHost";
import { useCreateFactoryIntake, useFactoryIntakes } from "@/hooks/useFactoryIntakeData";
import { useExperimentalFeature } from "@/hooks/useExperimentalFeature";
import { factoryBoardLaneScrollKey, useFactoryBoardLaneScroll } from "@/hooks/useFactoryBoardLaneScroll";
import { useOrganizationUsers } from "@/hooks/useOrganizationData";
import { useOrgUserLookup } from "@/hooks/useOrgUserLookup";
import { getOrgUserDisplayFromUser } from "@/lib/orgUserDisplay";
import { useDismissOnEscape } from "@/hooks/useDismissOnEscape";
import { usePageTitle } from "@/hooks/usePageTitle";
import { useWorkspaceLoading } from "@/hooks/useWorkspaceLoading";
import { useWorkOrderCardActions } from "@/hooks/useWorkOrderCardActions";
import { getApiErrorMessage, isApiNotFound } from "@/lib/errors";
import { WORKSPACE_LOADING_COPY } from "@/lib/workspaceLoadingCopy";
import { showErrorToast, showSuccessToast } from "@/lib/toast";
import { cn } from "@/lib/utils";
import { FEATURE_FACTORY_EDITOR, FEATURE_FACTORY_PULL_REQUEST_MERGE } from "@/lib/experimentalFeatures";
import { useAutoLoadMoreOnScroll } from "@/hooks/useAutoLoadMoreOnScroll";
import { Button } from "@/components/ui/button";
import { FactoryEditorCanvas, FactoryStageCard } from "./FactoryEditorCanvas";
import { AlertTriangle, Clock, Pencil, Plus } from "lucide-react";
import { Link } from "@/components/Link/link";
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type DragEvent,
  type KeyboardEvent,
  type ReactNode,
} from "react";
import { flushSync } from "react-dom";
import { Navigate, useLocation, useNavigate, useParams } from "react-router";
import { backlogAnalysisCreditLabels, type BacklogAnalysisRun } from "../lib/backlogAnalysis";
import {
  customAutomationAllowsManualStart,
  customAutomationColumn,
  customAutomationMode,
  CUSTOM_AUTOMATION_TEMPLATE_ID,
  DEFAULT_CUSTOM_AUTOMATION_ICON,
  type CustomAutomationMode,
  type ManualCustomAutomation,
} from "../lib/customAutomation";
import { customAutomationIdFromSearch, factoryCustomAutomationSetupPath } from "../lib/customAutomationPaths";
import { useFactoriesLayout } from "../layout/factoriesLayoutContext";
import { WorkspacePageHeader } from "../layout/WorkspacePageHeader";
import { useColumnAutomationViewPreference, type ColumnAutomationView } from "../lib/columnAutomationViewPreference";
import {
  useLineBoardColumnColorViewPreference,
  type LineBoardColumnColorView,
} from "../lib/lineBoardColumnColorViewPreference";
import { useHostedCreditChrome } from "../lib/useHostedCreditEmptyBanner";
import { CreateFactoryAppDialog } from "../CreateFactoryAppDialog";
import { AddColumnAutomationPicker } from "./AddColumnAutomationPicker";
import { CustomAutomationSetupModal } from "./CustomAutomationSetupModal";
import { AddIntakePicker } from "./AddIntakePicker";
import { ScheduledIntakeSetupDialog } from "./ScheduledIntakeSetupDialog";
import { AddPRFeedbackPicker } from "./AddPRFeedbackPicker";
import { useAddColumnAutomation } from "./useAddColumnAutomation";
import { IntakeWebhookFailureNotice } from "./IntakeWebhookFailureNotice";
import { WebhookFailuresNotice } from "./WebhookFailuresNotice";
import { useIntakeWebhookRetry } from "./useIntakeWebhookRetry";
import { webhookSetupInProgress } from "@/lib/webhookSetup";
import { SlackIntakeSetupDialog } from "./SlackIntakeSetupDialog";
import { WebhookIntakeSetupDialog } from "./WebhookIntakeSetupDialog";
import { NextStepsPanel, WorkspaceNextStepsHeaderBadge } from "./NextStepsPanel";
import { useWorkspaceNextStepDeferral } from "./workspaceNextStepDeferral";
import {
  isWorkspaceNextStepDeferred,
  runWorkspaceNextStepAction,
  shouldForgetDeferredWorkspaceNextStep,
  isWorkspaceNextStepsQueryReady,
  workspaceNextStepBanner,
  workspaceNextSteps,
} from "./workspaceNextStepCatalog";
import { BacklogColumn, type BacklogIntakePanel } from "./BacklogColumn";
import { useColumnAutomationRun } from "@/hooks/useColumnAutomationRun";
import { AutomationRowContext } from "./AutomationRowContext";
import { StageRunsProvider } from "./stageRuns/StageRunsProvider";
import {
  cardMove,
  stageMoveDirection,
  savedCardStage,
  supportsCard,
  type AutomationMove,
} from "../lib/automationPlacement";

type BoardColumnPaging = {
  totalCount?: number | null;
  hasMore: boolean;
  canRetryFromStart?: boolean;
  isLoading: boolean;
  onLoadMore: () => void;
};

type BoardPaging = {
  backlog: BoardColumnPaging;
  open: BoardColumnPaging;
  done: BoardColumnPaging;
};
import { LineBoardViewMenu } from "./LineBoardViewMenu";
import { AddLineStageDialog } from "./AddLineStageDialog";
import {
  DiscardLineStagesDialog,
  LineStageEditStrip,
  LineStageEditToolbar,
  SaveLineStagesDialog,
} from "./LineStageEditor";
import { columnAutomationRowsSubheader } from "./columnAutomationRowsSubheader";
import { ColumnAutomationsHeaderSlot } from "./ColumnAutomationsIndicator";
import { useColumnAutomationCollapsePreference } from "@/hooks/useColumnAutomationCollapsePreference";
import type { ColumnAutomationRowAction } from "./ColumnAutomationsPopup";
import { LineBoardColumnCardList, LineBoardOrderCard, LineBoardWorkOrderCard } from "./LineBoardOrderCard";
import {
  buildLinePhaseBoard,
  collectLineBacklogOrders,
  collectLineDoneOrders,
  collectCustomStageRuns,
  collectLineVerifyOrders,
  doneColumnTotalCount,
  findBacklogAutomationApp,
  findClosureAutomationApp,
  isDoneLineColumn,
  visibleLineStageColumns,
  resolveColumnGlyph,
  resolvePhaseRunStatus,
  type LinePhaseColumn,
  type LinePhaseRunCard,
  type PhaseGlyphKind,
} from "../lib/linePhaseRuns";
import { flattenWorkOrderExecutions, isQueuedStepRow } from "../lib/workOrderExecutions";
import {
  latestDispatchForLine,
  boardLineIdFromNavigationState,
  canonicalWorkOrderNumber,
  displayedBoardLineId,
  peekOrderFromNavigationState,
  resolvePeekWorkOrder,
  resolveWorkOrderByNumber,
  workOrderRouteNeedsCanonicalRedirect,
} from "../lib/workOrderNumberResolution";
import {
  applyWorkOrderFilters,
  applyWorkOrderScope,
  applyWorkOrderSearch,
  boardWorkOrderScopeQuery,
  buildWorkOrderListEntries,
  countWorkOrderFilters,
  hasBoardClientFilters,
  visibleWorkOrderFilters,
  WORK_ORDER_SCOPES,
  type WorkOrderScope,
} from "../lib/workOrderListModel";
import { boardDoneResultsForStatuses, uniqueWorkOrdersById } from "../lib/workOrderListPagination";
import { pullRequestsFromWorkOrders } from "../lib/workOrderPullRequest";
import type { WorkOrderListState } from "../lib/useWorkOrderListState";
import { useWorkspaceWorkOrderListState } from "@/hooks/useWorkspaceWorkOrderListState";
import { useWorkOrdersHeaderShortcuts } from "../lib/useWorkOrdersHeaderShortcuts";
import { buildAssigneeFilterOptions, buildSourceFilterOptions } from "../lib/workOrderFilterOptions";
import { FilterChips } from "../workOrders/header/FilterChips";
import { FilterMenu } from "../workOrders/header/FilterMenu";
import { ScopePills, type ScopePillOption } from "../workOrders/header/ScopePills";
import { SearchField } from "../workOrders/header/SearchField";
import {
  WorkOrderBoardLane,
  WorkOrderKanbanBoard,
  workOrderKanbanLaneScrollClassName,
  workOrderKanbanLaneSizeClassName,
  type BoardLaneTone,
} from "../workOrders/WorkOrderBoardChrome";
import { type WorkOrderCardContext } from "../workOrders/WorkOrderCard";
import { WorkOrderSplitRunPopup } from "./work-order-split-run/WorkOrderSplitRunPopup";
import { canvasKeyForAutomation, type SplitRunCanvasKey } from "./work-order-split-run/splitRunCanvases";
import { columnAppsFromFactoryApps, splitRunFixtureForWorkOrder } from "./work-order-split-run/splitRunMocks";
import { useColumnAppCheckRuns } from "./work-order-split-run/useColumnAppCheckRuns";
import { useSplitRunFooterCloser } from "./work-order-split-run/useSplitRunFooterCloser";
import { useCurrentPopupDismiss } from "./work-order-split-run/useCurrentPopupDismiss";
import {
  factoryAppConfigurePath,
  factoryAppRunPath,
  factoryColumnAutomationViewPath,
  factoryDatadogIntakeSetupPath,
  factoryDependabotIntakeSetupPath,
  factoryHomePath,
  factoryIntakePath,
  factoryOverviewPath,
  factoryGitHubIntakeSetupPath,
  factoryJiraIntakeSetupPath,
  factoryLinearIntakeSetupPath,
  factoryPRFeedbackPath,
  factoryPRFeedbackSetupPath,
  factorySentryIntakeSetupPath,
  factorySettingsSectionPath,
  columnAutomationViewCanvasIdFromSearch,
  firstFactoryLineId,
  workOrderDetailPath,
  workOrderBoardLineIdFromSearch,
  intakeIdFromSearch,
  intakeSettingsTabFromSearch,
  isIntakeSearchOpen,
  isJiraIntakeSetupSearchOpen,
  isPlanningSearchOpen,
  isPRFeedbackSearchOpen,
  jiraIntakeIntegrationIdFromSearch,
  prFeedbackHandlerIdFromSearch,
  planningSettingsTabFromSearch,
  prFeedbackSettingsTabFromSearch,
  prFeedbackSetupKindFromSourceId,
} from "../lib/factoryPagePaths";
import { WorkspaceLoadingScreen } from "../layout/WorkspaceLoadingScreen";
import {
  factoryKanbanPageClassName,
  factorySectionHeaderClassName,
  factoryWorkOrdersBodyClassName,
} from "./factoryPageLayoutStyles";
import {
  applyColumnAutomationsOverlay,
  buildColumnAutomations,
  columnAutomationOpenPath,
  columnTitleForKey,
  isColumnKey,
  type ColumnAutomation,
  type ColumnKey,
} from "../lib/columnAutomations";
import { replaceLineStepParallelism } from "../lib/factoryLineFormShared";
import {
  hasLineStageChanges,
  lineStageNameError,
  insertStageBeforeDone,
  isDraftLineBoardStage,
  lineStageChanges,
  orderedLineBoardStages,
  removeLineBoardStage,
  reorderLineBoardStages,
  stagesForSave,
  type LineBoardStage,
} from "../lib/lineBoardStages";
import { ColumnLaneMenu } from "./ColumnLaneMenu";
import { ParallelismSettingsDialog } from "./ParallelismSettingsDialog";
import {
  addIntakeTemplatesForOrg,
  apiIntakeSource,
  intakeSourcesFromFactoryIntakes,
  isAddIntakeSoon,
  isLineIntakeSourceId,
  type AddIntakeTemplate,
} from "./lineIntakeModel";
import { isIntakeSettingsTab } from "./intakeSourceSettingsModel";
import { isPlanningSettingsTab } from "./planningSettingsModel";
import { useFactoryPreviewFlag } from "./factoryPreviewFlagsContext";
import { ColumnAutomationViewHost } from "./ColumnAutomationViewPopup";
import { IntakeSettingsHost } from "./IntakeSettingsHost";
import { PlanningSettingsHost } from "./PlanningSettingsHost";
import { PRFeedbackSettingsHost } from "./PRFeedbackSettingsHost";
import {
  PR_FEEDBACK_SETTINGS_COPY,
  hasAvailablePRFeedbackSource,
  isPRFeedbackSetupAvailable,
  isPRFeedbackSettingsTab,
  prFeedbackListenTitle,
  prFeedbackVCSIcon,
  takenPRFeedbackSourceIds,
  type PRFeedbackSource,
  type PRFeedbackSourceId,
} from "./prFeedbackSettingsModel";
import { isFactoryOnboardingComplete } from "./onboarding/onboardingStatus";
import { factoryLineBoardPath, taskRecoveryBoardPath } from "../lib/boardColumnSearch";
import { LaneListenerList, type LaneListener } from "./LaneListenerList";
import { usePRFeedbackWorkOrderAttention, useWorkOrderPRFeedbackLog } from "./useWorkOrderPRFeedbackRunHref";
import {
  normalizeColumnColors,
  serializeColumnColors,
  lineBoardColumnLaneProps,
  type LineBoardColumnColorId,
} from "./lineBoardColumnColors";

type LineBoardScope = Extract<WorkOrderScope, "all" | "my" | "unassigned">;

const LINE_BOARD_SCOPES: ReadonlyArray<ScopePillOption<LineBoardScope>> = WORK_ORDER_SCOPES.filter(
  (scope): scope is ScopePillOption<LineBoardScope> =>
    scope.id === "all" || scope.id === "my" || scope.id === "unassigned",
);

function lineBoardWorkOrderScope(scope: WorkOrderScope): LineBoardScope {
  if (scope === "my" || scope === "unassigned") {
    return scope;
  }
  return "all";
}

function boardWorkOrdersPageOptions(
  state: WorkOrderListState,
  lineId: string | undefined,
  currentUserId?: string,
): FactoryBoardWorkOrdersOptions {
  return {
    ...boardWorkOrderScopeQuery(lineBoardWorkOrderScope(state.scope), state.filters.assigneeIds, currentUserId),
    ...(state.filters.taskLabelIds.length ? { labelIds: state.filters.taskLabelIds } : {}),
    done: {
      lineId,
      results: boardDoneResultsForStatuses(state.filters.statuses),
    },
  };
}

function boardWorkOrdersWhileTaskLineLoads(
  state: WorkOrderListState,
  currentUserId?: string,
): FactoryBoardWorkOrdersOptions {
  return {
    ...boardWorkOrdersPageOptions(state, undefined, currentUserId),
    done: { enabled: false },
  };
}

function applyVisibleWorkOrders(
  workOrders: FactoriesWorkOrder[],
  factory: FactoriesFactory | null | undefined,
  state: WorkOrderListState,
  currentUserId: string | undefined,
  showPullRequestMerge: boolean,
): FactoriesWorkOrder[] {
  const entries = factory ? buildWorkOrderListEntries(workOrders, factory) : [];
  const visibleIds = new Set(
    applyWorkOrderSearch(
      applyWorkOrderFilters(
        applyWorkOrderScope(entries, lineBoardWorkOrderScope(state.scope), currentUserId),
        {
          ...state.filters,
          lineIds: [],
        },
        { showPullRequestMerge },
      ),
      state.search,
    ).map((entry) => entry.id),
  );
  return uniqueWorkOrdersById(
    workOrders.filter((order) => {
      const id = order.id;
      if (!id) {
        return false;
      }
      return visibleIds.has(id);
    }),
  );
}

function prFeedbackSetupHref(
  organizationId: string,
  factoryKey: string,
  lineId: string | undefined,
  sourceId: PRFeedbackSourceId,
): string | undefined {
  if (!lineId) {
    return undefined;
  }
  return factoryPRFeedbackSetupPath(organizationId, factoryKey, prFeedbackSetupKindFromSourceId(sourceId));
}

type EditMode = "board" | "canvas";

export function LinesPage() {
  const configurationReadOnly = useFactoryConfigurationReadOnly();
  const layout = useFactoriesLayout();
  const { organizationId, factoryId, routeSegment, factory, openCreateWorkOrder } = layout;
  const subscription = configuredWorkspaceSubscription(factory?.onboarding);
  const { canAct, currentUserId, isLoading: permissionsLoading } = usePermissions();
  const { orderNumber: routeOrderNumber } = useParams<{ orderNumber?: string }>();
  const { key: locationKey, search: boardSearch, state: locationState } = useLocation();
  const boardLineId = workOrderBoardLineIdFromSearch(boardSearch);
  // Navigating to the board URL can remount the editor and discard the stage draft.
  const [editorSearch, setEditorSearch] = useState<string | null>(null);
  const search = editorSearch ?? boardSearch;
  const navigate = useNavigate();
  const showColumnAutomations = useFactoryPreviewFlag("columnAutomations");
  const canChooseAutomationView = useFactoryPreviewFlag("columnAutomationRows") && showColumnAutomations;
  const { view: columnAutomationView, setView: setColumnAutomationView } = useColumnAutomationViewPreference();
  const { view: columnColorView, setView: setColumnColorView } = useLineBoardColumnColorViewPreference();
  const showAutomationRows = canChooseAutomationView && columnAutomationView === "names";
  const intakeOpen = isIntakeSearchOpen(search);
  const intakeId = intakeIdFromSearch(search);
  const intakeSettingsTab = intakeSettingsTabFromSearch(search);
  const automationViewCanvasId = columnAutomationViewCanvasIdFromSearch(search);
  const customAutomationAutomationId = customAutomationIdFromSearch(search);
  const prFeedbackOpen = isPRFeedbackSearchOpen(search);
  const planningOpen = isPlanningSearchOpen(search);
  const automationSettingsOpen = Boolean(
    intakeOpen ||
      automationViewCanvasId ||
      customAutomationAutomationId !== undefined ||
      prFeedbackOpen ||
      planningOpen,
  );
  const planningSettingsTab = planningSettingsTabFromSearch(search);
  const prFeedbackSettingsTab = prFeedbackSettingsTabFromSearch(search);
  const prFeedbackHandlerId = prFeedbackHandlerIdFromSearch(search);
  const listState = useWorkspaceWorkOrderListState(organizationId, factoryId);
  const lines = useMemo(() => factory?.lines ?? [], [factory?.lines]);
  const navigationLineId = boardLineIdFromNavigationState(locationState);
  const lineSources = { queryLineId: boardLineId, navigationLineId, lines };
  const knownBoardLineId = displayedBoardLineId(lineSources);
  const taskLineOrderId = !knownBoardLineId && routeOrderNumber ? routeOrderNumber : "";
  const taskLineQuery = useWorkOrder(organizationId, factoryId, taskLineOrderId);
  const { data: taskForBoardLine, isLoading: taskLineLoading } = taskLineQuery;
  const taskLinePending = Boolean(taskLineOrderId) && taskLineLoading && !taskForBoardLine;
  const firstLineId = firstFactoryLineId(factory);
  const selectedLineId = displayedBoardLineId({
    ...lineSources,
    order: taskForBoardLine,
    fallbackLineId: taskLinePending ? undefined : firstLineId,
  });
  const {
    workOrders,
    isLoading: workOrdersLoading,
    isPlaceholderData,
    backlog: backlogPage,
    open: openPage,
    done: donePage,
  } = useFactoryBoardWorkOrders(
    organizationId,
    factoryId,
    taskLinePending
      ? boardWorkOrdersWhileTaskLineLoads(listState, currentUserId)
      : boardWorkOrdersPageOptions(listState, selectedLineId, currentUserId),
  );
  const pullRequests = useMemo(() => pullRequestsFromWorkOrders(workOrders), [workOrders]);
  const { data: factoryApps = [] } = useFactoryAutomations(organizationId, factoryId);
  const deleteAutomation = useDeleteFactoryAutomation(organizationId, factoryId);
  const prFeedbackHandlersQuery = useFactoryPRFeedbackHandlers(organizationId, factoryId);
  const prFeedbackHandlers = prFeedbackHandlersQuery.data ?? [];
  const { data: factoryIntakes = [] } = useFactoryIntakes(organizationId, factoryId);
  const createIntake = useCreateFactoryIntake(organizationId, factoryId);
  const intakeWebhookRetry = useIntakeWebhookRetry(organizationId, factoryId);
  const configuredIntakes = useMemo(() => intakeSourcesFromFactoryIntakes(factoryIntakes), [factoryIntakes]);
  const showAddIntakeControl = useFactoryPreviewFlag("addIntakeControl");
  const { has: hasExperimentalFeature } = useExperimentalFeature(organizationId);
  const factoryEditorEnabled = hasExperimentalFeature(FEATURE_FACTORY_EDITOR);
  const showPullRequestMerge = hasExperimentalFeature(FEATURE_FACTORY_PULL_REQUEST_MERGE);
  const usePageTotals = !isPlaceholderData && !hasBoardClientFilters(listState, showPullRequestMerge);
  const takenIntakeSourceIds = useMemo(
    (): string[] => configuredIntakes.map((intake) => intake.source.id),
    [configuredIntakes],
  );
  const [addIntakeOpen, setAddIntakeOpen] = useState(false);
  const [scheduledIntakeOpen, setScheduledIntakeOpen] = useState(false);
  const [slackIntakeOpen, setSlackIntakeOpen] = useState(false);
  const [webhookIntakeOpen, setWebhookIntakeOpen] = useState(false);
  const [ownerIntakeTemplate, setOwnerIntakeTemplate] = useState<AddIntakeTemplate>();
  const [addPRFeedbackOpen, setAddPRFeedbackOpen] = useState(false);
  const [editor, setEditor] = useState<{ lineId: string; mode: EditMode } | null>(null);
  const appRepository = factory?.onboarding?.appRepository?.trim() ?? "";
  const githubIntegrationId = factory?.onboarding?.vcsIntegrationId?.trim() ?? "";
  const githubIntegration = useIntegration(organizationId, githubIntegrationId);
  const githubHost = githubHostFromIntegration(githubIntegration.data);
  const hideDependabot = isGitHubEnterpriseServerHost(githubHost);
  const addIntakeTemplates = useMemo(
    () => addIntakeTemplatesForOrg(hasExperimentalFeature, { hideDependabot }),
    [hasExperimentalFeature, hideDependabot],
  );
  const vcsProvider = factory?.onboarding?.vcsProvider;
  const supportsReviewBots = vcsProvider !== "bitbucket";
  const catalogParameters = appRepository ? { repository: appRepository } : undefined;
  useIntegrationResources(organizationId, githubIntegrationId, "status_check", catalogParameters, {
    enabled: addPRFeedbackOpen && Boolean(githubIntegrationId),
  });
  useIntegrationResources(organizationId, githubIntegrationId, "review_bot", catalogParameters, {
    enabled: addPRFeedbackOpen && Boolean(githubIntegrationId) && supportsReviewBots,
  });
  const [peekHint, setPeekHint] = useState<FactoriesWorkOrder | null>(null);
  const boardReturnHref = factoryLineBoardPath(organizationId, routeSegment, {
    lineId: selectedLineId,
    firstLineId,
  });
  const closePeek = () => {
    setPeekHint(null);
    navigate(boardReturnHref, { replace: true });
  };
  // A refresh can remove the popup before the archive response arrives.
  const dismissArchivedPeek = useCurrentPopupDismiss(
    `${locationKey}:${routeOrderNumber ?? peekHint?.id ?? ""}`,
    closePeek,
  );
  const cardActions = useWorkOrderCardActions(organizationId, factoryId);
  const {
    addressingFeedbackOrderIds,
    addressingFeedbackLabels,
    waitingOnChecksOrderIds,
    checksPassedOrderIds,
    checksPassedLabels,
    fixesPausedOrderIds,
  } = usePRFeedbackWorkOrderAttention(pullRequests, prFeedbackHandlers);

  const { headerKicker: hostedCreditHeaderKicker } = useHostedCreditChrome(organizationId, routeSegment);
  const canUpdate = canAct("factories", "update") && !configurationReadOnly;
  const canUpdateWorkOrders = canAct("work_orders", "update");
  const canCreateWorkOrder = canAct("work_orders", "create");
  const visibleWorkOrders = useMemo(
    () => applyVisibleWorkOrders(workOrders, factory, listState, currentUserId, showPullRequestMerge),
    [currentUserId, factory, listState.filters, listState.scope, listState.search, showPullRequestMerge, workOrders],
  );
  const listPermalink = useMemo(
    () => resolveWorkOrderByNumber(workOrders, routeOrderNumber, workOrdersLoading),
    [routeOrderNumber, workOrders, workOrdersLoading],
  );
  const describePermalinkId = !taskLineOrderId && listPermalink.status === "not-found" ? (routeOrderNumber ?? "") : "";
  const permalinkQuery = useWorkOrder(organizationId, factoryId, describePermalinkId);
  // Enabling a second observer after a list miss can re-fetch a failed lookup.
  const routeTaskQuery = taskLineOrderId ? taskLineQuery : describePermalinkId ? permalinkQuery : undefined;
  const { data: describedPermalink, isLoading: describedPermalinkLoading } = routeTaskQuery ?? {};
  const permalink = useMemo(() => {
    if (listPermalink.status === "found") {
      return listPermalink;
    }
    if (describedPermalink) {
      return { status: "found" as const, order: describedPermalink, matchedBy: "number" as const };
    }
    if (describedPermalinkLoading) {
      return { status: "loading" as const, order: null, matchedBy: null };
    }
    return listPermalink;
  }, [describedPermalink, describedPermalinkLoading, listPermalink]);
  const selectedLine = useMemo(
    () => (selectedLineId ? (lines.find((line) => line.id === selectedLineId) ?? null) : null),
    [lines, selectedLineId],
  );
  const pullRequestTarget = useFactoryPullRequestTarget(selectedLineId);
  const canEditFactory =
    factoryEditorEnabled && (canUpdate || (canAct("factories", "update") && Boolean(pullRequestTarget?.synced)));
  const stageEditing =
    selectedLine?.id && editor?.lineId === selectedLine.id && (editor.mode === "canvas" ? canEditFactory : canUpdate)
      ? editor.mode
      : null;
  const navigationPeekOrder = peekOrderFromNavigationState(locationState);
  const peekOrder = resolvePeekWorkOrder(permalink, routeOrderNumber, navigationPeekOrder, peekHint);
  // PR import can deliberately open an archived task that the describe endpoint does not return.
  const viewingArchivedImport = peekOrder === navigationPeekOrder && peekOrder?.result === "RESULT_ARCHIVED";
  const taskNotFound = !viewingArchivedImport && (describedPermalink === null || isApiNotFound(routeTaskQuery?.error));

  usePageTitle([factory?.name?.trim() || "Workspace"]);

  const takenPRFeedbackSources = takenPRFeedbackSourceIds(prFeedbackHandlers);
  const canAddPRFeedback = canUpdate && hasAvailablePRFeedbackSource(takenPRFeedbackSources);
  const nextSteps = workspaceNextSteps({
    onboardingComplete: isFactoryOnboardingComplete(factory),
    canConfigure: canUpdate,
    takenPRFeedbackSources,
    prFeedbackHandlersReady: isWorkspaceNextStepsQueryReady(prFeedbackHandlersQuery),
  });
  const nextStepBanner = workspaceNextStepBanner(nextSteps);
  const nextStepDeferral = useWorkspaceNextStepDeferral(factoryId);
  const nextStepsCollapsed = isWorkspaceNextStepDeferred(nextStepBanner, nextStepDeferral.deferredStepId);

  useEffect(() => {
    if (shouldForgetDeferredWorkspaceNextStep(nextStepDeferral.deferredStepId, takenPRFeedbackSources)) {
      nextStepDeferral.forget();
    }
  }, [nextStepDeferral.deferredStepId, nextStepDeferral.forget, takenPRFeedbackSources]);

  const canonicalNumber = canonicalWorkOrderNumber(permalink.order);
  const redirectCanonical = Boolean(
    routeOrderNumber && canonicalNumber && workOrderRouteNeedsCanonicalRedirect(permalink, routeOrderNumber),
  );
  const holdBoard =
    workOrdersLoading && !isPlaceholderData && !redirectCanonical && !taskNotFound && Boolean(selectedLine);
  const overlayHoldsBoard = useWorkspaceLoading(WORKSPACE_LOADING_COPY.board, holdBoard);

  if (taskNotFound) {
    return (
      <TaskPermalinkUnavailable
        boardHref={taskRecoveryBoardPath(layout, selectedLineId, {
          canReadTasks: canAct("work_orders", "read"),
        })}
        workspaceHref={factoryOverviewPath(organizationId, routeSegment)}
      />
    );
  }

  if (redirectCanonical && canonicalNumber) {
    return <Navigate to={workOrderDetailPath(organizationId, routeSegment, canonicalNumber, boardLineId)} replace />;
  }

  if (!selectedLine) {
    if (taskLinePending || (routeOrderNumber && permalink.status === "loading")) {
      return (
        <div className="flex h-full min-h-0 min-w-0 w-full">
          <p className="px-6 py-8 text-[13px] text-muted-foreground">Loading task…</p>
        </div>
      );
    }
    return <Navigate to={factoryOverviewPath(organizationId, routeSegment)} replace />;
  }

  if (isJiraIntakeSetupSearchOpen(search) && selectedLine.id) {
    return (
      <Navigate
        to={factoryJiraIntakeSetupPath(organizationId, routeSegment, {
          integrationId: jiraIntakeIntegrationIdFromSearch(search) || undefined,
        })}
        replace
      />
    );
  }

  if (holdBoard) {
    return overlayHoldsBoard ? null : <WorkspaceLoadingScreen message={WORKSPACE_LOADING_COPY.board} />;
  }

  const settingsIntake = intakeOpen ? configuredIntakes.find((intake) => intake.intakeId === intakeId) : undefined;

  const intakePanel: BacklogIntakePanel | undefined = showColumnAutomations
    ? undefined
    : {
        sources: configuredIntakes,
        showAddIntake: showAddIntakeControl,
        onOpenSettings: (intake) => navigate(factoryIntakePath(organizationId, routeSegment, intake.intakeId)),
        onAddIntake: () => setAddIntakeOpen(true),
      };

  const verifyIcon = prFeedbackVCSIcon(vcsProvider);
  const verifyListeners: LaneListener[] = prFeedbackHandlers.flatMap((handler) => {
    if (!handler.id) {
      return [];
    }
    return [
      {
        id: handler.id,
        title: prFeedbackListenTitle(handler.source),
        iconSrc: verifyIcon.iconSrc,
        iconAlt: verifyIcon.iconAlt,
        healthy: handler.healthy !== false,
        needsRepairLabel: "Needs repair",
        settingsLabel: "Open PR feedback settings",
        testId: `lines-verify-listener-${handler.id}`,
        onOpenSettings: () => navigate(factoryPRFeedbackPath(organizationId, routeSegment, undefined, handler.id)),
      },
    ];
  });

  const createPRFeedbackFromSource = (source: PRFeedbackSource) => {
    if (!isPRFeedbackSetupAvailable(source.id) || takenPRFeedbackSources.includes(source.id)) {
      return;
    }
    const href = prFeedbackSetupHref(organizationId, routeSegment, selectedLine.id, source.id);
    if (!href) {
      return;
    }
    setAddPRFeedbackOpen(false);
    navigate(href);
  };

  const createIntakeFromTemplate = (template: AddIntakeTemplate) => {
    setAddIntakeOpen(false);
    if (
      isAddIntakeSoon(template, hasExperimentalFeature) ||
      (template.id !== CUSTOM_AUTOMATION_TEMPLATE_ID && takenIntakeSourceIds.includes(template.id))
    ) {
      return;
    }
    if (template.id === CUSTOM_AUTOMATION_TEMPLATE_ID) {
      if (selectedLine.id) {
        navigate(factoryCustomAutomationSetupPath(organizationId, routeSegment, undefined, "backlog"));
      }
      return;
    }
    if (template.id === "scheduled-intake") {
      setScheduledIntakeOpen(true);
      return;
    }
    if (template.id === "github-issues") {
      if (selectedLine.id) {
        navigate(factoryGitHubIntakeSetupPath(organizationId, routeSegment));
      }
      return;
    }
    if (template.id === "sentry-exceptions") {
      if (selectedLine.id) {
        navigate(factorySentryIntakeSetupPath(organizationId, routeSegment));
      }
      return;
    }
    if (template.id === "dependabot-alerts") {
      if (selectedLine.id) {
        navigate(factoryDependabotIntakeSetupPath(organizationId, routeSegment));
      }
      return;
    }
    if (template.id === "jira-issues") {
      if (selectedLine.id) {
        navigate(factoryJiraIntakeSetupPath(organizationId, routeSegment));
      }
      return;
    }
    if (template.id === "datadog") {
      if (selectedLine.id) {
        navigate(factoryDatadogIntakeSetupPath(organizationId, routeSegment));
      }
      return;
    }
    if (template.id === "linear-issues") {
      if (selectedLine.id) {
        navigate(factoryLinearIntakeSetupPath(organizationId, routeSegment));
      }
      return;
    }
    if (template.id === "slack-mentions") {
      setSlackIntakeOpen(true);
      return;
    }
    if (template.id === "webhook") {
      setWebhookIntakeOpen(true);
      return;
    }
    if (!isLineIntakeSourceId(template.id)) {
      showErrorToast("This intake template is not available yet.");
      return;
    }
    if (subscription && !usesSubscriptionRoundRobin(factory?.onboarding)) {
      setOwnerIntakeTemplate(template);
      return;
    }
    void createDefaultIntake(
      template.id,
      subscription && usesSubscriptionRoundRobin(factory?.onboarding)
        ? factory?.onboarding?.codexDefaultOwnerId
        : undefined,
    ).catch((error) => {
      showErrorToast(getApiErrorMessage(error, "Failed to create intake automation"));
    });
  };

  const createDefaultIntake = async (sourceId: Parameters<typeof apiIntakeSource>[0], defaultOwnerId?: string) => {
    const intake = await createIntake.mutateAsync({
      source: apiIntakeSource(sourceId),
      ...(defaultOwnerId ? { settings: { defaultOwnerId } } : {}),
    });
    if (intake.canvasId)
      navigate(
        factoryAppConfigurePath(organizationId, routeSegment, intake.canvasId, {
          from: "lines",
          lineId: selectedLine.id,
        }),
      );
  };

  const openWorkOrder = (orderId: string, order?: FactoriesWorkOrder) => {
    const target = order ?? workOrders.find((item) => item.id === orderId) ?? { id: orderId };
    const number = canonicalWorkOrderNumber(target);
    if (!number) {
      setPeekHint(target);
      return;
    }
    navigate(workOrderDetailPath(organizationId, routeSegment, number), {
      state: { peekOrder: target, lineId: selectedLine.id },
    });
  };

  const viewedAutomation = factoryApps.find((app) => app.id === automationViewCanvasId);
  const canDeleteViewedAutomation = canUpdate && Boolean(viewedAutomation?.id);
  const openAutomationSettings = (automation: ColumnAutomation) => {
    const href = columnAutomationOpenPath(automation, {
      organizationId,
      factoryKey: routeSegment,
      customEditingEnabled: canUpdate,
    });
    if (!href) return;
    if (stageEditing === "canvas") {
      setEditorSearch(new URL(href, window.location.origin).search);
      return;
    }
    navigate(href);
  };
  const closeAutomationView = () => {
    if (editorSearch !== null) {
      setEditorSearch(null);
      return;
    }
    navigate(factoryHomePath(organizationId, routeSegment));
  };
  const deleteViewedAutomation = async () => {
    if (!automationViewCanvasId) {
      return;
    }
    try {
      await deleteAutomation.mutateAsync(automationViewCanvasId);
      showSuccessToast("Automation deleted.");
      closeAutomationView();
    } catch (error) {
      showErrorToast(getApiErrorMessage(error, "Failed to delete automation"));
      throw error;
    }
  };

  return (
    <div className="flex h-full min-h-0 min-w-0 w-full" data-testid="lines-detail-page">
      {settingsIntake ? (
        <IntakeSettingsHost
          key={settingsIntake.intakeId}
          organizationId={organizationId}
          factoryId={factoryId}
          factoryKey={routeSegment}
          lineId={selectedLine.id}
          intake={settingsIntake}
          repository={factory?.onboarding?.backlogRepository}
          vcsIntegrationId={factory?.onboarding?.vcsIntegrationId}
          initialTab={isIntakeSettingsTab(intakeSettingsTab) ? intakeSettingsTab : "general"}
          onClose={closeAutomationView}
        />
      ) : null}
      {ownerIntakeTemplate && isLineIntakeSourceId(ownerIntakeTemplate.id) ? (
        <IntakeOwnerCreationDialog
          organizationId={organizationId}
          factoryId={factoryId}
          onClose={() => setOwnerIntakeTemplate(undefined)}
          onCreate={(ownerId) =>
            createDefaultIntake(ownerIntakeTemplate.id as Parameters<typeof apiIntakeSource>[0], ownerId)
          }
        />
      ) : null}
      {scheduledIntakeOpen ? (
        <ScheduledIntakeSetupDialog
          organizationId={organizationId}
          factoryId={factoryId}
          onClose={() => setScheduledIntakeOpen(false)}
          onCreated={(canvasId) => {
            setScheduledIntakeOpen(false);
            navigate(factoryColumnAutomationViewPath(organizationId, routeSegment, canvasId));
          }}
        />
      ) : null}
      {slackIntakeOpen ? (
        <SlackIntakeSetupDialog
          organizationId={organizationId}
          factoryId={factoryId}
          onClose={() => setSlackIntakeOpen(false)}
        />
      ) : null}
      {webhookIntakeOpen ? (
        <WebhookIntakeSetupDialog
          organizationId={organizationId}
          factoryId={factoryId}
          factoryKey={routeSegment}
          onClose={() => setWebhookIntakeOpen(false)}
          onCreated={() => setWebhookIntakeOpen(false)}
        />
      ) : null}
      <AddIntakePicker
        open={addIntakeOpen}
        onClose={() => setAddIntakeOpen(false)}
        onSelect={createIntakeFromTemplate}
        templates={addIntakeTemplates}
        takenSourceIds={takenIntakeSourceIds}
      />
      <AddPRFeedbackPicker
        open={addPRFeedbackOpen}
        onClose={() => setAddPRFeedbackOpen(false)}
        onSelect={createPRFeedbackFromSource}
        takenSourceIds={takenPRFeedbackSources}
        vcsProvider={vcsProvider}
      />
      {automationViewCanvasId ? (
        <ColumnAutomationViewHost
          organizationId={organizationId}
          factoryId={factoryId}
          factoryKey={routeSegment}
          lineId={selectedLine.id}
          canvasId={automationViewCanvasId}
          columnKey={viewedAutomation?.columnKey}
          title={viewedAutomation?.name?.trim() || "Automation"}
          onClose={closeAutomationView}
          onDelete={canDeleteViewedAutomation ? deleteViewedAutomation : undefined}
          deletePending={deleteAutomation.isPending}
        />
      ) : null}
      {customAutomationAutomationId !== undefined && canAct("factories", "update") && selectedLine.id ? (
        <CustomAutomationSetupModal
          key={customAutomationAutomationId ?? "new"}
          yamlEnabled
          automationId={customAutomationAutomationId ?? undefined}
          columnKey={customAutomationColumn(new URLSearchParams(search).get("automationColumn"))}
          onClose={closeAutomationView}
        />
      ) : null}
      {planningOpen ? (
        <PlanningSettingsHost
          organizationId={organizationId}
          factoryId={factoryId}
          factoryKey={routeSegment}
          lineId={selectedLine.id}
          initialTab={isPlanningSettingsTab(planningSettingsTab) ? planningSettingsTab : "general"}
          onClose={closeAutomationView}
        />
      ) : null}
      {prFeedbackOpen ? (
        <PRFeedbackSettingsHost
          organizationId={organizationId}
          factoryId={factoryId}
          factoryKey={routeSegment}
          githubIntegrationId={githubIntegrationId}
          vcsProvider={vcsProvider}
          repository={appRepository}
          lineId={selectedLine.id}
          canUpdate={canAct("factories", "update")}
          handlerId={prFeedbackHandlerId}
          initialTab={isPRFeedbackSettingsTab(prFeedbackSettingsTab) ? prFeedbackSettingsTab : "general"}
          onClose={closeAutomationView}
        />
      ) : null}
      <div className={factoryKanbanPageClassName}>
        {stageEditing !== "canvas" && (
          <div className="shrink-0">
            <LineDetailHeader
              organizationId={organizationId}
              routeSegment={routeSegment}
              workOrders={workOrders}
              factory={factory}
              state={listState}
              hostedCreditHeaderKicker={hostedCreditHeaderKicker}
              nextStepsRestore={
                nextStepsCollapsed && nextStepBanner ? (
                  <WorkspaceNextStepsHeaderBadge title={nextStepBanner.badgeLabel} onOpen={nextStepDeferral.restore} />
                ) : undefined
              }
              intakes={factoryIntakes}
              automationView={canChooseAutomationView ? columnAutomationView : undefined}
              onAutomationViewChange={canChooseAutomationView ? setColumnAutomationView : undefined}
              colorView={columnColorView}
              onColorViewChange={setColumnColorView}
              onEditStages={
                canUpdate && !stageEditing && selectedLineId
                  ? () => setEditor({ lineId: selectedLineId, mode: "board" })
                  : undefined
              }
              onOpenFactoryEditor={
                canEditFactory && !stageEditing && selectedLineId
                  ? () => setEditor({ lineId: selectedLineId, mode: "canvas" })
                  : undefined
              }
            />
            <SubscriptionIntakeOwnerRecovery />
            <WebhookFailuresNotice
              organizationId={organizationId}
              factoryId={factoryId}
              integrationsBasePath={factorySettingsSectionPath(
                organizationId,
                routeSegment,
                "organization",
                "integrations",
              )}
            />
            {configuredIntakes
              .filter(
                (intake) =>
                  !canAct("integrations", "read") &&
                  intake.source.id === "github-issues" &&
                  intake.health === "HEALTH_WEBHOOK_FAILED",
              )
              .map((intake) => (
                <IntakeWebhookFailureNotice
                  key={intake.intakeId}
                  message={intake.healthMessage}
                  repository={intake.resourceId}
                  host={githubHost}
                  retrying={intakeWebhookRetry.retrying || webhookSetupInProgress(intake.webhookSetupState)}
                  onRetry={() => intakeWebhookRetry.retryIntake(intake)}
                />
              ))}
            <NextStepsPanel
              steps={nextSteps}
              collapsed={nextStepsCollapsed}
              onContinue={(step) =>
                runWorkspaceNextStepAction(step.action, {
                  openPRFeedbackSetup: (sourceId) => {
                    const href = prFeedbackSetupHref(organizationId, routeSegment, selectedLine.id, sourceId);
                    if (href) {
                      navigate(href);
                    }
                  },
                })
              }
              onDefer={() => {
                if (nextStepBanner) {
                  nextStepDeferral.defer(nextStepBanner.activeStep.id);
                }
              }}
            />
          </div>
        )}
        <div className={cn(factoryWorkOrdersBodyClassName, stageEditing === "canvas" && "pt-3")}>
          <LineDetail
            organizationId={organizationId}
            factoryId={factoryId}
            factoryKey={routeSegment}
            line={selectedLine}
            apps={factoryApps}
            workOrders={visibleWorkOrders}
            cardsPending={Boolean(isPlaceholderData)}
            canCreateWorkOrder={canCreateWorkOrder || permissionsLoading}
            canUpdate={canUpdate}
            canManageStages={canUpdate || (canEditFactory && stageEditing === "canvas")}
            stageEditing={stageEditing}
            automationSettingsOpen={automationSettingsOpen}
            onOpenAutomationSettings={openAutomationSettings}
            onExitStageEditing={() => setEditor(null)}
            onCreateWorkOrder={openCreateWorkOrder}
            intakePanel={intakePanel}
            onAddIntake={canUpdate ? () => setAddIntakeOpen(true) : undefined}
            verifyListeners={showColumnAutomations ? [] : verifyListeners}
            onAddPRFeedback={
              showColumnAutomations ? undefined : canAddPRFeedback ? () => setAddPRFeedbackOpen(true) : undefined
            }
            factoryIntakes={factoryIntakes}
            prFeedbackHandlers={prFeedbackHandlers}
            appRepository={appRepository}
            backlogRepository={factory?.onboarding?.backlogRepository?.trim() ?? ""}
            defaultBranch={factory?.onboarding?.defaultBranch?.trim() ?? ""}
            githubIntegrationId={githubIntegrationId}
            vcsProvider={vcsProvider}
            showColumnAutomations={showColumnAutomations || stageEditing === "canvas"}
            showAutomationRows={showAutomationRows}
            colorView={columnColorView}
            columnPaging={{
              backlog: {
                totalCount: usePageTotals ? backlogPage.totalCount : undefined,
                hasMore: !isPlaceholderData && backlogPage.hasNextPage,
                canRetryFromStart: !isPlaceholderData && backlogPage.canRetryFromStart,
                isLoading: backlogPage.isFetching,
                onLoadMore: backlogPage.fetchNextPage,
              },
              open: {
                hasMore: !isPlaceholderData && openPage.hasNextPage,
                canRetryFromStart: !isPlaceholderData && openPage.canRetryFromStart,
                isLoading: openPage.isFetching,
                onLoadMore: openPage.fetchNextPage,
              },
              done: {
                totalCount: usePageTotals ? donePage.totalCount : undefined,
                hasMore: !isPlaceholderData && donePage.hasNextPage,
                canRetryFromStart: !isPlaceholderData && donePage.canRetryFromStart,
                isLoading: donePage.isFetching,
                onLoadMore: donePage.fetchNextPage,
              },
            }}
            workOrderCardContext={{
              organizationId,
              factoryId,
              factoryKey: routeSegment,
              canDispatch: canUpdateWorkOrders,
              preferredLineName: selectedLine.name,
              canAssign: canUpdateWorkOrders,
              addressingFeedbackOrderIds,
              addressingFeedbackLabels,
              waitingOnChecksOrderIds,
              checksPassedOrderIds,
              checksPassedLabels,
              fixesPausedOrderIds,
              pullRequests,
              ...cardActions,
            }}
            peekOrder={peekOrder ?? undefined}
            onOpenWorkOrder={openWorkOrder}
            onClosePeek={closePeek}
            onArchivePeek={dismissArchivedPeek}
            planningEnabled={factory?.planning?.enabled !== false}
          />
        </div>
      </div>
    </div>
  );
}

function TaskPermalinkUnavailable({ boardHref, workspaceHref }: { boardHref?: string; workspaceHref: string }) {
  return (
    <div className="flex min-h-full items-center justify-center bg-background px-6 text-foreground">
      <div className="max-w-md rounded-lg border border-border bg-card p-8 text-center">
        <div className="mx-auto mb-4 flex h-10 w-10 items-center justify-center rounded-full bg-destructive/10 text-destructive">
          <AlertTriangle className="h-5 w-5" aria-hidden />
        </div>
        <h1 className="text-[16px] font-semibold tracking-[-0.01em] text-foreground">This task could not be opened.</h1>
        <p className="mt-2 text-[13px] text-muted-foreground">
          It may have been deleted or you may not have access to it.
        </p>
        <Link
          href={boardHref ?? workspaceHref}
          className="mt-6 inline-flex items-center justify-center rounded-md bg-primary px-4 py-2 text-[13px] font-medium text-primary-foreground hover:opacity-90"
        >
          {boardHref ? "Back to board" : "Back to workspace"}
        </Link>
      </div>
    </div>
  );
}

function LineDetailHeader({
  organizationId,
  routeSegment,
  workOrders,
  factory,
  state,
  hostedCreditHeaderKicker,
  nextStepsRestore,
  intakes,
  automationView,
  onAutomationViewChange,
  colorView,
  onColorViewChange,
  onEditStages,
  onOpenFactoryEditor,
}: {
  organizationId: string;
  routeSegment: string;
  workOrders: FactoriesWorkOrder[];
  factory: FactoriesFactory | null;
  state: WorkOrderListState;
  hostedCreditHeaderKicker?: ReactNode;
  nextStepsRestore?: ReactNode;
  intakes: FactoriesFactoryIntake[];
  automationView?: ColumnAutomationView;
  onAutomationViewChange?: (view: ColumnAutomationView) => void;
  colorView: LineBoardColumnColorView;
  onColorViewChange: (view: LineBoardColumnColorView) => void;
  onEditStages?: () => void;
  onOpenFactoryEditor?: () => void;
}) {
  const { data: orgUsers = [] } = useOrganizationUsers(organizationId);
  const searchRef = useWorkOrdersHeaderShortcuts(state);
  const showPullRequestMerge = useExperimentalFeature(organizationId).has(FEATURE_FACTORY_PULL_REQUEST_MERGE);
  const entries = useMemo(() => buildWorkOrderListEntries(workOrders, factory), [factory, workOrders]);
  const sourceOptions = useMemo(() => buildSourceFilterOptions(intakes, entries), [entries, intakes]);
  const assigneeOptions = useMemo(
    () =>
      buildAssigneeFilterOptions(
        entries,
        orgUsers.flatMap((user) => {
          const display = getOrgUserDisplayFromUser(user);
          return display ? [{ id: display.id, name: display.name }] : [];
        }),
      ),
    [entries, orgUsers],
  );
  const visibleFilterCount =
    countWorkOrderFilters(visibleWorkOrderFilters(state.filters, showPullRequestMerge)) - state.filters.lineIds.length;
  const subscription = useWorkspaceSubscription(factory?.onboarding);

  return (
    <>
      <WorkspacePageHeader
        className={factorySectionHeaderClassName}
        data-testid="lines-detail-header"
        title={factory?.name?.trim() || "Workspace"}
        leading={
          factory?.configurationSource?.enabled || subscription || nextStepsRestore || hostedCreditHeaderKicker ? (
            <>
              <FactoryConfigurationNotice factory={factory} organizationId={organizationId} />
              {subscription ? (
                <WorkspaceSubscriptionBadge
                  onboarding={factory?.onboarding}
                  modelsUrl={factorySettingsSectionPath(organizationId, routeSegment, "workspace", "models")}
                />
              ) : null}
              {hostedCreditHeaderKicker}
              {nextStepsRestore}
            </>
          ) : undefined
        }
        actions={
          <>
            <ScopePills
              value={lineBoardWorkOrderScope(state.scope)}
              onChange={state.setScope}
              options={LINE_BOARD_SCOPES}
              testIdPrefix="work-orders-scope"
            />
            <FilterMenu
              state={state}
              sourceOptions={sourceOptions}
              assigneeOptions={assigneeOptions}
              showPullRequestMerge={showPullRequestMerge}
            />
            <SearchField
              inputRef={searchRef}
              open={state.searchOpen}
              value={state.search}
              onOpen={state.openSearch}
              onChange={state.setSearch}
              onClose={state.closeSearch}
            />
            <LineBoardViewMenu
              view={automationView}
              onViewChange={onAutomationViewChange}
              colorView={colorView}
              onColorViewChange={onColorViewChange}
              onEditStages={onEditStages}
            />
            {onOpenFactoryEditor && (
              <Button type="button" size="sm" variant="outline" onClick={onOpenFactoryEditor}>
                <Pencil className="size-3.5" aria-hidden />
                Edit
              </Button>
            )}
          </>
        }
        belowRow={
          visibleFilterCount > 0 ? (
            <FilterChips
              state={state}
              sourceOptions={sourceOptions}
              assigneeOptions={assigneeOptions}
              showPullRequestMerge={showPullRequestMerge}
            />
          ) : undefined
        }
      />
    </>
  );
}

function LineDetail({
  organizationId,
  factoryId,
  factoryKey,
  line,
  apps,
  workOrders,
  cardsPending,
  canCreateWorkOrder,
  canUpdate,
  canManageStages,
  stageEditing,
  automationSettingsOpen,
  onOpenAutomationSettings,
  onExitStageEditing,
  onCreateWorkOrder,
  intakePanel,
  onAddIntake,
  verifyListeners,
  onAddPRFeedback,
  factoryIntakes,
  prFeedbackHandlers,
  appRepository,
  backlogRepository,
  defaultBranch,
  githubIntegrationId,
  vcsProvider,
  showColumnAutomations,
  showAutomationRows,
  colorView,
  columnPaging,
  workOrderCardContext,
  peekOrder,
  onOpenWorkOrder,
  onClosePeek,
  onArchivePeek,
  planningEnabled,
}: {
  organizationId: string;
  factoryId: string;
  factoryKey: string;
  line: FactoriesFactoryLine;
  apps: Array<{ id?: string; name?: string; columnKey?: string; templateId?: string }>;
  workOrders: FactoriesWorkOrder[];
  cardsPending: boolean;
  canCreateWorkOrder: boolean;
  canUpdate: boolean;
  canManageStages: boolean;
  stageEditing: EditMode | null;
  automationSettingsOpen: boolean;
  onOpenAutomationSettings: (automation: ColumnAutomation) => void;
  onExitStageEditing: () => void;
  onCreateWorkOrder: () => void;
  intakePanel?: BacklogIntakePanel;
  onAddIntake?: () => void;
  verifyListeners: LaneListener[];
  onAddPRFeedback?: () => void;
  factoryIntakes: FactoriesFactoryIntake[];
  prFeedbackHandlers: FactoriesFactoryPrFeedbackHandler[];
  appRepository: string;
  backlogRepository: string;
  defaultBranch: string;
  githubIntegrationId: string;
  vcsProvider?: string;
  showColumnAutomations: boolean;
  showAutomationRows: boolean;
  colorView: LineBoardColumnColorView;
  columnPaging: BoardPaging;
  workOrderCardContext: WorkOrderCardContext;
  peekOrder?: FactoriesWorkOrder | null;
  onOpenWorkOrder: (orderId: string, order?: FactoriesWorkOrder) => void;
  onClosePeek: () => void;
  onArchivePeek: () => void;
  planningEnabled: boolean;
}) {
  const steps = line.steps ?? [];
  const fullBoard = useMemo(() => buildLinePhaseBoard(line, workOrders ?? [], apps), [line, workOrders, apps]);
  const verifyOrders = useMemo(
    () => collectLineVerifyOrders(fullBoard, workOrders ?? [], line),
    [fullBoard, workOrders, line],
  );
  const hasVerifyStage = useMemo(() => orderedLineBoardStages(line).some((stage) => stage.key === "verify"), [line]);
  const board = useMemo(
    () => visibleLineStageColumns(fullBoard, verifyOrders, hasVerifyStage),
    [fullBoard, hasVerifyStage, verifyOrders],
  );
  const backlogOrders = useMemo(() => collectLineBacklogOrders(workOrders ?? []), [workOrders]);
  const doneOrders = useMemo(
    () => collectLineDoneOrders(workOrders ?? [], line, fullBoard),
    [workOrders, line, fullBoard],
  );
  const peekOrderId = peekOrder?.id ?? null;
  const backlogAnalysis = useFactoryBacklogAnalysis(organizationId, factoryId);
  const creditFailureLabels = useMemo(
    () => backlogAnalysisCreditLabels(backlogAnalysis.runsByWorkOrder),
    [backlogAnalysis.runsByWorkOrder],
  );
  const customAutomationIds = useMemo(
    () => apps.flatMap((app) => (app.id && app.templateId === CUSTOM_AUTOMATION_TEMPLATE_ID ? [app.id] : [])),
    [apps],
  );
  const customAutomationDetails = useFactoryCustomAutomations(organizationId, factoryId, customAutomationIds);
  const customAutomationModes = useMemo(
    () =>
      new Map<string, CustomAutomationMode>(
        customAutomationDetails.map(({ automationId, automation }) => [
          automationId,
          customAutomationMode(automation.settings?.startMode),
        ]),
      ),
    [customAutomationDetails],
  );
  const customAutomationIcons = useMemo(
    () =>
      new Map<string, string>(
        customAutomationDetails.map(({ automationId, automation }) => [
          automationId,
          automation.settings?.icon?.trim() || DEFAULT_CUSTOM_AUTOMATION_ICON,
        ]),
      ),
    [customAutomationDetails],
  );
  const automationApps = useMemo(
    () =>
      apps.map((app) => ({
        ...app,
        customAutomationMode: app.id ? customAutomationModes.get(app.id) : undefined,
        customAutomationIcon: app.id ? customAutomationIcons.get(app.id) : undefined,
        customAutomationCronExpression: customAutomationDetails.find(({ automationId }) => automationId === app.id)
          ?.automation.settings?.schedule?.cronExpression,
        customAutomationRunsOnTask: customAutomationDetails.find(({ automationId }) => automationId === app.id)
          ?.automation.settings?.runsOnTask,
        customAutomationTriggers: (() => {
          const triggers = customAutomationDetails.find(({ automationId }) => automationId === app.id)?.automation
            .settings?.triggers;
          if (!triggers || triggers.length === 0) {
            return undefined;
          }
          return triggers.flatMap((trigger) =>
            trigger.startMode
              ? [
                  {
                    mode: customAutomationMode(trigger.startMode),
                    cronExpression: trigger.schedule?.cronExpression,
                    runContext: trigger.runContext,
                  },
                ]
              : [],
          );
        })(),
      })),
    [apps, customAutomationDetails, customAutomationIcons, customAutomationModes],
  );
  const manualCustomAutomations = useMemo<ManualCustomAutomation[]>(
    () =>
      customAutomationDetails.flatMap(({ automationId, automation }) =>
        // Required custom-stage work uses the dispatch's saved manual-start setting.
        customAutomationColumn(automation.automation?.columnKey).startsWith("custom-") ||
        customAutomationAllowsManualStart(automation.settings)
          ? [
              {
                id: automationId,
                name: automation.automation?.name?.trim() || "Custom automation",
                icon: automation.settings?.icon?.trim() || DEFAULT_CUSTOM_AUTOMATION_ICON,
                columnKey: customAutomationColumn(automation.automation?.columnKey),
              },
            ]
          : [],
      ),
    [customAutomationDetails],
  );
  const [overlay, setOverlay] = useState<{
    disabledIds: string[];
    removedIds: string[];
  }>({ disabledIds: [], removedIds: [] });

  const automationsFor = useCallback(
    (key: ColumnKey, columnTitle: string) => {
      const base = buildColumnAutomations(key, {
        columnTitle,
        columns: board,
        intakes: factoryIntakes,
        prFeedbackHandlers,
        apps: automationApps,
        workOrders,
        planningEnabled,
        vcsProvider,
      });
      return applyColumnAutomationsOverlay(base, undefined, overlay.disabledIds, overlay.removedIds);
    },
    [automationApps, board, factoryIntakes, overlay, planningEnabled, prFeedbackHandlers, vcsProvider, workOrders],
  );
  const workspaceAutomationKeys = useMemo(
    () =>
      apps.flatMap((app) => {
        const key = app.columnKey === "implement" ? "phase-0" : app.columnKey;
        return isColumnKey(key) ? [key] : [];
      }),
    [apps],
  );

  const addAutomation = useAddColumnAutomation({
    organizationId,
    factoryId,
    factoryKey,
    lineId: line.id,
    appRepository,
    backlogRepository,
    defaultBranch,
    githubIntegrationId,
    vcsProvider,
    automationsFor: (key) => automationsFor(key, columnTitleForKey(key, board)),
  });
  const canAddColumnAutomation = showColumnAutomations && canUpdate;

  const handleRowAction = (automation: ColumnAutomation, action: ColumnAutomationRowAction) => {
    if (action === "settings") {
      onOpenAutomationSettings(automation);
      return;
    }
    if (action === "disable") {
      setOverlay((current) => ({ ...current, disabledIds: [...current.disabledIds, automation.id] }));
      return;
    }
    if (action === "enable") {
      setOverlay((current) => ({
        ...current,
        disabledIds: current.disabledIds.filter((id) => id !== automation.id),
      }));
      return;
    }
    if (action === "remove") {
      setOverlay((current) => ({ ...current, removedIds: [...current.removedIds, automation.id] }));
    }
  };

  const emptyLine = steps.length === 0 && !line.stages?.length && backlogOrders.length === 0 && doneOrders.length === 0;
  return (
    <div className="flex min-h-0 flex-1 flex-col" data-testid="lines-detail">
      {!stageEditing && emptyLine ? (
        <p className="text-[13px] text-muted-foreground">No phases yet. Edit this line to add app-driven phases.</p>
      ) : (
        <PhaseBoard
          key={line.id}
          organizationId={organizationId}
          factoryId={factoryId}
          factoryKey={factoryKey}
          line={line}
          workOrders={workOrders}
          backlogOrders={backlogOrders}
          verifyOrders={verifyOrders}
          doneOrders={doneOrders}
          cardsPending={cardsPending}
          columnPaging={columnPaging}
          columns={board}
          canCreateWorkOrder={canCreateWorkOrder}
          canRename={canUpdate}
          canManageStages={canManageStages}
          stageEditing={stageEditing}
          automationSettingsOpen={automationSettingsOpen || addAutomation.pickerOpen}
          onExitStageEditing={onExitStageEditing}
          onStagesSaved={(created) => {
            if (created && isColumnKey(created.key)) {
              addAutomation.openPicker(created.key, created.name);
            }
          }}
          onCreateWorkOrder={onCreateWorkOrder}
          intakePanel={intakePanel}
          onAddIntake={onAddIntake}
          verifyListeners={verifyListeners}
          onAddPRFeedback={onAddPRFeedback}
          workOrderCardContext={workOrderCardContext}
          onOpenWorkOrder={onOpenWorkOrder}
          analyzingOrderIds={backlogAnalysis.analyzingOrderIds}
          creditFailureLabels={creditFailureLabels}
          showColumnAutomations={showColumnAutomations}
          showAutomationRows={showAutomationRows}
          colorView={colorView}
          automationsFor={automationsFor}
          workspaceAutomationKeys={workspaceAutomationKeys}
          onAutomationRowAction={handleRowAction}
          onAddVerifyAutomation={canAddColumnAutomation ? () => addAutomation.openPicker("verify") : undefined}
          onAddImplementAutomation={canAddColumnAutomation ? () => addAutomation.openPicker("phase-0") : undefined}
          onAddDoneAutomation={canAddColumnAutomation ? () => addAutomation.openPicker("done") : undefined}
          onAddStageAutomation={
            showColumnAutomations && canUpdate
              ? (key, title) => {
                  if (isColumnKey(key)) {
                    addAutomation.openPicker(key, title, stageEditing === "canvas");
                  }
                }
              : undefined
          }
        />
      )}
      <AddColumnAutomationPicker
        open={addAutomation.pickerOpen}
        title={addAutomation.pickerTitle}
        onClose={addAutomation.closePicker}
        onSelect={(entry) => {
          void addAutomation.onSelect(entry);
        }}
        catalog={addAutomation.catalog}
        takenIds={addAutomation.takenIds}
        unavailableReasons={addAutomation.unavailableReasons}
      />
      <CreateFactoryAppDialog
        open={addAutomation.naming}
        isSaving={addAutomation.isPending}
        showDescription={false}
        onClose={addAutomation.closePicker}
        onCreate={async ({ name }) => {
          await addAutomation.createNamed(name);
        }}
      />
      {peekOrderId && peekOrder ? (
        <LineBoardSplitRunPopup
          organizationId={organizationId}
          factoryId={factoryId}
          factoryKey={factoryKey}
          lineId={line.id}
          lineName={line.name}
          lineStages={line.stages}
          peekOrderId={peekOrderId}
          peekOrder={peekOrder}
          canDispatch={workOrderCardContext.canDispatch}
          canUpdate={workOrderCardContext.canAssign}
          isDispatching={workOrderCardContext.dispatchingOrderIds.has(peekOrderId)}
          onDispatch={workOrderCardContext.onDispatch}
          analysisRuns={backlogAnalysis.runsByWorkOrder.get(peekOrderId) ?? []}
          isAnalyzing={backlogAnalysis.analyzingOrderIds.has(peekOrderId)}
          factoryApps={apps}
          manualCustomAutomations={manualCustomAutomations}
          onClose={onClosePeek}
          onArchived={onArchivePeek}
        />
      ) : null}
    </div>
  );
}

function LineBoardSplitRunPopup({
  organizationId,
  factoryId,
  factoryKey,
  lineId,
  lineName,
  lineStages,
  peekOrderId,
  peekOrder,
  canDispatch,
  canUpdate,
  isDispatching,
  onDispatch,
  analysisRuns,
  isAnalyzing,
  factoryApps,
  manualCustomAutomations,
  onClose,
  onArchived,
}: {
  organizationId: string;
  factoryId: string;
  factoryKey: string;
  lineId: string | undefined;
  lineName: string | undefined;
  lineStages: FactoriesFactoryLine["stages"];
  peekOrderId: string;
  peekOrder: FactoriesWorkOrderSummary;
  canDispatch: boolean;
  canUpdate: boolean;
  isDispatching: boolean;
  onDispatch: (
    orderId: string,
    input: { lineName: string; model?: string; thinkingLevel?: string; cursorVariant?: string },
  ) => Promise<void>;
  analysisRuns: BacklogAnalysisRun[];
  isAnalyzing: boolean;
  factoryApps: Array<{ id?: string; name?: string; columnKey?: string; templateId?: string }>;
  manualCustomAutomations: readonly ManualCustomAutomation[];
  onClose: () => void;
  onArchived: () => void;
}) {
  const { data: describedOrder } = useWorkOrder(organizationId, factoryId, peekOrderId);
  const backlogCustomRuns = useBacklogCustomRuns(organizationId, peekOrderId, factoryApps);
  const { data: peekArtifacts = [] } = useWorkOrderArtifacts(organizationId, factoryId, peekOrderId);
  const peekPullRequests = describedOrder?.pullRequests ?? peekOrder.pullRequests ?? [];
  const { data: peekHandlers = [] } = useFactoryPRFeedbackHandlers(organizationId, factoryId);
  const prFeedbackRuns = useWorkOrderPRFeedbackLog(peekPullRequests, peekHandlers);
  const popupOrder = describedOrder ?? peekOrder;
  const closer = useSplitRunFooterCloser(organizationId, factoryId, popupOrder);
  const { resolveUser } = useOrgUserLookup(organizationId);
  const resolvedLineName = lineName?.trim();
  const columnApps = columnAppsFromFactoryApps(factoryApps);
  const columnAppCheckRuns = useColumnAppCheckRuns(describedOrder?.checks, columnApps, peekPullRequests);
  return (
    <>
      {columnAppCheckRuns.queries}
      <WorkOrderSplitRunPopup
        key={peekOrderId}
        organizationId={organizationId}
        factoryId={factoryId}
        factoryKey={factoryKey}
        orderId={peekOrderId}
        orderNumber={popupOrder.number}
        lineId={lineId}
        fixture={splitRunFixtureForWorkOrder(popupOrder, {
          checks: describedOrder?.checks,
          artifacts: peekArtifacts,
          lineId,
          lineName: resolvedLineName,
          lineStages,
          demoArtifacts: false,
          prFeedbackRuns,
          analysisRuns,
          backlogCustomRuns: backlogCustomRuns.runs,
          columnApps,
          isAnalyzing,
          stoppedBy: closer.actor,
          closer,
          resolveUser,
          columnAppRuns: columnAppCheckRuns.lookup,
        })}
        analysisRuns={analysisRuns}
        canDispatch={canDispatch && Boolean(resolvedLineName)}
        canUpdate={canUpdate}
        isDispatching={isDispatching}
        onDispatch={
          resolvedLineName
            ? (model, thinkingLevel, cursorVariant) =>
                onDispatch(peekOrderId, { lineName: resolvedLineName, model, thinkingLevel, cursorVariant })
            : undefined
        }
        onClose={onClose}
        onArchived={onArchived}
        manualCustomAutomations={manualCustomAutomations}
        backlogCustomRunsStatus={backlogCustomRuns}
        fixed
      />
    </>
  );
}

function canvasAppIdsForLine(
  line: FactoriesFactoryLine,
  apps: Array<{ id?: string; name?: string }>,
): Record<SplitRunCanvasKey, string | undefined> {
  const backlog = findBacklogAutomationApp(apps);
  const closure = findClosureAutomationApp(apps);
  const ids: Record<SplitRunCanvasKey, string | undefined> = {
    intake: backlog?.id,
    sentry: appIdNamed(apps, "Sentry"),
    slack: appIdNamed(apps, "Slack"),
    implementation: undefined,
    risk: undefined,
    closure: closure?.id,
  };
  for (const step of line.steps ?? []) {
    const appId = step.app?.app;
    if (!appId) {
      continue;
    }
    const app = apps.find((entry) => entry.id === appId);
    const key = canvasKeyForAutomation({
      id: appId,
      name: app?.name,
    });
    if (key === "implementation" || key === "risk" || key === "closure") {
      ids[key] = appId;
    }
  }
  return ids;
}

function appIdNamed(apps: Array<{ id?: string; name?: string }>, name: string): string | undefined {
  return apps.find((app) => app.id && app.name === name)?.id;
}

export type CanvasExpandHref = (
  key: SplitRunCanvasKey,
  phase?: { appId?: string; runId?: string },
) => string | undefined;

export function canvasExpandHrefForLine(
  organizationId: string,
  factoryKey: string,
  line: FactoriesFactoryLine,
  apps: Array<{ id?: string; name?: string }>,
  order: FactoriesWorkOrder | undefined,
): CanvasExpandHref {
  const appIdByCanvas = canvasAppIdsForLine(line, apps);

  return (key, phase) => {
    const appId = phase?.appId ?? appIdByCanvas[key];
    const runId = phase?.runId ?? executionRunIdForCanvas(order, key, line.id, appId);
    if (!appId || !runId) {
      return undefined;
    }
    return factoryAppRunPath(organizationId, factoryKey, appId, runId, {
      from: "lines",
      lineId: line.id,
      orderNumber: order?.number,
    });
  };
}

function executionRunIdForCanvas(
  order: FactoriesWorkOrder | undefined,
  key: SplitRunCanvasKey,
  lineId: string | undefined,
  appId?: string,
): string | undefined {
  const dispatchExecutions = latestDispatchForLine(order, lineId)?.stepExecutions ?? [];
  const allExecutions = order ? flattenWorkOrderExecutions(order) : [];
  return (
    runIdMatchingApp(dispatchExecutions, appId) ??
    runIdMatchingApp(allExecutions, appId) ??
    runIdMatchingCanvasKey(dispatchExecutions, key) ??
    runIdMatchingCanvasKey(allExecutions, key)
  );
}

function runIdMatchingApp(
  executions: Array<{ run?: { id?: string; appId?: string } }>,
  appId: string | undefined,
): string | undefined {
  if (!appId) {
    return undefined;
  }
  return [...executions].reverse().find((execution) => execution.run?.appId === appId)?.run?.id;
}

function runIdMatchingCanvasKey(
  executions: Array<{ step?: string; run?: { id?: string; appId?: string; appName?: string } }>,
  key: SplitRunCanvasKey,
): string | undefined {
  return [...executions].reverse().find((execution) => {
    const matched = canvasKeyForAutomation({
      id: execution.run?.appId,
      name: execution.run?.appName ?? execution.step,
    });
    return matched === key;
  })?.run?.id;
}

function PhaseBoard({
  organizationId,
  factoryId,
  factoryKey,
  line,
  workOrders,
  backlogOrders,
  verifyOrders,
  doneOrders,
  cardsPending,
  columnPaging,
  columns,
  canCreateWorkOrder,
  canRename,
  canManageStages,
  stageEditing,
  automationSettingsOpen,
  onExitStageEditing,
  onStagesSaved,
  onCreateWorkOrder,
  intakePanel,
  onAddIntake,
  verifyListeners,
  onAddPRFeedback,
  workOrderCardContext,
  onOpenWorkOrder,
  analyzingOrderIds,
  creditFailureLabels,
  showColumnAutomations,
  showAutomationRows,
  colorView,
  automationsFor,
  workspaceAutomationKeys,
  onAutomationRowAction,
  onAddVerifyAutomation,
  onAddImplementAutomation,
  onAddDoneAutomation,
  onAddStageAutomation,
}: {
  organizationId: string;
  factoryId: string;
  factoryKey: string;
  line: FactoriesFactoryLine;
  workOrders: FactoriesWorkOrder[];
  backlogOrders: FactoriesWorkOrder[];
  verifyOrders: FactoriesWorkOrder[];
  doneOrders: FactoriesWorkOrder[];
  cardsPending: boolean;
  columnPaging: BoardPaging;
  columns: LinePhaseColumn[];
  canCreateWorkOrder: boolean;
  canRename: boolean;
  canManageStages: boolean;
  stageEditing: EditMode | null;
  automationSettingsOpen: boolean;
  onExitStageEditing: () => void;
  onStagesSaved: (created: LineBoardStage | undefined) => void;
  onCreateWorkOrder: () => void;
  intakePanel?: BacklogIntakePanel;
  onAddIntake?: () => void;
  verifyListeners: LaneListener[];
  onAddPRFeedback?: () => void;
  workOrderCardContext: WorkOrderCardContext;
  onOpenWorkOrder: (orderId: string, order?: FactoriesWorkOrder) => void;
  analyzingOrderIds: ReadonlySet<string>;
  creditFailureLabels: ReadonlyMap<string, string>;
  showColumnAutomations: boolean;
  showAutomationRows: boolean;
  colorView: LineBoardColumnColorView;
  automationsFor: (key: ColumnKey, columnTitle: string) => ColumnAutomation[];
  workspaceAutomationKeys: ColumnKey[];
  onAutomationRowAction: (automation: ColumnAutomation, action: ColumnAutomationRowAction) => void;
  onAddVerifyAutomation?: () => void;
  onAddImplementAutomation?: () => void;
  onAddDoneAutomation?: () => void;
  onAddStageAutomation?: (key: string, title: string) => void;
}) {
  const [columnColors, setColumnColors] = useState<Record<string, LineBoardColumnColorId | null>>(() =>
    normalizeColumnColors(line.columnColors),
  );
  const columnColorsRef = useRef(columnColors);
  const [backlogSize, setBacklogSize] = useState<number | null>(null);
  const [backlogSettingsOpen, setBacklogSettingsOpen] = useState(false);
  const [showTransitionPaths, setShowTransitionPaths] = useState(true);
  const [showThirdPartyHooks, setShowThirdPartyHooks] = useState(true);
  const [parallelismByStep, setParallelismByStep] = useState<Record<number, number>>({});
  const [stagePreview, setStagePreview] = useState<LineBoardStage[] | null>(null);
  const stagePreviewRef = useRef<LineBoardStage[] | null>(null);
  const stagePreviewBaselineRef = useRef<string | undefined>(undefined);
  const [draggingStageId, setDraggingStageId] = useState<string | null>(null);
  const [draggingCard, setDraggingCard] = useState<ColumnAutomation | null>(null);
  const [cardDropStageId, setCardDropStageId] = useState<string | null>(null);
  const dragTargetId = useRef<string | null>(null);
  const [stageDraft, setStageDraft] = useState<{
    lineId: string | undefined;
    stages: LineBoardStage[];
    moves: Record<string, AutomationMove>;
    baseline: string;
  } | null>(null);
  const [addStageOpen, setAddStageOpen] = useState(false);
  const [reviewOpen, setReviewOpen] = useState(false);
  const [saveStagesOpen, setSaveStagesOpen] = useState(false);
  const [discardStagesOpen, setDiscardStagesOpen] = useState(false);
  const [stageSaveError, setStageSaveError] = useState("");
  const [savingStages, setSavingStages] = useState(false);
  const stageSaveInFlight = useRef(false);
  const stageElements = useRef(new Map<string, HTMLDivElement>());
  const updateLine = useUpdateFactoryLine(organizationId, factoryId);
  const lineId = line.id;
  const scheduleRun = useColumnAutomationRun(organizationId, factoryId, lineId);
  const { canAct } = usePermissions();

  // The line query is the source of truth for persisted colors. Resync when
  // it changes, but skip while a color save is in flight so a stale refetch
  // cannot wipe the optimistic lane color. Do not depend on isPending here:
  // when a save finishes, isPending flips before the factory query refetch
  // lands and would briefly restore the previous color.
  useEffect(() => {
    if (updateLine.isPending) {
      return;
    }
    const next = normalizeColumnColors(line.columnColors);
    if (serializeColumnColors(next) === serializeColumnColors(columnColorsRef.current)) {
      return;
    }
    columnColorsRef.current = next;
    setColumnColors(next);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- isPending must not trigger resync; see comment above
  }, [line.columnColors]);

  const setColumnColor = useCallback(
    async (columnKey: string, colorId: LineBoardColumnColorId | null) => {
      const previousColors = columnColorsRef.current;
      const nextColors = { ...previousColors, [columnKey]: colorId };
      columnColorsRef.current = nextColors;
      setColumnColors(nextColors);

      if (!lineId) {
        return;
      }
      try {
        const updatedLine = await updateLine.mutateAsync({
          lineId,
          columnColors: serializeColumnColors(nextColors),
        });
        const persisted = normalizeColumnColors(updatedLine.columnColors);
        columnColorsRef.current = persisted;
        setColumnColors(persisted);
      } catch (error) {
        columnColorsRef.current = previousColors;
        setColumnColors(previousColors);
        showErrorToast(getApiErrorMessage(error, "Failed to update column color"));
      }
    },
    [lineId, updateLine],
  );

  const phaseNames = useMemo(() => new Map(columns.map((column) => [column.stepIndex, column.stepName])), [columns]);
  const orderedStages = useMemo(() => orderedLineBoardStages(line, phaseNames), [line, phaseNames]);
  const verifyOrderIds = useMemo(() => {
    if (!orderedStages.some((stage) => stage.key === "verify")) {
      return new Set<string>();
    }
    return new Set(verifyOrders.flatMap((order) => (order.id ? [order.id] : [])));
  }, [orderedStages, verifyOrders]);
  const stageNamesVersion = useMemo(
    () => JSON.stringify(orderedStages.map((stage) => [stage.id, stage.name])),
    [orderedStages],
  );
  const [columnTitleOverrides, setColumnTitleOverrides] = useState<{
    stageNamesVersion: string;
    titles: Record<string, string>;
  }>(() => ({ stageNamesVersion, titles: {} }));
  const columnTitles = columnTitleOverrides.stageNamesVersion === stageNamesVersion ? columnTitleOverrides.titles : {};
  const setColumnTitle = useCallback(
    (columnKey: string, title: string) => {
      setColumnTitleOverrides((current) => ({
        stageNamesVersion,
        titles: {
          ...(current.stageNamesVersion === stageNamesVersion ? current.titles : {}),
          [columnKey]: title,
        },
      }));
    },
    [stageNamesVersion],
  );
  const phaseByStep = useMemo(() => new Map(columns.map((column) => [column.stepIndex, column])), [columns]);
  const prTarget = useFactoryPullRequestTarget(lineId);
  const editingStages = canManageStages && stageEditing !== null;
  const canvasEditing = editingStages && stageEditing === "canvas";
  const stageDeletionRestriction = (stage: LineBoardStage) =>
    canvasEditing && prTarget && (stage.stepIndex !== undefined || stage.key === "verify")
      ? "Pull requests can only delete custom stages."
      : undefined;
  const savedStagesVersion = JSON.stringify(stagesForSave(orderedStages));
  const currentStageDraft = stageDraft?.lineId === lineId ? stageDraft : null;
  const hasNewerStages = Boolean(
    editingStages && currentStageDraft && currentStageDraft.baseline !== savedStagesVersion,
  );
  const stageConflictMessage = "These stages changed. Your draft is kept. Reopen stage editing before saving.";
  const draftStages = editingStages
    ? stageDraft?.lineId === lineId
      ? (stageDraft?.stages ?? orderedStages)
      : orderedStages
    : null;
  const baseStages = draftStages ?? orderedStages;
  const stageChanges = useMemo(
    () => (draftStages ? lineStageChanges(orderedStages, draftStages) : null),
    [draftStages, orderedStages],
  );
  const moves = editingStages && stageDraft?.lineId === lineId ? (stageDraft?.moves ?? {}) : {};
  const pendingMoves = Object.values(moves);
  const stagesChanged = pendingMoves.length > 0 || (stageChanges ? hasLineStageChanges(stageChanges) : false);
  const stageSaveBusy = savingStages || updateLine.isPending;
  const canRenameCustomStages = canManageStages && !stageSaveBusy;
  const setDraftStages = (stages: LineBoardStage[], baseline = currentStageDraft?.baseline ?? savedStagesVersion) =>
    setStageDraft({
      lineId,
      stages,
      baseline,
      moves: Object.fromEntries(
        Object.entries(moves).filter(([, move]) => stages.some((stage) => stage.key === move.destinationKey)),
      ),
    });
  const renameStage = async (stage: LineBoardStage, name: string) => {
    if (!canManageStages || !lineId || stageSaveInFlight.current || updateLine.isPending) return;
    if (name === stage.name || lineStageNameError(name, baseStages, stage.id)) return;
    const stages = baseStages.map((entry) => (entry.id === stage.id ? { ...entry, name } : entry));
    if (editingStages) {
      setDraftStages(stages);
      return;
    }
    stageSaveInFlight.current = true;
    setSavingStages(true);
    try {
      await updateLine.mutateAsync({ lineId, stageConfiguration: { stages } });
    } catch (error) {
      showErrorToast(`${getApiErrorMessage(error, "SuperPlane could not rename the stage.")} Try again.`);
    } finally {
      stageSaveInFlight.current = false;
      setSavingStages(false);
    }
  };
  const endCardDrag = () => {
    setDraggingCard(null);
    setCardDropStageId(null);
  };
  const exitStageEditing = () => {
    setStageDraft(null);
    endCardDrag();
    setDiscardStagesOpen(false);
    setSaveStagesOpen(false);
    setStageSaveError("");
    onExitStageEditing();
  };
  const saveStages = async () => {
    if (!canRename) return;
    if (!lineId || !draftStages || stageSaveInFlight.current || updateLine.isPending) return;
    if (hasNewerStages) {
      setStageSaveError(stageConflictMessage);
      return;
    }
    stageSaveInFlight.current = true;
    setSavingStages(true);
    setStageSaveError("");
    try {
      const updated = await updateLine.mutateAsync({
        lineId,
        stageConfiguration: {
          stages: stagesForSave(draftStages),
          ...(pendingMoves.length > 0 && { automationMoves: pendingMoves }),
        },
      });
      const savedIds = new Set(orderedStages.map((stage) => stage.id));
      const created = orderedLineBoardStages(updated).find(
        (stage) => stage.key.startsWith("custom-") && !savedIds.has(stage.id),
      );
      exitStageEditing();
      onStagesSaved(pendingMoves.length ? undefined : created);
    } catch (error) {
      setStageSaveError(getApiErrorMessage(error, "SuperPlane could not save the stages."));
    } finally {
      stageSaveInFlight.current = false;
      setSavingStages(false);
    }
  };
  const requestDeleteStage = (stage: LineBoardStage) => {
    if (!draftStages || stageDeletionRestriction(stage)) return;
    setDraftStages(removeLineBoardStage(draftStages, stage.id));
  };
  const requestDiscardStages = () => {
    if (stagesChanged) {
      setDiscardStagesOpen(true);
      return;
    }
    exitStageEditing();
  };
  const stageDialogOpen =
    reviewOpen || addStageOpen || saveStagesOpen || discardStagesOpen || savingStages || automationSettingsOpen;
  useDismissOnEscape(editingStages && !stageDialogOpen ? requestDiscardStages : undefined);
  const displayedStageOrder = stagePreview ?? baseStages;
  const visibleStages = useMemo(
    () => displayedStageOrder.filter((stage) => stage.stepIndex === undefined || phaseByStep.has(stage.stepIndex)),
    [displayedStageOrder, phaseByStep],
  );
  const reorderStagePreview = (stageId: string, targetId: string) => {
    if (targetId === stageId) {
      dragTargetId.current = null;
      return;
    }
    if (dragTargetId.current === targetId) return;

    const current = stagePreviewRef.current ?? baseStages;
    const next = reorderLineBoardStages(current, stageId, targetId);
    if (next === current) return;

    dragTargetId.current = targetId;
    const position = (element: HTMLDivElement) => (canvasEditing ? element.offsetTop : element.offsetLeft);
    const before = new Map([...stageElements.current].map(([id, element]) => [id, position(element)]));
    stagePreviewRef.current = next;
    flushSync(() => setStagePreview(next));
    for (const [id, element] of stageElements.current) {
      const delta = (before.get(id) ?? position(element)) - position(element);
      if (delta !== 0) {
        const axis = canvasEditing ? "Y" : "X";
        element.animate?.([{ transform: `translate${axis}(${delta}px)` }, { transform: "none" }], {
          duration: 180,
          easing: "ease-out",
        });
      }
    }
  };
  const startStageDrag = (event: DragEvent<HTMLButtonElement>, stage: LineBoardStage) => {
    event.dataTransfer.effectAllowed = "move";
    event.dataTransfer.setData("text/plain", stage.id);
    dragTargetId.current = null;
    stagePreviewRef.current = baseStages;
    stagePreviewBaselineRef.current = currentStageDraft?.baseline ?? savedStagesVersion;
    setStagePreview(baseStages);
    setDraggingStageId(stage.id);
  };
  const finishStageDrag = () => {
    const next = stagePreviewRef.current;
    const baseline = stagePreviewBaselineRef.current;
    stagePreviewRef.current = null;
    stagePreviewBaselineRef.current = undefined;
    dragTargetId.current = null;
    setStagePreview(null);
    setDraggingStageId(null);
    if (next && next !== baseStages) {
      setDraftStages(next, baseline);
    }
  };
  const moveStageWithKeyboard = (event: KeyboardEvent<HTMLButtonElement>, stage: LineBoardStage) => {
    const direction = stageMoveDirection(event.key, canvasEditing);
    if (!direction) return;
    const stageIndex = visibleStages.findIndex((entry) => entry.id === stage.id);
    const targetIndex = stageIndex + direction;
    const target = visibleStages[targetIndex];
    if (!target || target.kind === "STAGE_KIND_BACKLOG" || target.kind === "STAGE_KIND_DONE") return;
    event.preventDefault();
    const next = reorderLineBoardStages(baseStages, stage.id, target.id);
    if (next !== baseStages) setDraftStages(next);
  };
  const stageName = (key: string, fallback: string) =>
    columnTitles[key] ?? orderedStages.find((stage) => stage.key === key)?.name ?? fallback;
  const backlogTitle = stageName("backlog", "Backlog");
  const verifyTitle = stageName("verify", "Verify");
  const doneTitle = stageName("done", "Done");
  const rowsByStage = new Map<string, ColumnAutomation[]>();
  const savedSource = new Map<string, string>();
  // Workspace cards can move to a line that does not contain their execution stage.
  const automationOriginKeys = new Set([
    ...orderedStages.map((stage) => stage.key),
    "backlog",
    "verify",
    "done",
    ...workspaceAutomationKeys,
  ]);
  for (const originKey of automationOriginKeys) {
    if (!showColumnAutomations || !isColumnKey(originKey)) continue;
    for (const card of automationsFor(originKey, stageName(originKey, columnTitleForKey(originKey, columns)))) {
      const source = moves[card.id]?.sourceKey ?? savedCardStage(card, originKey, orderedStages);
      savedSource.set(card.id, source);
      const key = moves[card.id]?.destinationKey ?? (baseStages.some((s) => s.key === source) ? source : originKey);
      const rows = rowsByStage.get(key) ?? [];
      rows.push(card);
      rowsByStage.set(key, rows);
    }
  }
  const rowsFor = (key: string) => (showColumnAutomations ? (rowsByStage.get(key) ?? []) : undefined);
  const canDropCard = (card: ColumnAutomation, stage: LineBoardStage) => {
    const source = savedSource.get(card.id);
    return (
      draftStages !== null &&
      source !== undefined &&
      supportsCard(stage, card) &&
      !rowsByStage.get(stage.key)?.some((entry) => entry.id === card.id) &&
      cardMove(card, source, stage.key) !== undefined
    );
  };
  const moveCard = (card: ColumnAutomation, stage: LineBoardStage) => {
    const source = savedSource.get(card.id);
    if (!draftStages || !source || !supportsCard(stage, card)) return;
    const move = cardMove(card, source, stage.key);
    if (!move) return;
    const next = { ...moves };
    if (source === stage.key) delete next[card.id];
    else next[card.id] = move;
    setStageDraft({
      lineId,
      stages: draftStages,
      moves: next,
      baseline: currentStageDraft?.baseline ?? savedStagesVersion,
    });
  };
  const moveCardAndFocus = (card: ColumnAutomation, target: LineBoardStage) => {
    if (!canDropCard(card, target)) return;
    flushSync(() => moveCard(card, target));
    stageElements.current
      .get(target.id)
      ?.querySelector<HTMLButtonElement>(`[data-automation-handle="${CSS.escape(card.id)}"]`)
      ?.focus();
  };
  const moveCardWithKeyboard = (card: ColumnAutomation, direction: number) => {
    const current = visibleStages.findIndex((stage) =>
      rowsByStage.get(stage.key)?.some((entry) => entry.id === card.id),
    );
    if (current < 0) return;
    const target = visibleStages
      .filter((stage, index) => (index - current) * direction > 0 && canDropCard(card, stage))
      .at(direction > 0 ? 0 : -1);
    if (target) moveCardAndFocus(card, target);
  };
  const backlogAutomations = rowsFor("backlog");
  const verifyAutomations = rowsFor("verify");
  const doneAutomations = rowsFor("done");
  const automationRowCount = (automations?: ColumnAutomation[]) =>
    showAutomationRows || (editingStages && showColumnAutomations) ? Math.max(1, automations?.length ?? 0) : undefined;
  const automationPreferenceKey = (columnKey: ColumnKey) =>
    JSON.stringify([organizationId, factoryId, lineId, columnKey]);

  const saveParallelism = useCallback(
    async (stepIndex: number, value: number) => {
      setParallelismByStep((current) => ({ ...current, [stepIndex]: value }));
      if (!line.id) {
        return;
      }
      try {
        await updateLine.mutateAsync({
          lineId: line.id,
          steps: replaceLineStepParallelism(line.steps, stepIndex, value),
        });
      } catch (error) {
        setParallelismByStep((current) => {
          const next = { ...current };
          delete next[stepIndex];
          return next;
        });
        showErrorToast(getApiErrorMessage(error, "Failed to update parallelism"));
      }
    },
    [line.id, line.steps, updateLine],
  );

  const renderStage = (stage: LineBoardStage) => {
    if (stage.kind === "STAGE_KIND_BACKLOG") {
      return (
        <BacklogColumn
          organizationId={organizationId}
          factoryId={factoryId}
          factoryKey={factoryKey}
          lineId={lineId}
          orders={backlogOrders}
          title={backlogTitle}
          size={backlogSize}
          settingsOpen={backlogSettingsOpen}
          onOpenSettings={() => setBacklogSettingsOpen(true)}
          onCloseSettings={() => setBacklogSettingsOpen(false)}
          onSaveSettings={({ name, size }) => {
            setColumnTitle("backlog", name);
            setBacklogSize(size);
            setBacklogSettingsOpen(false);
          }}
          colorId={columnColors.backlog ?? null}
          colorView={colorView}
          onColorChange={(colorId) => void setColumnColor("backlog", colorId)}
          canCreateWorkOrder={canCreateWorkOrder}
          canRename={canRename}
          onRename={(title) => setColumnTitle("backlog", title)}
          onCreateWorkOrder={onCreateWorkOrder}
          workOrderCardContext={workOrderCardContext}
          onOpenWorkOrder={onOpenWorkOrder}
          analyzingOrderIds={analyzingOrderIds}
          creditFailureLabels={creditFailureLabels}
          intakePanel={intakePanel}
          onAddIntake={onAddIntake}
          onAddAutomation={onAddStageAutomation ? () => onAddStageAutomation("backlog", backlogTitle) : undefined}
          automations={backlogAutomations}
          automationRowCount={automationRowCount(backlogAutomations)}
          onAutomationRowAction={onAutomationRowAction}
          paging={columnPaging.backlog}
          cardsPending={cardsPending}
        />
      );
    }

    if (stage.kind === "STAGE_KIND_PHASE" && stage.stepIndex !== undefined) {
      const column = phaseByStep.get(stage.stepIndex);
      if (!column) {
        return null;
      }
      const columnKey = stage.key as ColumnKey;
      const automations = rowsFor(stage.key);
      return (
        <PhaseColumn
          organizationId={organizationId}
          factoryKey={factoryKey}
          lineId={lineId}
          column={column}
          stageKey={stage.key}
          title={stageName(stage.key, column.stepName)}
          parallelism={parallelismByStep[column.stepIndex] ?? column.maxParallelism}
          onSaveParallelism={(value) => void saveParallelism(column.stepIndex, value)}
          colorId={columnColors[stage.key] ?? null}
          colorView={colorView}
          onColorChange={(colorId) => void setColumnColor(stage.key, colorId)}
          canRename={canRename}
          onRename={(title) => setColumnTitle(stage.key, title)}
          workOrderCardContext={workOrderCardContext}
          onOpenWorkOrder={onOpenWorkOrder}
          automations={automations}
          automationRowCount={automationRowCount(automations)}
          automationPreferenceKey={automationPreferenceKey(columnKey)}
          onAutomationRowAction={onAutomationRowAction}
          onAddAutomation={column.stepIndex === 0 ? onAddImplementAutomation : undefined}
          onDeleteStage={editingStages ? () => requestDeleteStage(stage) : undefined}
          paging={columnPaging.open}
          cardsPending={cardsPending}
        />
      );
    }

    if (isDraftLineBoardStage(stage)) {
      return (
        <WorkOrderBoardLane
          title={stage.name}
          canRename={canRenameCustomStages}
          renameBusy={stageSaveBusy}
          onRename={(name) => void renameStage(stage, name)}
          validateName={(name) => lineStageNameError(name, baseStages, stage.id)}
          titleTestId={`lines-column-title-${stage.key}`}
          count={0}
          emptyDescription="New stage. It is created when you save."
          subheader={columnAutomationRowsSubheader({
            title: stage.name,
            automations: rowsFor(stage.key),
            rowCount: automationRowCount(rowsFor(stage.key)),
            onRowAction: onAutomationRowAction,
            testId: `lines-draft-${stage.key}-rows`,
          })}
          className="border-dashed border-muted-foreground/40"
          testId={`lines-draft-stage-${stage.key}`}
        />
      );
    }

    if (stage.kind === "STAGE_KIND_PHASE" && stage.stepIndex === undefined && stage.key !== "verify") {
      const columnKey = isColumnKey(stage.key) ? stage.key : undefined;
      const automations = rowsFor(stage.key);
      return (
        <CustomStageColumn
          stage={stage}
          canRename={canRenameCustomStages}
          renameBusy={stageSaveBusy}
          onRename={(name) => void renameStage(stage, name)}
          validateName={(name) => lineStageNameError(name, baseStages, stage.id)}
          runs={
            lineId
              ? collectCustomStageRuns(lineId, stage.key, workOrders).filter(
                  (run) => !verifyOrderIds.has(run.workOrderId),
                )
              : []
          }
          cardsPending={cardsPending}
          paging={columnPaging.open}
          workOrderCardContext={workOrderCardContext}
          onOpenWorkOrder={onOpenWorkOrder}
          colorId={columnColors[stage.key] ?? null}
          colorView={colorView}
          onColorChange={(colorId) => void setColumnColor(stage.key, colorId)}
          onDeleteStage={editingStages ? () => requestDeleteStage(stage) : undefined}
          automations={automations}
          automationRowCount={automationRowCount(automations)}
          automationPreferenceKey={automationPreferenceKey(columnKey ?? `custom-${stage.id}`)}
          onAutomationRowAction={onAutomationRowAction}
          onAddAutomation={onAddStageAutomation ? () => onAddStageAutomation(stage.key, stage.name) : undefined}
        />
      );
    }

    if (stage.key === "verify") {
      return (
        <VerifyColumn
          importPicker={
            lineId ? (
              <PullRequestImportPicker
                organizationId={organizationId}
                factoryId={factoryId}
                lineId={lineId}
                onOpenTask={onOpenWorkOrder}
              />
            ) : undefined
          }
          orders={verifyOrders}
          title={verifyTitle}
          scrollPersistenceKey={lineId ? factoryBoardLaneScrollKey(factoryKey, lineId, "verify") : undefined}
          listeners={verifyListeners}
          onAdd={onAddPRFeedback}
          colorId={columnColors.verify ?? null}
          colorView={colorView}
          onColorChange={(colorId) => void setColumnColor("verify", colorId)}
          canRename={canRename}
          onRename={(title) => setColumnTitle("verify", title)}
          workOrderCardContext={workOrderCardContext}
          onOpenWorkOrder={onOpenWorkOrder}
          automations={verifyAutomations}
          automationRowCount={automationRowCount(verifyAutomations)}
          automationPreferenceKey={automationPreferenceKey("verify")}
          onAutomationRowAction={onAutomationRowAction}
          onAddAutomation={onAddVerifyAutomation}
          onDeleteStage={editingStages ? () => requestDeleteStage(stage) : undefined}
          paging={columnPaging.open}
          cardsPending={cardsPending}
        />
      );
    }

    if (stage.kind !== "STAGE_KIND_DONE") {
      return null;
    }
    return (
      <DoneColumn
        orders={doneOrders}
        title={doneTitle}
        scrollPersistenceKey={lineId ? factoryBoardLaneScrollKey(factoryKey, lineId, "done") : undefined}
        colorId={columnColors.done ?? null}
        colorView={colorView}
        onColorChange={(colorId) => void setColumnColor("done", colorId)}
        canRename={canRename}
        onRename={(title) => setColumnTitle("done", title)}
        workOrderCardContext={workOrderCardContext}
        onOpenWorkOrder={onOpenWorkOrder}
        automations={doneAutomations}
        automationRowCount={automationRowCount(doneAutomations)}
        automationPreferenceKey={automationPreferenceKey("done")}
        onAutomationRowAction={onAutomationRowAction}
        onAddAutomation={onAddDoneAutomation}
        paging={columnPaging.done}
        cardsPending={cardsPending}
      />
    );
  };

  // Moving a card changes its display stage. PR closure still closes the task in Done.
  const canvasCards = canvasEditing ? Array.from(rowsByStage.values()).flat() : [];
  const hasExternalEvents = showThirdPartyHooks && canvasCards.some((card) => card.externalEvents?.length);
  const closure = canvasCards.find((card) => card.kind === "pr-closure" && card.health === "healthy");
  const finalStage = visibleStages.find((stage) => stage.kind === "STAGE_KIND_DONE");
  const closureRoute =
    showTransitionPaths && closure && finalStage
      ? {
          name: closure.name,
          destination: finalStage.name,
          onEdit: () => onAutomationRowAction(closure, "settings"),
        }
      : undefined;
  const stageCards = visibleStages.map((stage, index) => {
    const acceptsCardDrop = draggingCard !== null && canDropCard(draggingCard, stage);
    const activeCardDrop = acceptsCardDrop && cardDropStageId === stage.id;
    const setAutoAdvance = (autoAdvance: boolean) =>
      setDraftStages(baseStages.map((entry) => (entry.id === stage.id ? { ...entry, autoAdvance } : entry)));
    const editStrip = draftStages ? (
      <LineStageEditStrip
        stage={stage}
        compact={canvasEditing}
        onDragStart={(event) => startStageDrag(event, stage)}
        onDragEnd={finishStageDrag}
        onKeyDown={(event) => moveStageWithKeyboard(event, stage)}
        onDelete={() => requestDeleteStage(stage)}
        deleteDisabledReason={stageDeletionRestriction(stage)}
        onAutoAdvanceChange={setAutoAdvance}
      />
    ) : null;
    return (
      <div
        key={stage.id}
        ref={(element) => {
          if (element) stageElements.current.set(stage.id, element);
          else stageElements.current.delete(stage.id);
        }}
        data-testid={`lines-stage-shell-${stage.key}`}
        data-automation-drop-stage={canvasEditing ? stage.id : undefined}
        className={cn(
          "relative",
          canvasEditing
            ? "nopan pointer-events-auto w-96 rounded-[10px]"
            : ["flex h-full min-h-0 flex-col self-stretch [&>section]:flex-1", workOrderKanbanLaneSizeClassName],
          draggingStageId === stage.id && "z-10 opacity-60",
          "transition-shadow motion-reduce:transition-none",
          acceptsCardDrop && "ring-1 ring-primary/30",
          activeCardDrop && "ring-2 ring-primary ring-offset-2 ring-offset-background",
        )}
        onDragEnter={() => {
          if (draggingStageId) reorderStagePreview(draggingStageId, stage.id);
        }}
        onDragOver={(event) => {
          if (draggingStageId || acceptsCardDrop) event.preventDefault();
          if (!acceptsCardDrop) return;
          if (event.dataTransfer) event.dataTransfer.dropEffect = "move";
          if (!activeCardDrop) setCardDropStageId(stage.id);
        }}
        onDragLeave={(event) => {
          if (!activeCardDrop) return;
          if (event.relatedTarget instanceof Node && event.currentTarget.contains(event.relatedTarget)) return;
          setCardDropStageId((current) => (current === stage.id ? null : current));
        }}
        onDrop={(event) => {
          if (!draggingCard) return;
          event.preventDefault();
          if (acceptsCardDrop) moveCard(draggingCard, stage);
          endCardDrag();
        }}
      >
        {canvasEditing && activeCardDrop && (
          <div
            aria-hidden
            className="pointer-events-none absolute inset-0 z-10 rounded-[10px] bg-primary/10 ring-2 ring-primary ring-inset"
          />
        )}
        {canvasEditing ? (
          <FactoryStageCard
            index={index}
            showTransitionPaths={showTransitionPaths}
            showClosurePath={Boolean(closureRoute)}
            onAutoAdvanceChange={setAutoAdvance}
            stage={stage}
            stages={baseStages}
            automations={rowsByStage.get(stage.key) ?? []}
            onAddAutomation={
              onAddStageAutomation && !isDraftLineBoardStage(stage)
                ? () => onAddStageAutomation(stage.key, stage.name)
                : undefined
            }
            onRowAction={onAutomationRowAction}
            onRename={(name) => void renameStage(stage, name)}
          >
            {editStrip}
          </FactoryStageCard>
        ) : (
          <>
            {editStrip}
            {stage.stepIndex !== undefined ? (
              <span
                className={cn("absolute left-full z-[1] h-px w-3 bg-border", draftStages ? "top-[69px]" : "top-[21px]")}
                aria-hidden
              />
            ) : null}
            {(stage.kind === "STAGE_KIND_PHASE" && stage.stepIndex === undefined) ||
            stage.kind === "STAGE_KIND_DONE" ? (
              <span
                className={cn(
                  "absolute left-0 z-[1] h-px w-3 -translate-x-full bg-border",
                  draftStages ? "top-[69px]" : "top-[21px]",
                )}
                aria-hidden
              />
            ) : null}
            {renderStage(stage)}
          </>
        )}
      </div>
    );
  });

  return (
    <>
      {draftStages ? (
        <>
          <LineStageEditToolbar
            canvasEditing={canvasEditing}
            canMoveCards={showColumnAutomations}
            hasChanges={stagesChanged}
            saving={savingStages}
            saveControl={
              canvasEditing && prTarget ? (
                <FactorySavePopover
                  target={prTarget}
                  stageConfiguration={{ stages: stagesForSave(draftStages), automationMoves: pendingMoves }}
                  conflict={hasNewerStages}
                  onOpenChange={setReviewOpen}
                  onComplete={exitStageEditing}
                  onApply={() => {
                    setStageSaveError("");
                    setSaveStagesOpen(true);
                  }}
                />
              ) : undefined
            }
            onAddStage={() => setAddStageOpen(true)}
            onDiscard={requestDiscardStages}
            onSave={() => {
              setStageSaveError("");
              setSaveStagesOpen(true);
            }}
          />
          {hasNewerStages && !saveStagesOpen ? (
            <p role="alert" className="mb-3 text-sm text-destructive">
              {stageConflictMessage}
            </p>
          ) : null}
          <AddLineStageDialog
            stages={draftStages}
            open={addStageOpen}
            onClose={() => setAddStageOpen(false)}
            onAdd={(name) => {
              setDraftStages(insertStageBeforeDone(draftStages, name));
              setAddStageOpen(false);
            }}
          />
          <SaveLineStagesDialog
            moves={pendingMoves}
            changes={saveStagesOpen ? stageChanges : null}
            saving={savingStages}
            error={hasNewerStages ? stageConflictMessage : stageSaveError}
            onCancel={() => setSaveStagesOpen(false)}
            onConfirm={() => void saveStages()}
          />
          <DiscardLineStagesDialog
            open={discardStagesOpen}
            onKeepEditing={() => setDiscardStagesOpen(false)}
            onDiscard={exitStageEditing}
          />
        </>
      ) : null}
      <StageRunsProvider
        key={`${factoryId}:${lineId}`}
        organizationId={organizationId}
        factoryId={factoryId}
        factoryKey={factoryKey}
        lineId={lineId}
        stages={visibleStages}
        onOpenWorkOrder={onOpenWorkOrder}
      >
        <AutomationRowContext.Provider
          value={{
            ...scheduleRun,
            canvasEditing,
            showThirdPartyHooks,
            onRun: !canvasEditing && canAct("work_orders", "update") ? scheduleRun.onRun : undefined,
            move:
              editingStages && showColumnAutomations
                ? {
                    activeCardId: draggingCard?.id,
                    targetStageName: visibleStages.find((stage) => stage.id === cardDropStageId)?.name,
                    start: setDraggingCard,
                    end: endCardDrag,
                    hover: setCardDropStageId,
                    keyboard: moveCardWithKeyboard,
                    destinations: (card) => visibleStages.filter((stage) => canDropCard(card, stage)),
                    toStage: moveCardAndFocus,
                  }
                : undefined,
          }}
        >
          {canvasEditing ? (
            <FactoryEditorCanvas
              stageCount={visibleStages.length}
              closure={closureRoute}
              hasExternalEvents={hasExternalEvents}
              showTransitionPaths={showTransitionPaths}
              onShowTransitionPathsChange={setShowTransitionPaths}
              showThirdPartyHooks={showThirdPartyHooks}
              onShowThirdPartyHooksChange={setShowThirdPartyHooks}
            >
              {stageCards}
            </FactoryEditorCanvas>
          ) : (
            <WorkOrderKanbanBoard testId="lines-phase-board" surface="stages">
              {stageCards}
            </WorkOrderKanbanBoard>
          )}
        </AutomationRowContext.Provider>
      </StageRunsProvider>
    </>
  );
}

function CustomStageColumn({
  stage,
  canRename,
  renameBusy,
  onRename,
  validateName,
  runs,
  cardsPending,
  paging,
  workOrderCardContext,
  onOpenWorkOrder,
  colorId,
  colorView,
  onColorChange,
  onDeleteStage,
  automations,
  automationRowCount,
  automationPreferenceKey,
  onAutomationRowAction,
  onAddAutomation,
}: {
  stage: LineBoardStage;
  canRename: boolean;
  renameBusy: boolean;
  onRename: (name: string) => void;
  validateName: (name: string) => string;
  runs: LinePhaseRunCard[];
  cardsPending: boolean;
  paging: BoardColumnPaging;
  workOrderCardContext: WorkOrderCardContext;
  onOpenWorkOrder: (orderId: string, order?: FactoriesWorkOrder) => void;
  colorId: LineBoardColumnColorId | null;
  colorView: LineBoardColumnColorView;
  onColorChange: (colorId: LineBoardColumnColorId | null) => void;
  onDeleteStage?: () => void;
  automations?: ColumnAutomation[];
  automationRowCount?: number;
  automationPreferenceKey: string;
  onAutomationRowAction?: (automation: ColumnAutomation, action: ColumnAutomationRowAction) => void;
  onAddAutomation?: () => void;
}) {
  const lane = lineBoardColumnLaneProps(colorId, colorView, { mutedFallback: true });
  const disclosure = useColumnAutomationCollapsePreference(automationPreferenceKey, automations?.length ?? 0);
  const canLoadMore = paging.hasMore || paging.canRetryFromStart;
  return (
    <WorkOrderBoardLane
      title={stage.name}
      canRename={canRename}
      renameBusy={renameBusy}
      onRename={onRename}
      validateName={validateName}
      titleTestId={`lines-column-title-${stage.key}`}
      count={runs.length}
      emptyDescription="No tasks in this stage."
      keepChildrenWhenEmpty={cardsPending || canLoadMore}
      surfaceClassName={lane.surfaceClassName}
      className={lane.className}
      testId={`lines-custom-stage-${stage.key}`}
      actions={
        <div className="flex shrink-0 items-center gap-0.5">
          {automationRowCount ? null : (
            <ColumnAutomationsHeaderSlot
              title={stage.name}
              automations={automations}
              onRowAction={onAutomationRowAction}
              testId={`lines-custom-stage-${stage.key}-automations`}
            />
          )}
          <ColumnLaneMenu
            title={stage.name}
            testId={`lines-custom-stage-menu-${stage.key}`}
            colorId={colorId}
            onColorChange={onColorChange}
            onAddAutomation={onAddAutomation}
            onDeleteStage={onDeleteStage}
          />
        </div>
      }
      subheaderOwnSpacing
      subheader={columnAutomationRowsSubheader({
        stageKey: stage.key,
        disclosure,
        title: stage.name,
        automations,
        rowCount: automationRowCount,
        onRowAction: onAutomationRowAction,
        onAdd: onAddAutomation,
        testId: `lines-custom-stage-${stage.key}-automation-rows`,
      })}
    >
      <LineBoardColumnCardList
        pending={cardsPending}
        className={workOrderKanbanLaneScrollClassName}
        onRetryFromStart={canLoadMore && !paging.isLoading ? paging.onLoadMore : undefined}
      >
        {runs.map((run) => (
          <li key={run.executionId}>
            <PhaseRunCard run={run} workOrderCardContext={workOrderCardContext} onOpenWorkOrder={onOpenWorkOrder} />
          </li>
        ))}
      </LineBoardColumnCardList>
    </WorkOrderBoardLane>
  );
}

function VerifyColumn({
  importPicker,
  orders,
  title,
  listeners,
  onAdd,
  colorId,
  colorView,
  onColorChange,
  canRename,
  onRename,
  workOrderCardContext,
  onOpenWorkOrder,
  automations,
  automationRowCount,
  automationPreferenceKey,
  onAutomationRowAction,
  onAddAutomation,
  onDeleteStage,
  paging,
  cardsPending,
  scrollPersistenceKey,
}: {
  importPicker?: ReactNode;
  orders: FactoriesWorkOrder[];
  title: string;
  listeners: LaneListener[];
  onAdd?: () => void;
  colorId: LineBoardColumnColorId | null;
  colorView: LineBoardColumnColorView;
  onColorChange: (colorId: LineBoardColumnColorId | null) => void;
  canRename: boolean;
  onRename: (title: string) => void;
  workOrderCardContext: WorkOrderCardContext;
  onOpenWorkOrder: (orderId: string, order?: FactoriesWorkOrder) => void;
  automations?: ColumnAutomation[];
  automationRowCount?: number;
  automationPreferenceKey: string;
  onAutomationRowAction?: (automation: ColumnAutomation, action: ColumnAutomationRowAction) => void;
  onAddAutomation?: () => void;
  onDeleteStage?: () => void;
  paging: BoardColumnPaging;
  cardsPending: boolean;
  scrollPersistenceKey?: string;
}) {
  const lane = lineBoardColumnLaneProps(colorId, colorView, { mutedFallback: true });
  const disclosure = useColumnAutomationCollapsePreference(automationPreferenceKey, automations?.length ?? 0);
  const { scrollRef, handleScroll } = useFactoryBoardLaneScroll(scrollPersistenceKey, !cardsPending);
  const loadMoreIfNeeded = useAutoLoadMoreOnScroll({
    hasMore: paging.hasMore,
    isLoading: paging.isLoading,
    onLoadMore: paging.onLoadMore,
    resumeAfterLoading: true,
  });

  return (
    <WorkOrderBoardLane
      title={title}
      label={title}
      canRename={canRename}
      onRename={onRename}
      titleTestId="lines-column-title-verify"
      count={orders.length}
      tone="neutral"
      surfaceClassName={lane.surfaceClassName}
      emptyDescription="No tasks in Verify."
      keepChildrenWhenEmpty={cardsPending || paging.canRetryFromStart}
      className={lane.className}
      actions={
        <div className="flex shrink-0 items-center gap-0.5">
          {importPicker}
          {automationRowCount ? null : (
            <ColumnAutomationsHeaderSlot
              title={title}
              automations={automations}
              onRowAction={onAutomationRowAction}
              testId="lines-verify-automations"
            />
          )}
          {onAdd ? (
            <button
              type="button"
              aria-label={PR_FEEDBACK_SETTINGS_COPY.addHandler}
              title={PR_FEEDBACK_SETTINGS_COPY.addHandler}
              data-testid="lines-verify-add-pr-feedback"
              onClick={onAdd}
              className="flex size-6 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
            >
              <Plus className="size-3.5" aria-hidden />
            </button>
          ) : null}
          <ColumnLaneMenu
            title={title}
            testId="lines-verify-menu"
            colorId={colorId}
            onColorChange={onColorChange}
            onAddAutomation={onAddAutomation}
            onDeleteStage={onDeleteStage}
          />
        </div>
      }
      subheaderOwnSpacing
      subheader={columnAutomationRowsSubheader({
        stageKey: "verify",
        disclosure,
        title,
        automations,
        rowCount: automationRowCount,
        onRowAction: onAutomationRowAction,
        onAdd: onAddAutomation,
        testId: "lines-verify-automation-rows",
      })}
      banner={<LaneListenerList listeners={listeners} testId="lines-verify-listeners" />}
      testId="lines-verify-column"
    >
      <LineBoardColumnCardList
        ref={scrollRef}
        pending={cardsPending}
        className={workOrderKanbanLaneScrollClassName}
        testId="lines-verify-column-scroll"
        onRetryFromStart={paging.canRetryFromStart && !paging.isLoading ? paging.onLoadMore : undefined}
        onScroll={(element) => {
          handleScroll(element);
          loadMoreIfNeeded(element);
        }}
      >
        {orders.map((order) => (
          <li key={order.id}>
            <div>
              <LineBoardOrderCard
                order={order}
                workOrderCardContext={workOrderCardContext}
                onOpenWorkOrder={onOpenWorkOrder}
              />
            </div>
          </li>
        ))}
      </LineBoardColumnCardList>
    </WorkOrderBoardLane>
  );
}

function DoneColumn({
  orders,
  title,
  colorId,
  colorView,
  onColorChange,
  canRename,
  onRename,
  workOrderCardContext,
  onOpenWorkOrder,
  automations,
  automationRowCount,
  automationPreferenceKey,
  onAutomationRowAction,
  onAddAutomation,
  paging,
  cardsPending,
  scrollPersistenceKey,
}: {
  orders: FactoriesWorkOrder[];
  title: string;
  colorId: LineBoardColumnColorId | null;
  colorView: LineBoardColumnColorView;
  onColorChange: (colorId: LineBoardColumnColorId | null) => void;
  canRename: boolean;
  onRename: (title: string) => void;
  workOrderCardContext: WorkOrderCardContext;
  onOpenWorkOrder: (orderId: string, order?: FactoriesWorkOrder) => void;
  automations?: ColumnAutomation[];
  automationRowCount?: number;
  automationPreferenceKey: string;
  onAutomationRowAction?: (automation: ColumnAutomation, action: ColumnAutomationRowAction) => void;
  onAddAutomation?: () => void;
  paging: BoardColumnPaging;
  cardsPending: boolean;
  scrollPersistenceKey?: string;
}) {
  const lane = lineBoardColumnLaneProps(colorId, colorView, { mutedFallback: true });
  const disclosure = useColumnAutomationCollapsePreference(automationPreferenceKey, automations?.length ?? 0);
  const { scrollRef, handleScroll } = useFactoryBoardLaneScroll(scrollPersistenceKey, !cardsPending);
  const loadMoreIfNeeded = useAutoLoadMoreOnScroll({
    hasMore: paging.hasMore,
    isLoading: paging.isLoading,
    onLoadMore: paging.onLoadMore,
    resumeAfterLoading: true,
  });

  return (
    <WorkOrderBoardLane
      title={title}
      label={title}
      canRename={canRename}
      onRename={onRename}
      titleTestId="lines-column-title-done"
      count={doneColumnTotalCount(paging.totalCount, orders) ?? orders.length}
      tone="done"
      surfaceClassName={lane.surfaceClassName}
      emptyDescription="No tasks in Done."
      keepChildrenWhenEmpty={cardsPending || paging.canRetryFromStart}
      className={lane.className}
      actions={
        <div className="flex shrink-0 items-center gap-0.5">
          {automationRowCount ? null : (
            <ColumnAutomationsHeaderSlot
              title={title}
              automations={automations}
              onRowAction={onAutomationRowAction}
              testId="lines-done-automations"
            />
          )}
          <ColumnLaneMenu
            title={title}
            testId="lines-done-menu"
            colorId={colorId}
            onColorChange={onColorChange}
            onAddAutomation={onAddAutomation}
          />
        </div>
      }
      subheaderOwnSpacing
      subheader={columnAutomationRowsSubheader({
        stageKey: "done",
        disclosure,
        title,
        automations,
        rowCount: automationRowCount,
        onRowAction: onAutomationRowAction,
        onAdd: onAddAutomation,
        testId: "lines-done-automation-rows",
      })}
      testId="lines-done-column"
    >
      <LineBoardColumnCardList
        ref={scrollRef}
        pending={cardsPending}
        className={workOrderKanbanLaneScrollClassName}
        testId="lines-done-column-scroll"
        onRetryFromStart={paging.canRetryFromStart && !paging.isLoading ? paging.onLoadMore : undefined}
        onScroll={(element) => {
          handleScroll(element);
          loadMoreIfNeeded(element);
        }}
      >
        {orders.map((order) => (
          <li key={order.id}>
            <LineBoardOrderCard
              order={order}
              workOrderCardContext={workOrderCardContext}
              onOpenWorkOrder={onOpenWorkOrder}
              showMergeConfidence={false}
            />
          </li>
        ))}
      </LineBoardColumnCardList>
    </WorkOrderBoardLane>
  );
}

/** Phase lanes borrow the Tasks lane tints: blue in flight, grey once closed. */
const PHASE_LANE_TONE: Record<PhaseGlyphKind, BoardLaneTone> = {
  running: "running",
  waiting: "running",
  queued: "running",
  failed: "done",
  passed: "done",
  cancelled: "done",
  pending: "neutral",
};

function PhaseColumn({
  organizationId,
  factoryKey,
  lineId,
  column,
  stageKey,
  title,
  parallelism,
  onSaveParallelism,
  colorId,
  colorView,
  onColorChange,
  canRename,
  onRename,
  workOrderCardContext,
  onOpenWorkOrder,
  automations,
  automationRowCount,
  automationPreferenceKey,
  onAutomationRowAction,
  onAddAutomation,
  onDeleteStage,
  paging,
  cardsPending,
}: {
  organizationId: string;
  factoryKey: string;
  lineId?: string;
  column: LinePhaseColumn;
  stageKey: string;
  title: string;
  parallelism: number;
  onSaveParallelism: (value: number) => void;
  colorId: LineBoardColumnColorId | null;
  colorView: LineBoardColumnColorView;
  onColorChange: (colorId: LineBoardColumnColorId | null) => void;
  canRename: boolean;
  onRename: (title: string) => void;
  workOrderCardContext: WorkOrderCardContext;
  onOpenWorkOrder: (orderId: string, order?: FactoriesWorkOrder) => void;
  automations?: ColumnAutomation[];
  automationRowCount?: number;
  automationPreferenceKey: string;
  onAutomationRowAction?: (automation: ColumnAutomation, action: ColumnAutomationRowAction) => void;
  onAddAutomation?: () => void;
  onDeleteStage?: () => void;
  paging: BoardColumnPaging;
  cardsPending: boolean;
}) {
  const disclosure = useColumnAutomationCollapsePreference(automationPreferenceKey, automations?.length ?? 0);
  const { scrollRef, handleScroll } = useFactoryBoardLaneScroll(
    lineId ? factoryBoardLaneScrollKey(factoryKey, lineId, `step-${column.stepIndex}`) : undefined,
    !cardsPending,
  );
  const [parallelismOpen, setParallelismOpen] = useState(false);
  const totalRuns = column.runs.length;
  const loadMoreIfNeeded = useAutoLoadMoreOnScroll({
    hasMore: paging.hasMore,
    isLoading: paging.isLoading,
    onLoadMore: paging.onLoadMore,
    resumeAfterLoading: true,
  });

  const visibleRuns = column.runs;
  const configureHref =
    !isDoneLineColumn(column) && column.appId
      ? factoryAppConfigurePath(organizationId, factoryKey, column.appId, { from: "lines", lineId })
      : null;
  const glyph = resolveColumnGlyph(column);
  const lane = lineBoardColumnLaneProps(colorId, colorView);

  return (
    <>
      <WorkOrderBoardLane
        title={title}
        label={`${title} phase`}
        count={totalRuns}
        tone={PHASE_LANE_TONE[glyph]}
        surfaceClassName={lane.surfaceClassName}
        className={lane.className}
        emptyDescription="Nothing here."
        keepChildrenWhenEmpty={cardsPending || paging.canRetryFromStart}
        canRename={canRename}
        onRename={onRename}
        titleTestId={`lines-column-title-phase-${column.stepIndex}`}
        testId={`lines-phase-column-${column.stepIndex}`}
        subheaderOwnSpacing
        subheader={columnAutomationRowsSubheader({
          stageKey,
          disclosure,
          title,
          automations,
          rowCount: automationRowCount,
          onRowAction: onAutomationRowAction,
          onAdd: onAddAutomation,
          testId: `lines-phase-${column.stepIndex}-automation-rows`,
        })}
        actions={
          <div className="flex shrink-0 items-center gap-0.5">
            {automationRowCount ? null : (
              <ColumnAutomationsHeaderSlot
                title={title}
                automations={automations}
                onRowAction={onAutomationRowAction}
                testId={`lines-phase-${column.stepIndex}-automations`}
              />
            )}
            <ColumnLaneMenu
              title={title}
              testId={`lines-phase-menu-${column.stepIndex}`}
              onSetParallelism={configureHref ? () => setParallelismOpen(true) : undefined}
              parallelism={parallelism}
              colorId={colorId}
              onColorChange={onColorChange}
              onAddAutomation={onAddAutomation}
              onDeleteStage={onDeleteStage}
            />
          </div>
        }
      >
        <LineBoardColumnCardList
          ref={scrollRef}
          pending={cardsPending}
          className={workOrderKanbanLaneScrollClassName}
          testId={`lines-phase-column-scroll-${column.stepIndex}`}
          onRetryFromStart={paging.canRetryFromStart && !paging.isLoading ? paging.onLoadMore : undefined}
          onScroll={(element) => {
            handleScroll(element);
            loadMoreIfNeeded(element);
          }}
        >
          {visibleRuns.map((run) => (
            <li key={run.executionId}>
              <PhaseRunCard run={run} workOrderCardContext={workOrderCardContext} onOpenWorkOrder={onOpenWorkOrder} />
            </li>
          ))}
        </LineBoardColumnCardList>
      </WorkOrderBoardLane>
      <ParallelismSettingsDialog
        open={parallelismOpen}
        value={parallelism}
        onSave={(value) => {
          onSaveParallelism(value);
          setParallelismOpen(false);
        }}
        onClose={() => setParallelismOpen(false)}
      />
    </>
  );
}

function PhaseRunCard({
  run,
  workOrderCardContext,
  onOpenWorkOrder,
}: {
  run: LinePhaseRunCard;
  workOrderCardContext: WorkOrderCardContext;
  onOpenWorkOrder: (orderId: string, order?: FactoriesWorkOrder) => void;
}) {
  const queuedLabel = isQueuedStepRow(run.execution) ? resolvePhaseRunStatus(run.execution).label : null;

  return (
    <div data-testid={`lines-phase-run-${run.executionId}`}>
      <LineBoardWorkOrderCard
        order={run.order}
        workOrderCardContext={workOrderCardContext}
        onOpen={() => {
          if (run.workOrderId) {
            onOpenWorkOrder(run.workOrderId, run.order);
          }
        }}
      />
      {queuedLabel ? (
        <p className="mt-1 flex items-center gap-1 px-0.5 text-[11px] text-muted-foreground">
          <Clock className="size-3 shrink-0" aria-hidden />
          {queuedLabel} — waiting for a free slot
        </p>
      ) : null}
    </div>
  );
}
