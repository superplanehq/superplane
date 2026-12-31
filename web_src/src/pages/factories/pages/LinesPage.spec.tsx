import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";

import type {
  FactoriesFactory,
  FactoriesFactoryIntake,
  FactoriesWorkOrder,
  FactoriesWorkOrderSummary,
  FactoryAutomation,
  FactoryLineStage,
  CanvasesListRunsResponse,
} from "@/api-client";
import type * as canvasData from "@/hooks/useCanvasData";
import type * as factoryData from "@/hooks/useFactoryData";
import * as apiClient from "@/api-client";
import type * as integrationsData from "@/hooks/useIntegrations";
import { resetFactoryBoardLaneScrollPositions } from "@/hooks/useFactoryBoardLaneScroll";
import {
  FEATURE_FACTORY_DATADOG_INTAKE,
  FEATURE_FACTORY_EDITOR,
  FEATURE_FACTORY_SCHEDULED_INTAKE,
  FEATURE_WORKSPACE_SKILLS,
} from "@/lib/experimentalFeatures";
import { unmockedSrc } from "@/test/unmockedModule";
import { dematerializeCanvasSpec } from "@/pages/app/lib/workflow-spec-files";

vi.mock("@monaco-editor/react", () => {
  function MockMonacoEditor({ value, onChange }: { value?: string; onChange?: (value: string | undefined) => void }) {
    return <textarea value={value ?? ""} onChange={(event) => onChange?.(event.target.value)} />;
  }
  return { default: MockMonacoEditor, Editor: MockMonacoEditor };
});
import {
  factoryColumnAutomationViewPath,
  factoryDatadogIntakeSetupPath,
  factoryDependabotIntakeSetupPath,
  factoryHomePath,
  factoryGitHubIntakeSetupPath,
  factoryJiraIntakeSetupPath,
  factoryLinearIntakeSetupPath,
  factoryPlanningPath,
  factoryPRFeedbackPath,
  factoryPRFeedbackSetupPath,
  factoryRiskScoreSetupPath,
  factorySentryIntakeSetupPath,
} from "../lib/factoryPagePaths";
import { factoryCustomAutomationSetupPath } from "../lib/customAutomationPaths";
import {
  ACME_ONBOARDING_FACTORY,
  ACME_ONBOARDING_FACTORY_ROUTE_SEGMENT,
  DEFAULT_FACTORY_PLANNING,
  DRAFT_WORK_ORDER,
  factoryWithPlanning,
  GITHUB_ISSUES_INTAKE,
  GITHUB_ISSUES_INTAKE_ID,
  OPEN_WORK_ORDER,
  PRIMARY_FACTORY_ID,
  PRIMARY_FACTORY_ROUTE_SEGMENT,
  REFUND_FACTORY,
  REFUND_LINE_HOTFIX_ID,
  REFUND_LINE_PLAN_ID,
} from "../__fixtures__/factoryPageResponses";
import {
  BOARD_IMPLEMENT_NOTIFY_ORDER,
  dispatchDraftToImplement,
  kickoffDraft,
} from "../__fixtures__/lineMetricsBoardOrders";
import { DEFAULT_CHECKS_BY_ORDER_ID } from "../__fixtures__/workOrderCheckFixtures";
import { clearBacklogAnalysisPending, markBacklogAnalysisPending } from "../lib/backlogAnalysis";
import type { FactoryPreviewFlags } from "./factoryPreviewFlagsContext";
import { lineBoardColumnLaneProps } from "./lineBoardColumnColors";
import { LinesBoardSpecHarness } from "./linesPageSpecRender";
import { expectArchiveAfterBoardRefresh } from "./linesPageArchiveSpecScenario";
import { ADD_INTAKE_COPY } from "./lineIntakeModel";
import {
  canvasQuery,
  canvasWithoutAgent,
  closureCanvas,
  implementerCanvas,
  mergeConfidenceCanvas,
} from "./linesPageCanvasFixtures";
import { REVIEW_CANDIDATE_WORK_ORDERS } from "./onboarding/first-run/reviewCandidates";

function withBoardChecks(orders: FactoriesWorkOrder[]): FactoriesWorkOrderSummary[] {
  return orders.map((order) => {
    const checks = DEFAULT_CHECKS_BY_ORDER_ID[order.id ?? ""] ?? order.checks;
    return {
      ...order,
      checkScores: checks?.map((check) => ({
        key: check.key,
        name: check.name,
        score: check.score,
        maxScore: check.maxScore,
      })),
    };
  });
}

const LANE_BANNERS: FactoryPreviewFlags = { addIntakeControl: false, columnAutomations: false };
const ICON_VIEW: FactoryPreviewFlags = {
  addIntakeControl: false,
  columnAutomations: true,
  columnAutomationRows: false,
};

function renderLinesBoard(
  path = `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`,
  openCreateWorkOrder = vi.fn(),
  factory: FactoriesFactory = REFUND_FACTORY,
  previewFlags: FactoryPreviewFlags | null = null,
) {
  return render(
    <LinesBoardSpecHarness
      path={path}
      openCreateWorkOrder={openCreateWorkOrder}
      factory={factory}
      previewFlags={previewFlags}
    />,
  );
}

const createFactoryLineMutateAsync = vi.fn();
const updateFactoryLineMutateAsync = vi.fn();
const updateLineIsPending = vi.hoisted(() => ({ value: false }));
const permissions = vi.hoisted(() => ({ canUpdateFactories: true }));
const idleBoardPage = (): {
  hasNextPage: boolean;
  isFetching?: boolean;
  isFetchingNextPage: boolean;
  fetchNextPage: ReturnType<typeof vi.fn>;
} => ({ hasNextPage: false, isFetchingNextPage: false, fetchNextPage: vi.fn() });
const useFactoryWorkOrders = vi.fn(() => ({ data: [] as FactoriesWorkOrderSummary[] }));
const useFactoryBoardWorkOrders = vi.fn((_organizationId?: string, _factoryId?: string, _options?: unknown) => ({
  workOrders: useFactoryWorkOrders().data ?? [],
  isLoading: false,
  isPlaceholderData: false,
  backlog: idleBoardPage(),
  open: idleBoardPage(),
  done: idleBoardPage(),
}));
const useWorkOrder = vi.fn(() => ({ data: undefined as FactoriesWorkOrder | undefined }));
// The archive regression selects real queries before mounting the board.
const liveTaskQueries = vi.hoisted(() => ({ enabled: false }));

function taskQueryMock<Args extends unknown[], Mock, Live>(
  live: (...args: Args) => Live,
  mock: (...args: NoInfer<Args>) => Mock,
) {
  return function useTaskQuery(...args: Args) {
    const useQuery = liveTaskQueries.enabled ? live : mock;
    return useQuery(...args);
  };
}
const useFactoryAutomations = vi.fn(() => ({ data: [] as FactoryAutomation[] }));
const useFactoryIntakes = vi.fn(() => ({ data: [] as FactoriesFactoryIntake[] }));
vi.mock("@/hooks/useTaskLabels", () => ({
  useTaskLabels: () => ({
    data: [
      { id: "security", name: "Security" },
      { id: "review-id", name: "Review" },
    ],
  }),
  useUpdateTaskLabels: () => ({ isPending: false, isError: false, mutate: vi.fn() }),
}));
const createFactoryIntakeMutateAsync = vi.fn();
const createFactoryAutomationMutateAsync = vi.fn();
const deleteFactoryAutomationMutateAsync = vi.fn();
const useFactoryPRFeedbackHandlers = vi.fn(
  (): {
    data?: { id?: string; source?: string; healthy?: boolean }[];
    isPending?: boolean;
    isError?: boolean;
  } => ({
    data: [],
    isPending: false,
    isError: false,
  }),
);
const createFactoryPRFeedbackHandler = vi.fn();
const searchFactoryIntakeItems = vi.fn(() => ({
  data: [] as { id: string; key: string; title: string; body: string; url: string }[],
  isLoading: false,
  isError: false,
}));
const importFactoryIntakeItem = vi.fn();
const refreshBacklogMutateAsync = vi.fn();

const PLANNING_OPEN_FACTORY = factoryWithPlanning(REFUND_FACTORY, { ...DEFAULT_FACTORY_PLANNING });

const SENTRY_INTAKE_ID = "intake-sentry";
const PAGERDUTY_INTAKE_ID = "intake-pagerduty";

const CONFIGURED_INTAKES: FactoriesFactoryIntake[] = [
  GITHUB_ISSUES_INTAKE,
  {
    id: SENTRY_INTAKE_ID,
    canvasId: "app-sentry-intake",
    name: "Sentry exceptions",
    source: "SOURCE_SENTRY_EXCEPTIONS",
    healthy: true,
  },
  {
    id: PAGERDUTY_INTAKE_ID,
    canvasId: "app-pagerduty-intake",
    name: "PagerDuty incidents",
    source: "SOURCE_PAGERDUTY_INCIDENTS",
    healthy: true,
  },
];

vi.mock("@/hooks/useFactoryData", () => {
  const actual = { ...unmockedSrc<typeof factoryData>("hooks/useFactoryData") };
  return {
    factoryQueryKeys: actual.factoryQueryKeys,
    useFactory: () => ({
      data: { id: "factory-1", planning: { enabled: true, clarity: true, confidence: true } },
      isPending: false,
      isError: false,
      refetch: vi.fn(),
    }),
    useUpdateFactory: () => ({ mutateAsync: vi.fn(), isPending: false }),
    useFactoryWorkOrders: () => useFactoryWorkOrders(),
    useFactoryBoardWorkOrders: taskQueryMock(actual.useFactoryBoardWorkOrders, useFactoryBoardWorkOrders),
    useFactoryAutomations: () => useFactoryAutomations(),
    useCreateFactoryLine: () => ({ mutateAsync: createFactoryLineMutateAsync, isPending: false }),
    useUpdateFactoryLine: () => ({
      mutateAsync: updateFactoryLineMutateAsync,
      get isPending() {
        return updateLineIsPending.value;
      },
    }),
    useWorkOrder: taskQueryMock(actual.useWorkOrder, useWorkOrder),
    useWorkOrderEvents: () => ({ data: { pages: [] } }),
    useWorkOrderArtifacts: taskQueryMock(actual.useWorkOrderArtifacts, () => ({ data: [] })),
    useCreateFactoryAutomation: () => ({ mutateAsync: createFactoryAutomationMutateAsync, isPending: false }),
    useFactorySchedulePreview: () => ({
      data: new Date(Date.now() + 86_400_000).toISOString(),
      isFuture: true,
      isSuccess: true,
      isFetching: false,
      isPending: false,
      error: null,
      refetch: vi.fn(),
    }),
    useDeleteFactoryAutomation: () => ({ mutateAsync: deleteFactoryAutomationMutateAsync, isPending: false }),
    useCloseWorkOrder: taskQueryMock(actual.useCloseWorkOrder, () => ({ mutateAsync: vi.fn(), isPending: false })),
    useDispatchWorkOrder: () => ({ mutateAsync: vi.fn(), isPending: false }),
    useUpdateWorkOrder: () => ({ mutateAsync: vi.fn(), isPending: false }),
    useUpdateWorkOrderAssignees: () => ({ mutateAsync: vi.fn(), isPending: false }),
    useUpdateWorkOrderStatus: () => ({ mutateAsync: vi.fn(), isPending: false }),
    useSendWorkOrderToBacklog: () => ({ mutateAsync: vi.fn(), isPending: false }),
    useFactoryWorkOrdersPage: taskQueryMock(actual.useFactoryWorkOrdersPage, () => ({
      orders: [],
      isLoading: false,
      isPlaceholderData: false,
      ...idleBoardPage(),
    })),
    useCreateWorkOrder: () => ({ mutateAsync: vi.fn(), isPending: false }),
  };
});

vi.mock("@/hooks/useFactoryIntakeData", () => ({
  useFactoryIntakes: () => useFactoryIntakes(),
  useFactoryIntakeRuns: () => ({ data: [], isLoading: false, isError: false, refetch: vi.fn() }),
  useCreateFactoryIntake: () => ({ mutateAsync: createFactoryIntakeMutateAsync, isPending: false }),
  useUpdateFactoryIntake: () => ({ mutateAsync: vi.fn(), isPending: false, error: null }),
  useDeleteFactoryIntake: () => ({ mutateAsync: vi.fn(), isPending: false, error: null }),
  useSearchFactoryIntakeItems: () => searchFactoryIntakeItems(),
  useImportFactoryIntakeItem: () => ({ mutateAsync: importFactoryIntakeItem, isPending: false }),
  useRefreshBacklog: () => ({ mutateAsync: refreshBacklogMutateAsync, isPending: false }),
}));

vi.mock("@/hooks/useWorkOrderCardActions", () => ({
  useWorkOrderCardActions: () => ({
    dispatchingOrderIds: new Set<string>(),
    isAssigneesSaving: false,
    onDispatch: vi.fn(),
    onAssigneesSave: vi.fn(),
  }),
}));

vi.mock("@/hooks/useFactoryPRFeedbackData", () => ({
  useFactoryPRFeedbackHandlers: () => useFactoryPRFeedbackHandlers(),
  useCreateFactoryPRFeedbackHandler: () => ({ mutateAsync: createFactoryPRFeedbackHandler, isPending: false }),
  useUpdateFactoryPRFeedbackHandler: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useDeleteFactoryPRFeedbackHandler: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

vi.mock("@/pages/home/useInstallFactory", () => ({
  useInstallFactory: () => ({ installFactory: vi.fn(), isInstalling: false }),
}));

vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({
    canAct: (resource: string, action: string) =>
      resource === "factories" && action === "update" ? permissions.canUpdateFactories : true,
    currentUserId: "storybook-user",
    isLoading: false,
  }),
}));

vi.mock("@/hooks/usePageTitle", () => ({
  usePageTitle: () => undefined,
}));

vi.mock("@/hooks/useMe", () => ({
  useMe: () => ({ data: { id: "storybook-user" } }),
}));

vi.mock("./planningSessionClient", () => ({
  findPlanningSessionByWorkOrder: vi.fn(async () => null),
  sendPlanningSessionMessage: vi.fn(),
  answerPlanningSessionSurvey: vi.fn(),
}));

vi.mock("./useIntakeWebhookRetry", () => ({
  useIntakeWebhookRetry: () => ({ retryIntake: vi.fn(), retrying: false }),
}));

const enabledExperimentalFeatures = new Set<string>();

vi.mock("@/hooks/useExperimentalFeature", () => ({
  useExperimentalFeature: () => ({
    has: (featureId: string) => enabledExperimentalFeatures.has(featureId),
    enabledExperimentalFeatures: [...enabledExperimentalFeatures],
    isLoading: false,
  }),
}));

const useCanvasMock = vi.hoisted(() => vi.fn());
const updateCanvasVersionMutateAsync = vi.hoisted(() => vi.fn());
const commitCanvasStagingMutateAsync = vi.hoisted(() => vi.fn());
const canvasStagingRefetch = vi.hoisted(() => vi.fn());
const discardCanvasStagingMutateAsync = vi.hoisted(() => vi.fn());

vi.mock("@/hooks/useCanvasData", () => {
  const actual = unmockedSrc<typeof canvasData>("hooks/useCanvasData");
  return {
    ...actual,
    useCanvas: (organizationId: string, canvasId: string, options?: { enabled?: boolean }) =>
      useCanvasMock(organizationId, canvasId, options),
    useCanvasStaging: () => ({
      data: { hasStaging: false, stale: false },
      isPending: false,
      refetch: canvasStagingRefetch,
    }),
    useUpdateCanvasVersion: () => ({ mutateAsync: updateCanvasVersionMutateAsync, isPending: false }),
    useCommitCanvasStaging: () => ({ mutateAsync: commitCanvasStagingMutateAsync, isPending: false }),
    useDiscardCanvasStaging: () => ({ mutateAsync: discardCanvasStagingMutateAsync, isPending: false }),
    useTriggers: () => ({ data: [], isLoading: false, isPending: false }),
    useWidgets: () => ({ data: [], isLoading: false, isPending: false }),
  };
});

vi.mock("@/hooks/useComponentData", () => ({
  useComponents: () => ({
    data: [{ name: "runnerClaudeCode", label: "Run Claude Code", configuration: [] }],
    isLoading: false,
    isPending: false,
  }),
  useComponent: () => ({
    data: { name: "runnerClaudeCode", configuration: [] },
    isLoading: false,
    isPending: false,
  }),
}));

vi.mock("@/hooks/useIntegrations", () => {
  const actual = unmockedSrc<typeof integrationsData>("hooks/useIntegrations");
  return {
    ...actual,
    useAvailableIntegrations: () => ({ data: [], isLoading: false, isPending: false }),
    useConnectedIntegrations: () => ({ data: [], isLoading: false, isPending: false }),
  };
});

vi.mock("@/lib/toast", () => ({
  showErrorToast: vi.fn(),
  showSuccessToast: vi.fn(),
}));

async function resetLinesBoardMocks() {
  window.localStorage.clear();
  resetFactoryBoardLaneScrollPositions();
  updateFactoryLineMutateAsync.mockReset();
  updateLineIsPending.value = false;
  permissions.canUpdateFactories = true;
  useFactoryWorkOrders.mockReturnValue({ data: [] });
  useFactoryBoardWorkOrders.mockImplementation(() => ({
    workOrders: useFactoryWorkOrders().data ?? [],
    isLoading: false,
    isPlaceholderData: false,
    backlog: idleBoardPage(),
    open: idleBoardPage(),
    done: idleBoardPage(),
  }));
  useWorkOrder.mockReturnValue({ data: undefined });
  useFactoryAutomations.mockReturnValue({ data: [] });
  useFactoryIntakes.mockReturnValue({ data: [] });
  createFactoryIntakeMutateAsync.mockReset();
  createFactoryAutomationMutateAsync.mockReset();
  deleteFactoryAutomationMutateAsync.mockReset();
  createFactoryPRFeedbackHandler.mockReset();
  useFactoryPRFeedbackHandlers.mockReturnValue({ data: [], isPending: false });
  searchFactoryIntakeItems.mockReturnValue({ data: [], isLoading: false, isError: false });
  importFactoryIntakeItem.mockReset();
  refreshBacklogMutateAsync.mockReset();
  enabledExperimentalFeatures.clear();
  useCanvasMock.mockImplementation((_organizationId: string, canvasId: string, options?: { enabled?: boolean }) => {
    if (options?.enabled === false) {
      return { data: undefined, isPending: false, isError: false };
    }
    if (canvasId === "app-refund-implementer") {
      return canvasQuery(implementerCanvas);
    }
    if (canvasId === "app-pr-closure") return canvasQuery(closureCanvas);
    if (canvasId === "app-risk-score") return canvasQuery(mergeConfidenceCanvas);
    return canvasQuery(canvasWithoutAgent);
  });
  updateCanvasVersionMutateAsync.mockReset().mockResolvedValue({});
  commitCanvasStagingMutateAsync.mockReset().mockResolvedValue({});
  canvasStagingRefetch.mockReset().mockResolvedValue({ data: { hasStaging: false, stale: false } });
  discardCanvasStagingMutateAsync.mockReset().mockResolvedValue({});
}

describe("LinesPage custom Backlog runs", () => {
  const mockEmptyTaskRuns = () =>
    vi.spyOn(apiClient, "factoriesListFactoryStageRuns").mockResolvedValue({
      data: { runs: [] },
      request: new Request("http://localhost/stage-runs"),
      response: new Response(),
    });
  let listTaskRuns: ReturnType<typeof mockEmptyTaskRuns>;

  beforeEach(async () => {
    await resetLinesBoardMocks();
    listTaskRuns = mockEmptyTaskRuns();
  });

  afterEach(() => listTaskRuns.mockRestore());

  it.each(["STATE_STARTED", "STATE_CANCELLING"] as const)(
    "refreshes older %s task-entry runs without reloading cached pages",
    async (state) => {
      const [order] = REVIEW_CANDIDATE_WORK_ORDERS;
      const createdAt = new Date(Date.now() - 60_000).toISOString();
      const customRun = {
        id: "inspect-run",
        state,
        createdAt,
        rootEvent: { data: { workOrder: { id: order.id } } },
      };
      const response = (data: CanvasesListRunsResponse) => ({
        data,
        request: new Request("http://localhost/runs"),
        response: new Response(),
      });
      const listRuns = vi.spyOn(apiClient, "canvasesListRuns").mockImplementation(async (options) => {
        if (options?.path.canvasId !== "inspect-task") return response({ runs: [] });
        if (!options.query?.before) {
          return response({
            runs: [{ ...customRun, id: "other-task-run", rootEvent: { data: { workOrder: { id: "other-task" } } } }],
            hasNextPage: true,
            lastTimestamp: createdAt,
          });
        }
        return response({ runs: [customRun], hasNextPage: false });
      });
      const describeRun = vi.spyOn(apiClient, "canvasesDescribeRun").mockResolvedValue({
        ...response({}),
        data: { run: { ...customRun, state: "STATE_FINISHED", result: "RESULT_PASSED" } },
      });
      try {
        useFactoryWorkOrders.mockReturnValue({ data: [order] });
        useWorkOrder.mockReturnValue({ data: { ...order, checks: [] } });
        useFactoryAutomations.mockReturnValue({
          data: [{ id: "inspect-task", name: "Inspect task", columnKey: "backlog", templateId: "custom-verification" }],
        });
        renderLinesBoard(`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/task/842`);
        await waitFor(() =>
          expect(
            listRuns.mock.calls.some(([options]) => options.path.canvasId === "inspect-task" && options.query?.before),
          ).toBe(true),
        );
        const user = userEvent.setup();
        await user.click(await screen.findByRole("button", { name: /Backlog automations/ }));
        const stage = await screen.findByTestId("redesign-console-automation-inspect-task-inspect-task");
        expect(stage).toHaveTextContent("Inspect task");
        if (state !== "STATE_CANCELLING") {
          expect(within(stage).getByRole("button", { name: "Stop" })).toBeInTheDocument();
        }
        expect(stage).toHaveTextContent("1 agent run");
        expect(screen.getByTestId("split-run-intent-document")).toBeInTheDocument();

        await user.click(screen.getByRole("button", { name: "Close" }));
        await user.click(screen.getByRole("button", { name: "Open Add retry handling to webhook delivery" }));
        await user.click(await screen.findByRole("button", { name: /Backlog automations/ }));
        await waitFor(() =>
          expect(screen.getByRole("button", { name: "Toggle Inspect task details" })).toHaveAttribute(
            "aria-expanded",
            "false",
          ),
        );
        expect(listRuns.mock.calls.filter(([options]) => options.query?.before)).toHaveLength(1);
        expect(describeRun.mock.calls.some(([options]) => options.path.runId === customRun.id)).toBe(true);
        listRuns.mockImplementation(async () =>
          response({
            runs: [
              { ...customRun, id: "new-inspect-run", state: "STATE_FINISHED", result: "RESULT_PASSED" },
              { ...customRun, id: "other-task-run", rootEvent: { data: { workOrder: { id: "other-task" } } } },
            ],
            hasNextPage: true,
            lastTimestamp: createdAt,
          }),
        );
        await user.click(screen.getByRole("button", { name: "Close" }));
        await user.click(screen.getByRole("button", { name: "Open Add retry handling to webhook delivery" }));
        await user.click(await screen.findByRole("button", { name: /Backlog automations/ }));
        await waitFor(() =>
          expect(screen.getByTestId("redesign-console-automation-inspect-task-inspect-task")).toHaveTextContent(
            "2 agent runs",
          ),
        );
        expect(listRuns.mock.calls.filter(([options]) => options.query?.before)).toHaveLength(1);
        expect(screen.queryByRole("button", { name: "Stop" })).not.toBeInTheDocument();
      } finally {
        listRuns.mockRestore();
        describeRun.mockRestore();
      }
    },
  );

  it("explains unavailable custom history and retries without hiding cached runs", async () => {
    const [order] = REVIEW_CANDIDATE_WORK_ORDERS;
    const listRuns = vi.spyOn(apiClient, "canvasesListRuns").mockRejectedValue(new Error("History unavailable"));
    const listStageRuns = vi.spyOn(apiClient, "factoriesListFactoryStageRunSummaries").mockResolvedValue({
      data: { stages: [] },
      request: new Request("http://localhost/stage-runs/summary"),
      response: new Response(),
    });
    try {
      useFactoryWorkOrders.mockReturnValue({ data: [order] });
      useWorkOrder.mockReturnValue({ data: { ...order, checks: [] } });
      useFactoryAutomations.mockReturnValue({
        data: [{ id: "inspect-task", name: "Inspect task", columnKey: "backlog", templateId: "custom-verification" }],
      });
      renderLinesBoard(`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/task/842`);
      const historyError = await screen.findByRole("alert");
      expect(historyError).toHaveTextContent("Could not load Backlog automation runs.");
      listRuns.mockResolvedValue({
        data: {
          runs: [
            {
              id: "inspect-run",
              state: "STATE_FINISHED",
              result: "RESULT_PASSED",
              rootEvent: { data: { workOrder: { id: order.id } } },
            },
          ],
        },
        request: new Request("http://localhost/runs"),
        response: new Response(),
      });
      const user = userEvent.setup();
      await user.click(within(historyError).getByRole("button", { name: "Retry" }));
      await user.click(await screen.findByRole("button", { name: /Backlog automations/ }));
      expect(await screen.findByRole("button", { name: "Toggle Inspect task details" })).toBeInTheDocument();
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
      listRuns.mockRejectedValue(new Error("Refresh unavailable"));
      await user.click(screen.getByRole("button", { name: "Close" }));
      await user.click(screen.getByRole("button", { name: "Open Add retry handling to webhook delivery" }));
      expect(await screen.findByRole("alert")).toHaveTextContent("Could not load Backlog automation runs.");
      await user.click(await screen.findByRole("button", { name: /Backlog automations/ }));
      expect(screen.getByRole("button", { name: "Toggle Inspect task details" })).toBeInTheDocument();
    } finally {
      listRuns.mockRestore();
      listStageRuns.mockRestore();
    }
  });
});

describe("LinesPage board", () => {
  beforeEach(async () => {
    await resetLinesBoardMocks();
  });

  it.each([
    { provider: undefined, name: "ChatGPT" },
    { provider: "claude", name: "Claude" },
  ])("opens workspace Models from the $name subscription card", async ({ provider, name }) => {
    const user = userEvent.setup();
    render(
      <LinesBoardSpecHarness
        path="/org-1/workspaces/team-k7m2xqab"
        factory={{
          ...REFUND_FACTORY,
          key: "TEAM",
          urlId: "k7m2xqab",
          onboarding: { ...REFUND_FACTORY.onboarding, codexSubscription: true, subscriptionProvider: provider },
        }}
      />,
    );

    const badge = screen.getByRole("button", { name: `${name} subscription` });
    await user.tab();
    expect(badge).toHaveFocus();
    await user.keyboard("{Enter}");
    const models = await screen.findByRole("link", { name: "Open Models" });
    await user.tab();
    expect(models).toHaveFocus();
    await user.keyboard("{Enter}");

    expect(await screen.findByRole("heading", { name: "Models" })).toBeVisible();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      "/org-1/workspaces/team-k7m2xqab/settings/workspace/models",
    );
  });

  it("hides the subscription badge when subscription mode is disabled", () => {
    renderLinesBoard(undefined, undefined, {
      ...REFUND_FACTORY,
      onboarding: { ...REFUND_FACTORY.onboarding, codexSubscription: false },
    });

    expect(screen.queryByRole("button", { name: /subscription/i })).not.toBeInTheDocument();
  });

  it("does not show a back link to the lines list", () => {
    renderLinesBoard();

    expect(screen.getByTestId("lines-detail-page")).toBeInTheDocument();
    expect(screen.queryByTestId("lines-back-to-list")).not.toBeInTheDocument();
    expect(screen.queryByTestId("line-intake-drawer")).not.toBeInTheDocument();
  });

  it("holds the empty board while the first task pages load", () => {
    useFactoryBoardWorkOrders.mockReturnValue({
      workOrders: [],
      isLoading: true,
      isPlaceholderData: false,
      backlog: idleBoardPage(),
      open: idleBoardPage(),
      done: idleBoardPage(),
    });
    renderLinesBoard();

    expect(screen.getByRole("status", { name: "Loading the board" })).toBeInTheDocument();
    expect(screen.queryByTestId("lines-phase-board")).not.toBeInTheDocument();
    expect(screen.queryByText("Nothing here.")).not.toBeInTheDocument();
  });

  it("keeps the columns and shows task skeletons while filter pages are placeholders", () => {
    const fetchNextOpen = vi.fn();
    useFactoryWorkOrders.mockReturnValue({ data: [DRAFT_WORK_ORDER] });
    useFactoryBoardWorkOrders.mockReturnValue({
      workOrders: [DRAFT_WORK_ORDER],
      isLoading: false,
      isPlaceholderData: true,
      backlog: idleBoardPage(),
      open: { hasNextPage: true, isFetchingNextPage: false, fetchNextPage: fetchNextOpen },
      done: idleBoardPage(),
    });
    renderLinesBoard();

    expect(screen.getByTestId("lines-phase-board")).toBeInTheDocument();
    expect(screen.queryByRole("status", { name: "Loading the board" })).not.toBeInTheDocument();
    expect(screen.getAllByRole("status", { name: "Loading tasks" }).length).toBeGreaterThan(0);
    expect(screen.queryByText("Nothing here.")).not.toBeInTheDocument();
    expect(screen.queryByTestId("work-order-card-wo-draft-refunds")).not.toBeInTheDocument();

    fireEvent.scroll(screen.getByTestId("lines-phase-column-scroll-0"));
    expect(fetchNextOpen).not.toHaveBeenCalled();
  });

  it("fades the board cards in after a filter placeholder stretch", () => {
    useFactoryBoardWorkOrders.mockReturnValue({
      workOrders: [DRAFT_WORK_ORDER],
      isLoading: false,
      isPlaceholderData: true,
      backlog: idleBoardPage(),
      open: idleBoardPage(),
      done: idleBoardPage(),
    });
    const view = renderLinesBoard();

    expect(screen.getAllByRole("status", { name: "Loading tasks" }).length).toBeGreaterThan(0);

    useFactoryBoardWorkOrders.mockReturnValue({
      workOrders: [DRAFT_WORK_ORDER],
      isLoading: false,
      isPlaceholderData: false,
      backlog: idleBoardPage(),
      open: idleBoardPage(),
      done: idleBoardPage(),
    });
    view.rerender(<LinesBoardSpecHarness path={`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`} />);

    expect(screen.queryByRole("status", { name: "Loading tasks" })).not.toBeInTheDocument();
    expect(screen.getByTestId("lines-backlog-column-scroll")).toHaveAttribute("data-reveal");
    expect(screen.getByTestId("work-order-card-wo-draft-refunds")).toBeInTheDocument();
  });

  it("sets a pastel colour on the backlog from circular swatches", async () => {
    updateFactoryLineMutateAsync.mockResolvedValueOnce({
      id: REFUND_LINE_PLAN_ID,
      columnColors: { backlog: "sky" },
    });
    const user = userEvent.setup();
    renderLinesBoard(`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`);

    await user.click(screen.getByTestId("lines-backlog-menu"));
    await user.click(screen.getByTestId("lines-backlog-menu-color-sky"));

    await waitFor(() =>
      expect(updateFactoryLineMutateAsync).toHaveBeenCalledWith({
        lineId: REFUND_LINE_PLAN_ID,
        columnColors: { backlog: "sky" },
      }),
    );
    expect(screen.getByTestId("lines-backlog-column")).toHaveClass("line-board-color-sky", "line-board-column-vivid");
  });

  it("shows a score on a draft card and hides it on other columns", () => {
    const draft = withBoardChecks(REVIEW_CANDIDATE_WORK_ORDERS)[0];
    useFactoryWorkOrders.mockReturnValue({
      data: [draft, { ...BOARD_IMPLEMENT_NOTIFY_ORDER, checkScores: draft.checkScores }],
    });
    renderLinesBoard();

    expect(screen.getByTestId("work-order-card-score-wo-review-pay-842")).toBeInTheDocument();
    expect(screen.queryByTestId("work-order-card-score-wo-board-implement-notify")).not.toBeInTheDocument();
  });

  it("shows a verdict on a review-candidate backlog card and opens the split run", async () => {
    const [candidate] = REVIEW_CANDIDATE_WORK_ORDERS;
    useFactoryWorkOrders.mockReturnValue({ data: withBoardChecks(REVIEW_CANDIDATE_WORK_ORDERS) });
    useWorkOrder.mockReturnValue({
      data: { ...candidate, checks: DEFAULT_CHECKS_BY_ORDER_ID[candidate.id ?? ""] },
    });
    const user = userEvent.setup();
    renderLinesBoard();

    const card = screen.getByTestId("work-order-card-wo-review-pay-842");
    const cardScore = within(card).getByTestId("work-order-card-score-wo-review-pay-842");
    expect(cardScore).toHaveAttribute("data-tone", "ready");
    expect(cardScore).toHaveTextContent("Clarity5/5Confidence");
    expect(within(card).getByTestId("work-order-card-score-wo-review-pay-842-confidence")).not.toHaveTextContent(/\d/);
    expect(cardScore).toHaveAttribute(
      "aria-label",
      "This task is ready to start. Clarity score 5 of 5. Confidence score 5 of 5",
    );
    expect(within(card).queryByRole("button", { name: "Start" })).not.toBeInTheDocument();
    expect(within(card).queryByTestId("work-order-card-start-wo-review-pay-842")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Open Add retry handling to webhook delivery" }));

    const dialog = screen.getByTestId("work-order-split-run");
    expect(within(dialog).getByTestId("popup-work-order-title")).toHaveTextContent(
      "Add retry handling to webhook delivery",
    );
    expect(within(dialog).queryByRole("tab", { name: "Plan" })).not.toBeInTheDocument();
    expect(within(dialog).queryByRole("tab", { name: "Ticket" })).not.toBeInTheDocument();
    expect(within(dialog).queryByRole("tab", { name: "Task" })).not.toBeInTheDocument();
    expect(within(dialog).queryByRole("tab", { name: "Automations" })).not.toBeInTheDocument();
    expect(within(dialog).getByTestId("split-run-intent-document")).toBeInTheDocument();
    expect(within(dialog).getByTestId("popup-work-order-archive-button")).toBeInTheDocument();
    expect(screen.queryByTestId("review-candidate-modal")).not.toBeInTheDocument();
    const location = screen.getByTestId("lines-test-location");
    expect(location).toHaveTextContent(`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT.toLowerCase()}/task/842`);
    expect(location).not.toHaveTextContent("lineId=");
    expect(screen.getByTestId("lines-detail-page")).not.toHaveClass("animate-in");

    await user.click(within(dialog).getByRole("button", { name: "Close" }));
    await waitFor(() => {
      expect(screen.queryByTestId("work-order-split-run")).not.toBeInTheDocument();
    });
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT.toLowerCase()}`,
    );
    expect(screen.getByTestId("lines-detail-page")).not.toHaveClass("animate-in");
  });

  it("shows the analyzing state in the popup while a fresh draft awaits its run", async () => {
    const analyzingOrder = { ...REVIEW_CANDIDATE_WORK_ORDERS[0], id: "wo-fresh-analyzing" };
    useFactoryWorkOrders.mockReturnValue({ data: [analyzingOrder] });
    const analyzingOrderId = analyzingOrder.id;
    // The board optimistically knows this draft is analyzing before its Backlog
    // run appears through the live subscription. The popup must match the board card.
    markBacklogAnalysisPending(analyzingOrderId);
    try {
      const user = userEvent.setup();
      renderLinesBoard();

      await user.click(screen.getByRole("button", { name: "Open Add retry handling to webhook delivery" }));

      const dialog = screen.getByTestId("work-order-split-run");
      expect(within(dialog).queryByTestId("split-run-intent-decision-tip")).not.toBeInTheDocument();
      expect(within(dialog).getByRole("status")).toBeInTheDocument();
      expect(within(dialog).queryByRole("tab", { name: "Task" })).not.toBeInTheDocument();
      expect(within(dialog).queryByRole("tab", { name: "Automations" })).not.toBeInTheDocument();
      expect(within(dialog).queryByRole("button", { name: "Reject" })).not.toBeInTheDocument();
      expect(within(dialog).queryByRole("button", { name: "Refine" })).not.toBeInTheDocument();
      expect(within(dialog).getByTestId("popup-work-order-archive-button")).toBeInTheDocument();
    } finally {
      clearBacklogAnalysisPending(analyzingOrderId);
    }
  });

  it("opens the split run from a task permalink", async () => {
    useFactoryWorkOrders.mockReturnValue({ data: REVIEW_CANDIDATE_WORK_ORDERS });
    renderLinesBoard(`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/task/842`);

    const popup = await screen.findByTestId("work-order-split-run");
    expect(within(popup).getByTestId("popup-work-order-title")).toHaveTextContent(
      "Add retry handling to webhook delivery",
    );
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/task/842`,
    );
  });

  it("returns to the board when a refresh removes the draft before archive completes", async () => {
    liveTaskQueries.enabled = true;
    try {
      await expectArchiveAfterBoardRefresh();
    } finally {
      liveTaskQueries.enabled = false;
    }
  });

  it("archives a task without reloading the loaded board pages", async () => {
    const [candidate] = REVIEW_CANDIDATE_WORK_ORDERS;
    const order = { ...candidate, origin: undefined };
    const drafts = [
      order,
      ...Array.from({ length: 3 }, (_, index) => ({
        ...order,
        id: `draft-${index}`,
        number: String(900 + index),
        title: `Draft ${index}`,
      })),
    ];
    const response = { request: new Request("http://localhost/tasks"), response: new Response() };
    let visibleDrafts = drafts;
    const list = vi.spyOn(apiClient, "factoriesListWorkOrders").mockImplementation(async ({ query }) => {
      const orders = query?.states?.includes("STATE_DRAFT") ? visibleDrafts : [];
      const start = query?.beforeId ? orders.findIndex(({ id }) => id === query.beforeId) + 1 : 0;
      return {
        ...response,
        data: { orders: orders.slice(start, start + 2), hasNextPage: start + 2 < orders.length },
      };
    });
    const close = vi.spyOn(apiClient, "factoriesCloseWorkOrder").mockImplementation(async () => {
      visibleDrafts = drafts.slice(1);
      return { ...response, data: { order: { ...order, state: "STATE_CLOSED", result: "RESULT_ARCHIVED" } } };
    });
    const describe = vi
      .spyOn(apiClient, "factoriesDescribeWorkOrder")
      .mockResolvedValue({ ...response, data: { order } });
    const artifacts = vi.spyOn(apiClient, "factoriesListWorkOrderArtifacts").mockResolvedValue({
      ...response,
      data: { artifacts: [] },
    });
    liveTaskQueries.enabled = true;
    const view = renderLinesBoard();
    try {
      const firstCard = await screen.findByTestId(`work-order-card-${order.id}`);
      fireEvent.scroll(screen.getByTestId("lines-backlog-column-scroll"));
      await screen.findByTestId("work-order-card-draft-2");
      fireEvent.click(within(firstCard).getByRole("button", { name: /^Open / }));
      const popup = within(await screen.findByTestId("work-order-split-run"));
      list.mockClear();

      fireEvent.click(popup.getByRole("button", { name: "Archive" }));

      await waitFor(() => expect(screen.getByTestId("lines-test-location").textContent).not.toContain("/task/"));
      expect(screen.queryByTestId("work-order-split-run")).not.toBeInTheDocument();
      expect(firstCard).not.toBeInTheDocument();
      expect(screen.getByTestId("work-order-card-draft-2")).toBeVisible();
      expect(list).not.toHaveBeenCalled();
    } finally {
      view.unmount();
      liveTaskQueries.enabled = false;
      close.mockRestore();
      list.mockRestore();
      describe.mockRestore();
      artifacts.mockRestore();
    }
  });

  it("keeps the line board without a popup when the permalink is unknown", () => {
    useFactoryWorkOrders.mockReturnValue({ data: REVIEW_CANDIDATE_WORK_ORDERS });
    renderLinesBoard(`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/task/999`);

    expect(screen.getByTestId("lines-detail-page")).toBeInTheDocument();
    expect(screen.queryByTestId("work-order-split-run")).not.toBeInTheDocument();
  });

  it("keeps the current line when a card opens from a second line", async () => {
    useFactoryWorkOrders.mockReturnValue({ data: REVIEW_CANDIDATE_WORK_ORDERS });
    const user = userEvent.setup();
    const board = `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT.toLowerCase()}?lineId=${REFUND_LINE_HOTFIX_ID}`;
    renderLinesBoard(board);

    await user.click(screen.getByRole("button", { name: "Open Add retry handling to webhook delivery" }));

    const location = screen.getByTestId("lines-test-location");
    expect(location).toHaveTextContent(`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT.toLowerCase()}/task/842`);
    expect(location).not.toHaveTextContent("lineId=");

    await user.click(within(screen.getByTestId("work-order-split-run")).getByRole("button", { name: "Close" }));
    await waitFor(() => {
      expect(screen.queryByTestId("work-order-split-run")).not.toBeInTheDocument();
    });
    expect(screen.getByTestId("lines-test-location").textContent).toBe(board);
  });

  it("does not reopen the popup when Back is pressed after Close", async () => {
    useFactoryWorkOrders.mockReturnValue({ data: REVIEW_CANDIDATE_WORK_ORDERS });
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByRole("button", { name: "Open Add retry handling to webhook delivery" }));
    expect(screen.getByTestId("work-order-split-run")).toBeInTheDocument();

    await user.click(within(screen.getByTestId("work-order-split-run")).getByRole("button", { name: "Close" }));
    await waitFor(() => {
      expect(screen.queryByTestId("work-order-split-run")).not.toBeInTheDocument();
    });

    await user.click(screen.getByTestId("lines-test-back"));
    expect(screen.queryByTestId("work-order-split-run")).not.toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`,
    );
  });

  it("redirects to the first board when a missing line id is opened", async () => {
    const user = userEvent.setup();
    const missingLinePath = `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`;
    render(
      <LinesBoardSpecHarness
        path={`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`}
        factory={REFUND_FACTORY}
        navigateTo={missingLinePath}
      />,
    );

    expect(screen.getByTestId("lines-detail-page")).toBeInTheDocument();

    await user.click(screen.getByTestId("lines-test-navigate"));

    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      factoryHomePath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT),
    );
    expect(screen.getByTestId("lines-detail-page")).toBeInTheDocument();
  });

  it("lists the intakes at the head of the Backlog column, without a drawer", () => {
    useFactoryIntakes.mockReturnValue({ data: CONFIGURED_INTAKES });
    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, LANE_BANNERS);

    const backlog = screen.getByTestId("lines-backlog-column");
    expect(within(backlog).getByTestId(`line-intake-source-${GITHUB_ISSUES_INTAKE_ID}`)).toBeInTheDocument();
    expect(within(backlog).getByTestId(`line-intake-source-${SENTRY_INTAKE_ID}`)).toBeInTheDocument();
    expect(within(backlog).getByTestId(`line-intake-source-${PAGERDUTY_INTAKE_ID}`)).toBeInTheDocument();
    expect(screen.queryByTestId("line-intake-drawer")).not.toBeInTheDocument();
    expect(screen.queryByTestId("line-intake-add")).not.toBeInTheDocument();
    expect(screen.queryByTestId("intake-source-settings")).not.toBeInTheDocument();
  });

  it("shows the automations menu on every column and hides lane banners", () => {
    useFactoryIntakes.mockReturnValue({ data: CONFIGURED_INTAKES });
    useFactoryPRFeedbackHandlers.mockReturnValue({
      data: [{ id: "handler-discussion", source: "SOURCE_PULL_REQUEST_DISCUSSION", healthy: true }],
      isPending: false,
    });
    renderLinesBoard();

    const backlog = screen.getByTestId("lines-backlog-column");
    expect(within(backlog).queryByTestId(`line-intake-source-${GITHUB_ISSUES_INTAKE_ID}`)).not.toBeInTheDocument();
    expect(screen.queryByTestId("lines-verify-listener-handler-discussion")).not.toBeInTheDocument();
    expect(screen.queryByTestId("lines-verify-add-pr-feedback")).not.toBeInTheDocument();
    expect(screen.getByTestId(`lines-backlog-automation-rows-row-${GITHUB_ISSUES_INTAKE_ID}`)).toBeInTheDocument();
    expect(screen.getByTestId(`lines-backlog-automation-rows-row-${SENTRY_INTAKE_ID}`)).toBeInTheDocument();
    expect(screen.getByTestId(`lines-backlog-automation-rows-row-${PAGERDUTY_INTAKE_ID}`)).toBeInTheDocument();
    expect(screen.getByTestId("lines-phase-0-automation-rows-row-step-0-app-refund-implementer")).toBeInTheDocument();
    expect(screen.getByTestId("lines-verify-automation-rows-row-handler-discussion")).toBeInTheDocument();
    expect(screen.queryByTestId("lines-done-automations")).not.toBeInTheDocument();
    expect(screen.getByTestId("lines-board-view-menu")).toBeInTheDocument();
  });
});

const customStageFactory = (name = "QA"): FactoriesFactory => ({
  ...REFUND_FACTORY,
  lines: (REFUND_FACTORY.lines ?? []).map((line) =>
    line.id === REFUND_LINE_PLAN_ID
      ? {
          ...line,
          columnColors: { "custom-qa": "blue" },
          stages: [
            { id: "backlog", key: "backlog", name: "Backlog", kind: "STAGE_KIND_BACKLOG" },
            { id: "phase-0", key: "phase-0", name: "Implement", kind: "STAGE_KIND_PHASE", stepIndex: 0 },
            { id: "custom", key: "custom-qa", name, kind: "STAGE_KIND_PHASE" },
            { id: "verify", key: "verify", name: "Verify", kind: "STAGE_KIND_PHASE", autoAdvance: false },
            { id: "done", key: "done", name: "Done", kind: "STAGE_KIND_DONE" },
          ],
        }
      : line,
  ),
});

it.each(["implement", "custom-qa"])("starts a board run without a task in %s", async (columnKey) => {
  await resetLinesBoardMocks();
  const board = { id: "app-board", name: "Workspace check", columnKey, templateId: "custom-verification" };
  const task = { ...board, id: "app-task", name: "Task check" };
  useFactoryAutomations.mockReturnValue({ data: [board, task] });
  const describeAutomation = vi
    .spyOn(apiClient, "factoriesDescribeFactoryCustomAutomation")
    .mockImplementation(async ({ path }) => {
      const automation = path.automationId === board.id ? board : task;
      return {
        data: {
          customAutomation: {
            automation,
            settings: {
              triggers: [
                { startMode: "START_MODE_MANUAL", runContext: automation === board ? ["workspace"] : ["task"] },
              ],
            },
          },
        },
        request: new Request("http://localhost/automation"),
        response: new Response(),
      };
    });
  const runAutomation = vi.spyOn(apiClient, "factoriesRunFactoryCustomAutomation").mockResolvedValue({
    data: { runId: `board-run-${columnKey}` },
    request: new Request("http://localhost/automation/run"),
    response: new Response(),
  });
  try {
    renderLinesBoard(undefined, vi.fn(), customStageFactory());
    const stage = within(screen.getByTestId(`lines-stage-shell-${columnKey === "implement" ? "phase-0" : columnKey}`));
    const expand = stage.queryByRole("button", { name: /Expand automations/ });
    if (expand) await userEvent.click(expand);
    await userEvent.click(await stage.findByRole("button", { name: "Run Workspace check" }));
    expect(stage.queryByRole("button", { name: "Run Task check" })).not.toBeInTheDocument();
    await waitFor(() =>
      expect(runAutomation).toHaveBeenCalledWith(
        expect.objectContaining({
          path: expect.objectContaining({ automationId: board.id }),
          body: {},
        }),
      ),
    );
  } finally {
    describeAutomation.mockRestore();
    runAutomation.mockRestore();
  }
});

describe("LinesPage board stages", () => {
  beforeEach(async () => {
    await resetLinesBoardMocks();
  });
  it("moves a task that passed a custom last stage to Verify", () => {
    const factory = {
      ...REFUND_FACTORY,
      lines: (REFUND_FACTORY.lines ?? []).map((line) =>
        line.id === REFUND_LINE_PLAN_ID
          ? {
              ...line,
              stages: [
                { id: "backlog", key: "backlog", name: "Backlog", kind: "STAGE_KIND_BACKLOG" as const },
                { id: "phase-0", key: "phase-0", name: "Implement", kind: "STAGE_KIND_PHASE" as const, stepIndex: 0 },
                { id: "docs", key: "custom-docs", name: "Update docs", kind: "STAGE_KIND_PHASE" as const },
                { id: "verify", key: "verify", name: "Verify", kind: "STAGE_KIND_PHASE" as const, autoAdvance: false },
                { id: "done", key: "done", name: "Done", kind: "STAGE_KIND_DONE" as const },
              ],
            }
          : line,
      ),
    };
    const lineRef = { id: REFUND_LINE_PLAN_ID, name: "plan-and-implement" };
    useFactoryWorkOrders.mockReturnValue({
      data: [
        {
          id: "wo-docs-passed",
          title: "Docs stage passed",
          state: "STATE_OPEN",
          lineDispatches: [
            {
              id: "dispatch-docs",
              line: lineRef,
              state: "STATE_FINISHED",
              result: "RESULT_PASSED",
              stepExecutions: [
                {
                  id: "exec-implement",
                  step: "Implement",
                  stepIndex: 0,
                  stageKey: "phase-0",
                  state: "STATE_FINISHED",
                  result: "RESULT_PASSED",
                  createdAt: "2026-08-11T12:00:00.000Z",
                },
                {
                  id: "exec-docs",
                  step: "Update Docs",
                  stepIndex: 1,
                  stageKey: "custom-docs",
                  state: "STATE_FINISHED",
                  result: "RESULT_PASSED",
                  createdAt: "2026-08-11T12:10:00.000Z",
                },
              ],
            },
          ],
        },
      ],
    });

    renderLinesBoard(undefined, vi.fn(), factory);

    expect(screen.getByTestId("lines-verify-column")).toHaveTextContent("Docs stage passed");
    expect(screen.getByTestId("lines-custom-stage-custom-docs")).not.toHaveTextContent("Docs stage passed");
  });

  const renameCustomStage = (name: string, titleId = "lines-column-title-custom-qa") => {
    fireEvent.click(screen.getByTestId(titleId));
    const input = screen.getByTestId(`${titleId}-input`);
    fireEvent.change(input, { target: { value: name } });
    fireEvent.keyDown(input, { key: "Enter" });
  };
  it("keeps saved manual custom-stage work runnable after the automation becomes automatic", async () => {
    const automation = {
      id: "app-qa",
      name: "Check QA",
      columnKey: "custom-qa",
      templateId: "custom-verification",
    };
    const describeAutomation = vi.spyOn(apiClient, "factoriesDescribeFactoryCustomAutomation").mockResolvedValue({
      data: {
        customAutomation: {
          automation,
          settings: { startMode: "START_MODE_AUTOMATIC", triggers: [{ startMode: "START_MODE_AUTOMATIC" }] },
        },
      },
      request: new Request("http://localhost/automation"),
      response: new Response(),
    });
    const runAutomation = vi.spyOn(apiClient, "factoriesRunFactoryCustomAutomation").mockResolvedValue({
      data: { runId: "manual-qa-run" },
      request: new Request("http://localhost/automation/run"),
      response: new Response(),
    });
    const order: FactoriesWorkOrder = {
      id: "wo-manual-qa",
      number: "123",
      title: "Review QA",
      state: "STATE_OPEN",
      lineDispatches: [
        {
          id: "dispatch-manual-qa",
          line: { id: REFUND_LINE_PLAN_ID, name: "plan-and-implement" },
          state: "STATE_ACTIVE",
          currentStageKey: "custom-qa",
          steps: [{ appId: automation.id, stageKey: "custom-qa", manualStart: true }],
        },
      ],
    };
    try {
      useFactoryAutomations.mockReturnValue({ data: [automation] });
      useFactoryWorkOrders.mockReturnValue({ data: [order] });
      useWorkOrder.mockReturnValue({ data: order });
      renderLinesBoard(undefined, vi.fn(), customStageFactory());
      await waitFor(() => expect(describeAutomation).toHaveBeenCalled());
      expect(screen.queryByRole("button", { name: "Run automation" })).not.toBeInTheDocument();

      await userEvent.setup().click(screen.getByRole("button", { name: "Open Review QA" }));
      const popup = await screen.findByTestId("work-order-split-run");
      const run = await within(popup).findByRole("button", { name: "Run" });
      expect(run).toBeEnabled();
      await userEvent.setup().click(run);
      await waitFor(() =>
        expect(runAutomation).toHaveBeenCalledWith(
          expect.objectContaining({
            path: { factoryId: PRIMARY_FACTORY_ID, automationId: automation.id },
            body: { workOrderId: order.id },
          }),
        ),
      );
    } finally {
      describeAutomation.mockRestore();
      runAutomation.mockRestore();
    }
  });
  it("opens custom-stage YAML editing without separate enrollment", async () => {
    const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
      Response.json({
        id: "app-qa",
        factory_id: PRIMARY_FACTORY_ID,
        stage: "custom-qa",
        name: "Check QA",
        revision: 1,
        yaml: "apiVersion: v2\nkind: Automation\nname: Check QA\ntriggers:\n  - uses: task_enters_stage\nsteps:\n  - name: Inspect\n    bash: make lint\n",
      }),
    );
    try {
      useFactoryAutomations.mockReturnValue({ data: [{ id: "app-qa", name: "Check QA", columnKey: "custom-qa" }] });
      renderLinesBoard(undefined, vi.fn(), customStageFactory());
      await userEvent
        .setup()
        .click(screen.getByTestId("lines-custom-stage-custom-qa-automation-rows-row-custom-app-qa"));
      expect(await screen.findByTestId("custom-automation-setup-modal")).toBeInTheDocument();
      expect(screen.getByTestId("lines-test-location")).toHaveTextContent("customAutomation=app-qa");
      expect(screen.getByTestId("lines-test-location")).toHaveTextContent("automationColumn=custom-qa");
      expect(updateCanvasVersionMutateAsync).not.toHaveBeenCalled();
      await userEvent.setup().click(await screen.findByRole("button", { name: "Edit YAML" }));
      expect((screen.getByLabelText("Automation YAML") as HTMLTextAreaElement).value).toContain("task_enters_stage");
      await userEvent.setup().click(screen.getByRole("button", { name: "Cancel" }));
      expect(screen.queryByTestId("custom-automation-setup-modal")).not.toBeInTheDocument();
      expect(fetch.mock.calls.every(([, init]) => !init?.method)).toBe(true);
    } finally {
      fetch.mockRestore();
    }
  });
  const editStages = async () => {
    const user = userEvent.setup();
    await user.click(screen.getByTestId("lines-board-view-menu"));
    await user.click(screen.getByRole("menuitem", { name: "Edit stages" }));
  };

  it.each(["drag", "keyboard"])("moves a custom card to Verify with %s and discards placement", async (interaction) => {
    useFactoryAutomations.mockReturnValue({ data: [{ id: "app-qa", name: "Check QA", columnKey: "custom-qa" }] });
    const user = userEvent.setup();
    renderLinesBoard(undefined, vi.fn(), customStageFactory());
    await editStages();
    const handle = within(screen.getByTestId("lines-stage-shell-custom-qa")).getByRole("button", {
      name: "Move Check QA",
    });
    if (interaction === "drag") {
      fireEvent.dragStart(handle, { dataTransfer: new DataTransfer() });
      fireEvent.drop(screen.getByTestId("lines-stage-shell-verify"));
      fireEvent.dragEnd(handle);
    } else {
      fireEvent.keyDown(handle, { key: "ArrowRight" });
    }
    const moved = within(screen.getByTestId("lines-stage-shell-verify")).getByRole("button", { name: "Move Check QA" });
    if (interaction === "keyboard") expect(moved).toHaveFocus();
    await user.click(screen.getByRole("button", { name: "Discard" }));
    await user.click(
      within(screen.getByTestId("discard-line-stages-dialog")).getByRole("button", { name: "Discard changes" }),
    );
    expect(within(screen.getByTestId("lines-stage-shell-custom-qa")).getByText("Check QA")).toBeInTheDocument();
    expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();
  });

  it("rejects agent drops and keyboard moves into Backlog", async () => {
    renderLinesBoard(undefined, vi.fn(), customStageFactory());
    await editStages();
    const source = within(screen.getByTestId("lines-stage-shell-phase-0"));
    const handle = source.getByRole("button", { name: /^Move / });
    fireEvent.keyDown(handle, { key: "ArrowLeft" });
    fireEvent.dragStart(handle, { dataTransfer: new DataTransfer() });
    fireEvent.drop(screen.getByTestId("lines-stage-shell-backlog"));
    fireEvent.dragEnd(handle);
    expect(source.getByRole("button", { name: /^Move / })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Save changes" })).not.toBeInTheDocument();
  });

  it("edits and saves stage auto-advance settings", async () => {
    const user = userEvent.setup();
    const factory = customStageFactory();
    const selectedLine = factory.lines?.find((line) => line.id === REFUND_LINE_PLAN_ID);
    updateFactoryLineMutateAsync.mockResolvedValueOnce({
      ...selectedLine,
      stages: selectedLine?.stages?.map((stage) =>
        stage.key === "custom-qa" ? { ...stage, autoAdvance: false } : stage,
      ),
    });
    renderLinesBoard(undefined, vi.fn(), factory);

    await editStages();
    expect(screen.getByRole("switch", { name: "Auto-advance Implement" })).toBeChecked();
    expect(screen.getByRole("switch", { name: "Auto-advance QA" })).toBeChecked();
    expect(screen.getByRole("switch", { name: "Auto-advance Verify" })).not.toBeChecked();
    expect(screen.queryByRole("switch", { name: "Auto-advance Backlog" })).not.toBeInTheDocument();
    expect(screen.queryByRole("switch", { name: "Auto-advance Done" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("switch", { name: "Auto-advance QA" }));
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    const dialog = screen.getByTestId("save-line-stages-dialog");
    expect(within(dialog).getByTestId("save-line-stages-summary")).toHaveTextContent("Disable auto-advance: QA");
    await user.click(within(dialog).getByRole("button", { name: "Save changes" }));

    const savedStages = updateFactoryLineMutateAsync.mock.calls[0][0].stageConfiguration.stages;
    expect(savedStages.find((stage: FactoryLineStage) => stage.key === "custom-qa")?.autoAdvance).toBe(false);
  });

  it("saves only the custom name and uses the refreshed line after remount", async () => {
    const factory = customStageFactory();
    const savedFactory = customStageFactory("Quality review");
    updateFactoryLineMutateAsync.mockResolvedValueOnce(
      savedFactory.lines?.find((line) => line.id === REFUND_LINE_PLAN_ID),
    );
    const view = renderLinesBoard(undefined, vi.fn(), factory);
    renameCustomStage("  Quality review  ");
    await waitFor(() => expect(updateFactoryLineMutateAsync).toHaveBeenCalledTimes(1));
    expect(updateFactoryLineMutateAsync.mock.calls[0][0]).toEqual({
      lineId: REFUND_LINE_PLAN_ID,
      stageConfiguration: { stages: savedFactory.lines?.find((line) => line.id === REFUND_LINE_PLAN_ID)?.stages },
    });
    view.rerender(<LinesBoardSpecHarness factory={savedFactory} />);
    expect(screen.getByTestId("lines-column-title-custom-qa")).toHaveTextContent("Quality review");
    view.unmount();
    renderLinesBoard(undefined, vi.fn(), savedFactory);
    expect(screen.getByTestId("lines-column-title-custom-qa")).toHaveTextContent("Quality review");
  });

  it("explains automation deletion before saving and cancels or discards without saving", async () => {
    const user = userEvent.setup();
    useFactoryAutomations.mockReturnValue({ data: [{ id: "app-qa", name: "Check QA", columnKey: "custom-qa" }] });
    renderLinesBoard(undefined, vi.fn(), customStageFactory());
    await editStages();
    await user.click(screen.getByRole("button", { name: "Delete QA" }));
    expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    const dialog = screen.getByTestId("save-line-stages-dialog");
    expect(dialog).toHaveTextContent(
      "Saving a stage deletion deletes its execution automations and requests cancellation of unfinished runs.",
    );
    expect(dialog).toHaveTextContent("Automations that execute in a retained stage stay in the workspace.");
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Discard" }));
    await user.click(
      within(screen.getByTestId("discard-line-stages-dialog")).getByRole("button", { name: "Discard changes" }),
    );
    expect(screen.getByTestId("lines-custom-stage-custom-qa-automation-rows-row-custom-app-qa")).toHaveTextContent(
      "Check QA",
    );
    expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();
  });

  it("keeps renames in the draft, clears reverted changes, and discards without saving", async () => {
    const user = userEvent.setup();
    renderLinesBoard(undefined, vi.fn(), customStageFactory());
    await editStages();
    renameCustomStage("Quality review");
    expect(screen.getByRole("button", { name: "Save changes" })).toBeEnabled();
    renameCustomStage("QA");
    expect(screen.queryByRole("button", { name: "Save changes" })).not.toBeInTheDocument();
    renameCustomStage("Quality review");
    fireEvent.click(screen.getByTestId("lines-column-title-custom-qa"));
    fireEvent.keyDown(screen.getByTestId("lines-column-title-custom-qa-input"), { key: "Escape" });
    expect(screen.queryByTestId("discard-line-stages-dialog")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Discard" }));
    await user.click(
      within(screen.getByTestId("discard-line-stages-dialog")).getByRole("button", { name: "Discard changes" }),
    );
    expect(screen.getByTestId("lines-column-title-custom-qa")).toHaveTextContent("QA");
    expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();
  });

  it.each([false, true])("saves a custom stage rename with pending card move: %s", async (moveCard) => {
    const user = userEvent.setup();
    const savedFactory = customStageFactory("Quality review");
    updateFactoryLineMutateAsync.mockResolvedValueOnce(
      savedFactory.lines?.find((line) => line.id === REFUND_LINE_PLAN_ID),
    );
    const view = renderLinesBoard(undefined, vi.fn(), customStageFactory());
    await editStages();
    if (moveCard) {
      const source = within(screen.getByTestId("lines-stage-shell-phase-0"));
      fireEvent.keyDown(source.getByRole("button", { name: /^Move / }), { key: "ArrowRight" });
    }
    renameCustomStage("Quality review");
    expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    const dialog = screen.getByTestId("save-line-stages-dialog");
    expect(within(dialog).getByTestId("save-line-stages-summary")).toHaveTextContent("QA → Quality review");
    await user.click(within(dialog).getByRole("button", { name: "Save changes" }));
    await waitFor(() => expect(screen.queryByTestId("line-stage-edit-toolbar")).not.toBeInTheDocument());
    expect(updateFactoryLineMutateAsync.mock.calls[0][0].stageConfiguration.stages).toEqual(
      savedFactory.lines?.find((line) => line.id === REFUND_LINE_PLAN_ID)?.stages,
    );
    if (moveCard) {
      expect(updateFactoryLineMutateAsync.mock.calls[0][0].stageConfiguration.automationMoves).toEqual([
        expect.objectContaining({
          type: "agent-step",
          executionKey: "phase-0",
          sourceKey: "phase-0",
          destinationKey: "custom-qa",
        }),
      ]);
    }
    view.rerender(<LinesBoardSpecHarness factory={savedFactory} />);
    expect(screen.getByTestId("lines-column-title-custom-qa")).toHaveTextContent("Quality review");
  });

  it.each(["   ", "x".repeat(65), "vErIfY"])("rejects an invalid custom stage name: %s", (name) => {
    renderLinesBoard(undefined, vi.fn(), customStageFactory());
    renameCustomStage(name);
    expect(screen.getByRole("alert")).toBeInTheDocument();
    expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();
    fireEvent.keyDown(screen.getByTestId("lines-column-title-custom-qa-input"), { key: "Escape" });
    expect(screen.getByTestId("lines-column-title-custom-qa")).toHaveTextContent("QA");
  });

  it("disables custom title editing without update permission", () => {
    permissions.canUpdateFactories = false;
    renderLinesBoard(undefined, vi.fn(), customStageFactory());
    const title = screen.getByTestId("lines-column-title-custom-qa");
    fireEvent.click(title);
    fireEvent.keyDown(title, { key: "Enter" });
    expect(screen.queryByTestId("lines-column-title-custom-qa-input")).not.toBeInTheDocument();
    expect(title).not.toHaveAttribute("tabindex");
  });

  it("prevents overlapping renames and retains the saved name on failure", async () => {
    const { showErrorToast } = await import("@/lib/toast");
    vi.mocked(showErrorToast).mockClear();
    let rejectSave!: (error: Error) => void;
    updateFactoryLineMutateAsync.mockImplementationOnce(
      () =>
        new Promise((_, reject) => {
          rejectSave = reject;
        }),
    );
    renderLinesBoard(undefined, vi.fn(), customStageFactory());
    const title = screen.getByTestId("lines-column-title-custom-qa");
    fireEvent.keyDown(title, { key: "Enter" });
    const input = screen.getByTestId("lines-column-title-custom-qa-input");
    fireEvent.change(input, { target: { value: "QA" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();
    renameCustomStage("Quality review");
    fireEvent.click(title);
    expect(screen.queryByTestId("lines-column-title-custom-qa-input")).not.toBeInTheDocument();
    await act(async () => rejectSave(new Error("Save failed")));
    expect(title).toHaveTextContent("QA");
    expect(showErrorToast).toHaveBeenCalledWith("Save failed Try again.");
    expect(updateFactoryLineMutateAsync).toHaveBeenCalledTimes(1);
  });

  it("edits saved custom stages without opt-in", async () => {
    const user = userEvent.setup();
    const factory = {
      ...REFUND_FACTORY,
      lines: (REFUND_FACTORY.lines ?? []).map((line) =>
        line.id === REFUND_LINE_PLAN_ID
          ? {
              ...line,
              stages: [
                { id: "backlog", key: "backlog", name: "Incoming", kind: "STAGE_KIND_BACKLOG" as const },
                {
                  id: "phase-0",
                  key: "phase-0",
                  name: "Implement",
                  kind: "STAGE_KIND_PHASE" as const,
                  stepIndex: 0,
                },
                { id: "custom", key: "custom-qa", name: "QA", kind: "STAGE_KIND_PHASE" as const },
                {
                  id: "phase-1",
                  key: "phase-1",
                  name: "Verify changes",
                  kind: "STAGE_KIND_PHASE" as const,
                  stepIndex: 1,
                },
                {
                  id: "phase-2",
                  key: "phase-2",
                  name: "Removed step",
                  kind: "STAGE_KIND_PHASE" as const,
                  stepIndex: 2,
                },
                { id: "verify", key: "verify", name: "Check", kind: "STAGE_KIND_PHASE" as const, autoAdvance: false },
                { id: "done", key: "done", name: "Shipped", kind: "STAGE_KIND_DONE" as const },
              ],
            }
          : line,
      ),
    };

    const selectedLine = factory.lines?.find((line) => line.id === REFUND_LINE_PLAN_ID);
    updateFactoryLineMutateAsync.mockResolvedValueOnce({
      ...selectedLine,
      stages: [
        ...(selectedLine?.stages?.slice(0, -1) ?? []),
        {
          id: "custom-deploy",
          key: "custom-deploy",
          name: "Deploy to prod",
          kind: "STAGE_KIND_PHASE" as const,
        },
        ...(selectedLine?.stages?.slice(-1) ?? []),
      ],
    });
    renderLinesBoard(undefined, vi.fn(), factory);
    await user.click(screen.getByTestId("lines-board-view-menu"));
    await user.click(screen.getByRole("menuitem", { name: "Edit stages" }));
    await user.click(screen.getByRole("button", { name: "Add stage" }));
    const addDialog = screen.getByTestId("add-line-stage-dialog");
    await user.type(within(addDialog).getByRole("textbox", { name: "Name" }), "Deploy");
    await user.click(within(addDialog).getByRole("button", { name: "Add stage" }));

    const draftLane = screen.getByRole("region", { name: "Deploy" });
    expect(screen.getByRole("switch", { name: "Auto-advance Deploy" })).toBeChecked();
    const draftTitle = within(draftLane).getByTestId(/^lines-column-title-new-/);
    const draftTitleId = draftTitle.getAttribute("data-testid")!;
    renameCustomStage("Deploy to prod", draftTitleId);
    expect(draftLane).toHaveAccessibleName("Deploy to prod");
    expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    const saveDialog = screen.getByTestId("save-line-stages-dialog");
    expect(within(saveDialog).getByTestId("save-line-stages-summary")).toHaveTextContent("Deploy to prod");
    await user.click(within(saveDialog).getByRole("button", { name: "Save changes" }));

    expect(await screen.findByTestId("custom-automation-setup-modal")).toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent("customAutomation=new");
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent("automationColumn=custom-deploy");
    const savedStages = updateFactoryLineMutateAsync.mock.calls[0][0].stageConfiguration.stages;
    expect(savedStages.at(-2)).toMatchObject({
      id: "",
      name: "Deploy to prod",
      kind: "STAGE_KIND_PHASE",
      autoAdvance: true,
    });
    expect(screen.queryByTestId("line-stage-edit-toolbar")).not.toBeInTheDocument();
  });

  it("hides stage mutations without factory update permission", async () => {
    permissions.canUpdateFactories = false;
    const user = userEvent.setup();
    renderLinesBoard();

    expect(screen.queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("lines-stage-reorder-phase-0")).not.toBeInTheDocument();
    await user.click(screen.getByTestId("lines-board-view-menu"));
    expect(screen.queryByRole("menuitem", { name: "Edit stages" })).not.toBeInTheDocument();
    await user.keyboard("{Escape}");
    await user.click(screen.getByTestId("lines-phase-menu-0"));
    expect(screen.queryByTestId("lines-phase-menu-0-delete-stage")).not.toBeInTheDocument();
  });

  it("uses a persisted stage name after the line refreshes", async () => {
    const user = userEvent.setup();
    const factoryWithStageName = (name: string): FactoriesFactory => ({
      ...REFUND_FACTORY,
      lines: (REFUND_FACTORY.lines ?? []).map((line) =>
        line.id === REFUND_LINE_PLAN_ID
          ? {
              ...line,
              stages: [
                { id: "backlog", key: "backlog", name: "Backlog", kind: "STAGE_KIND_BACKLOG" as const },
                {
                  id: "phase-0",
                  key: "phase-0",
                  name,
                  kind: "STAGE_KIND_PHASE" as const,
                  stepIndex: 0,
                },
                {
                  id: "phase-1",
                  key: "phase-1",
                  name: "Verify changes",
                  kind: "STAGE_KIND_PHASE" as const,
                  stepIndex: 1,
                },
                { id: "verify", key: "verify", name: "Verify", kind: "STAGE_KIND_PHASE" as const, autoAdvance: false },
                { id: "done", key: "done", name: "Done", kind: "STAGE_KIND_DONE" as const },
              ],
            }
          : line,
      ),
    });
    const path = `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`;
    const view = renderLinesBoard(path, vi.fn(), factoryWithStageName("Implement"));

    await user.click(screen.getByTestId("lines-column-title-phase-0"));
    const input = await screen.findByTestId("lines-column-title-phase-0-input");
    await user.clear(input);
    await user.type(input, "Temporary name");
    await user.keyboard("{Enter}");
    expect(screen.getByTestId("lines-column-title-phase-0")).toHaveTextContent("Temporary name");

    view.rerender(<LinesBoardSpecHarness path={path} factory={factoryWithStageName("Saved name")} />);

    expect(screen.getByTestId("lines-column-title-phase-0")).toHaveTextContent("Saved name");
  });
});

describe("LinesPage board automations", () => {
  beforeEach(async () => {
    await resetLinesBoardMocks();
  });

  it.each([
    { columnKey: "verify", templateId: "risk-score", cardId: "risk-score-moved-app", sourceKey: "verify" },
    { columnKey: "implement", cardId: "custom-moved-app", sourceKey: "phase-0" },
    { columnKey: "custom-source", cardId: "custom-moved-app", sourceKey: "custom-source" },
  ])(
    "shows a moved $columnKey workspace card on a line without its source stage",
    ({ columnKey, templateId, cardId, sourceKey }) => {
      const destinationKey = columnKey === "custom-source" ? "custom-target" : "backlog";
      useFactoryAutomations.mockReturnValue({
        data: [
          { id: "moved-app", name: "Moved automation", columnKey, templateId, displayColumnKey: destinationKey },
          { id: "unmoved-app", name: "Unmoved automation", columnKey, templateId },
        ],
      });
      const factory: FactoriesFactory = {
        ...REFUND_FACTORY,
        lines: (REFUND_FACTORY.lines ?? []).map((line) => ({
          ...line,
          stages: [
            { id: "backlog", key: "backlog", name: "Backlog", kind: "STAGE_KIND_BACKLOG" },
            { id: "phase-1", key: "phase-1", name: "Check", kind: "STAGE_KIND_PHASE", stepIndex: 1 },
            { id: "custom-target", key: "custom-target", name: "QA", kind: "STAGE_KIND_PHASE" },
            { id: "done", key: "done", name: "Done", kind: "STAGE_KIND_DONE" },
          ],
        })),
      };
      renderLinesBoard(undefined, vi.fn(), factory);

      expect(screen.queryByTestId(`lines-stage-shell-${sourceKey}`)).not.toBeInTheDocument();
      const destinationTestId = destinationKey === "backlog" ? "lines-backlog" : `lines-custom-stage-${destinationKey}`;
      expect(
        within(screen.getByTestId(`lines-stage-shell-${destinationKey}`)).getByTestId(
          `${destinationTestId}-automation-rows-row-${cardId}`,
        ),
      ).toBeInTheDocument();
      expect(screen.queryByText("Unmoved automation")).not.toBeInTheDocument();
    },
  );

  it("puts backlog automations before the create plus and column menu", () => {
    useFactoryIntakes.mockReturnValue({ data: [GITHUB_ISSUES_INTAKE] });
    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, ICON_VIEW);

    const backlog = screen.getByTestId("lines-backlog-column");
    const automations = within(backlog).getByTestId("lines-backlog-automations");
    const create = within(backlog).getByTestId("lines-backlog-create");
    const menu = within(backlog).getByTestId("lines-backlog-menu");

    expect(automations.compareDocumentPosition(create) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(create.compareDocumentPosition(menu) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("opens intake settings on the first tab when an automation icon is clicked", async () => {
    useFactoryIntakes.mockReturnValue({ data: [GITHUB_ISSUES_INTAKE] });
    const user = userEvent.setup();
    renderLinesBoard(`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`);

    await user.click(screen.getByTestId(`lines-backlog-automation-rows-row-${GITHUB_ISSUES_INTAKE_ID}`));

    expect(screen.queryByTestId("column-automations-popup")).not.toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(`intake=1&intakeId=${GITHUB_ISSUES_INTAKE_ID}`);
    expect(screen.getByTestId("lines-test-location")).not.toHaveTextContent("settings=automation");
    expect(screen.getByTestId("intake-source-settings")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "General" })).toHaveAttribute("data-state", "active");
  });

  it("opens supported Implement settings from the phase automation row", async () => {
    enabledExperimentalFeatures.add(FEATURE_WORKSPACE_SKILLS);
    useFactoryAutomations.mockReturnValue({ data: [{ id: "app-refund-implementer", name: "Implement" }] });
    const user = userEvent.setup();
    renderLinesBoard(`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`);

    await user.click(screen.getByTestId("lines-phase-0-automation-rows-row-step-0-app-refund-implementer"));

    expect(screen.queryByTestId("column-automations-popup")).not.toBeInTheDocument();
    const location = screen.getByTestId("lines-test-location");
    expect(location).toHaveTextContent(
      factoryColumnAutomationViewPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT, "app-refund-implementer"),
    );
    expect(location).not.toHaveTextContent("/apps/");
    expect(location).not.toHaveTextContent("configure=1");
    expect(screen.queryByTestId("column-automation-view")).not.toBeInTheDocument();
    expect(screen.queryByTestId("column-automation-view-tab-agent")).not.toBeInTheDocument();
    expect(screen.queryByTestId("column-automation-view-tab-general")).not.toBeInTheDocument();
    const dialog = screen.getByTestId("merge-confidence-config");
    expect(within(dialog).getByRole("heading", { name: "Implement" })).toBeInTheDocument();
    expect(within(dialog).queryByTestId("merge-confidence-config-canvas")).not.toBeInTheDocument();
    expect(within(dialog).getByTestId("implement-settings-save")).toBeInTheDocument();
    expect(within(dialog).getByTestId("merge-confidence-config-tab-automation")).toHaveAttribute(
      "data-state",
      "active",
    );
    expect(within(dialog).getByTestId("merge-confidence-config-tab-runs")).toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: "Agent" })).not.toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: "General" })).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Edit automation" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Save Agent" })).not.toBeInTheDocument();
    expect(within(dialog).getByRole("spinbutton", { name: "Maximum simultaneous runs" })).toHaveValue(5);
    expect(within(dialog).queryByText("MCP servers")).not.toBeInTheDocument();
    expect(within(dialog).queryByText("Skills")).not.toBeInTheDocument();
  });

  it("opens Planning settings from the Task analysis row", async () => {
    useFactoryAutomations.mockReturnValue({ data: [{ id: "app-refund-backlog", name: "Ingest" }] });
    const user = userEvent.setup();
    renderLinesBoard(`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`);

    await user.click(screen.getByTestId("lines-backlog-automation-rows-row-analysis-app-refund-backlog"));

    expect(screen.queryByTestId("column-automations-popup")).not.toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      factoryPlanningPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT),
    );
    expect(screen.getByTestId("planning-settings")).toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).not.toHaveTextContent("configure=1");
  });

  it("opens Planning settings from the Task analysis row before setup is confirmed", async () => {
    useFactoryAutomations.mockReturnValue({ data: [{ id: "app-refund-backlog", name: "Ingest" }] });
    const user = userEvent.setup();
    renderLinesBoard(`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`, vi.fn(), PLANNING_OPEN_FACTORY);

    await user.click(screen.getByTestId("lines-backlog-automation-rows-row-analysis-app-refund-backlog"));

    expect(screen.queryByTestId("planning-setup")).not.toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      factoryPlanningPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT),
    );
    expect(screen.getByTestId("planning-settings")).toBeInTheDocument();
  });

  it("opens the phase automation view from the header icon", async () => {
    useFactoryAutomations.mockReturnValue({ data: [{ id: "app-refund-implementer", name: "Implement" }] });
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-phase-0-automation-rows-row-step-0-app-refund-implementer"));

    expect(screen.queryByTestId("column-automations-popup")).not.toBeInTheDocument();
    expect(screen.getByTestId("merge-confidence-config")).toBeInTheDocument();
    expect(screen.queryByTestId("column-automation-view")).not.toBeInTheDocument();
  });

  it("shows Add automation on Implement without opt-in", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    const phaseMenus = screen.getAllByTestId(/lines-phase-menu-\d+$/);
    expect(phaseMenus.length).toBeGreaterThan(0);
    for (const [index, menu] of phaseMenus.entries()) {
      await user.click(menu);
      if (index === 0) {
        expect(screen.getByRole("menuitem", { name: "Add automation" })).toBeInTheDocument();
      } else {
        expect(screen.queryByRole("menuitem", { name: "Add automation" })).not.toBeInTheDocument();
      }
      await user.keyboard("{Escape}");
    }
  });

  it("opens verify and done automations from the header icons", async () => {
    useFactoryPRFeedbackHandlers.mockReturnValue({
      data: [{ id: "handler-discussion", source: "SOURCE_PULL_REQUEST_DISCUSSION", healthy: true }],
      isPending: false,
    });
    useFactoryAutomations.mockReturnValue({ data: [{ id: "app-pr-closure", name: "PR Closure" }] });
    const user = userEvent.setup();
    const { unmount } = renderLinesBoard();

    await user.click(screen.getByTestId("lines-verify-automation-rows-row-handler-discussion"));
    expect(screen.queryByTestId("column-automations-popup")).not.toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      factoryPRFeedbackPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT, undefined, "handler-discussion"),
    );

    unmount();
    renderLinesBoard();
    await user.click(screen.getByTestId("lines-done-automation-rows-row-closure-app-pr-closure"));
    expect(screen.queryByTestId("column-automations-popup")).not.toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      factoryColumnAutomationViewPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT, "app-pr-closure"),
    );
  });

  it("names each Verify listener from its source", async () => {
    useFactoryPRFeedbackHandlers.mockReturnValue({
      data: [
        { id: "handler-discussion", source: "SOURCE_PULL_REQUEST_DISCUSSION", healthy: true },
        { id: "handler-checks", source: "SOURCE_PULL_REQUEST_CHECKS", healthy: true },
      ],
      isPending: false,
    });
    const user = userEvent.setup();
    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, LANE_BANNERS);

    const verify = screen.getByTestId("lines-verify-column");
    expect(within(verify).getByTestId("lines-verify-listener-handler-discussion")).toHaveTextContent(
      "Listening to pull request comments",
    );
    expect(within(verify).getByTestId("lines-verify-listener-handler-checks")).toHaveTextContent(
      "Monitoring pull request checks",
    );

    await user.click(within(verify).getByTestId("lines-verify-listener-handler-checks"));

    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT.toLowerCase()}?prFeedback=1&prFeedbackHandler=handler-checks`,
    );
  });

  it("opens the source picker from the Verify column header", async () => {
    const user = userEvent.setup();
    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, LANE_BANNERS);

    expect(screen.queryByTestId("lines-verify-listener-pr-feedback")).not.toBeInTheDocument();
    const verify = screen.getByTestId("lines-verify-column");
    const add = within(verify).getByTestId("lines-verify-add-pr-feedback");
    const menu = within(verify).getByTestId("lines-verify-menu");
    expect(add.closest("[data-testid='lines-verify-listeners']")).toBeNull();
    expect(add.compareDocumentPosition(menu) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    await user.click(add);
    expect(screen.getByTestId("add-pr-feedback-picker")).toBeInTheDocument();
    expect(screen.getByTestId("add-pr-feedback-template-discussion")).toHaveTextContent("Pull request discussion");
    expect(screen.getByTestId("add-pr-feedback-template-checks")).toHaveTextContent("Pull request checks");
  });

  it("opens the checks setup page from the Verify picker", async () => {
    const user = userEvent.setup();
    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, LANE_BANNERS);

    await user.click(screen.getByTestId("lines-verify-add-pr-feedback"));
    await user.click(screen.getByTestId("add-pr-feedback-template-checks"));

    expect(screen.getByTestId("checks-pr-feedback-setup")).toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      factoryPRFeedbackSetupPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT, "checks"),
    );
    expect(createFactoryPRFeedbackHandler).not.toHaveBeenCalled();
  });

  it("opens the comments setup page instead of creating the handler immediately", async () => {
    const user = userEvent.setup();
    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, LANE_BANNERS);

    await user.click(screen.getByTestId("lines-verify-add-pr-feedback"));
    await user.click(screen.getByTestId("add-pr-feedback-template-discussion"));

    expect(screen.getByTestId("discussion-pr-feedback-setup")).toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      factoryPRFeedbackSetupPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT, "comments"),
    );
    expect(createFactoryPRFeedbackHandler).not.toHaveBeenCalled();
  });
});

describe("LinesPage next steps", () => {
  beforeEach(async () => {
    await resetLinesBoardMocks();
  });

  it("shows comments as open after onboarding", () => {
    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, LANE_BANNERS);

    expect(screen.getByTestId("workspace-next-steps")).toHaveTextContent(
      "How should pull request comments be handled?",
    );
    expect(screen.queryByTestId("workspace-next-steps-progress")).not.toBeInTheDocument();
    expect(screen.getByTestId("workspace-next-steps")).not.toHaveTextContent("2/4");
    expect(screen.getByTestId("workspace-next-steps")).not.toHaveTextContent("3/4");
    expect(screen.getByTestId("workspace-next-steps")).toHaveTextContent(
      "SuperPlane can implement tasks and open pull requests, but pull request reviews are not handled yet.",
    );
    expect(screen.getByTestId("workspace-next-step-cta-pr-comments-handler")).toHaveTextContent("Configure");
    expect(screen.queryByTestId("workspace-next-step-later")).not.toBeInTheDocument();
  });

  it("shows status checks after the comments handler is configured", () => {
    useFactoryPRFeedbackHandlers.mockReturnValue({
      data: [{ id: "handler-discussion", source: "SOURCE_PULL_REQUEST_DISCUSSION", healthy: true }],
      isPending: false,
    });
    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, LANE_BANNERS);

    expect(screen.getByTestId("workspace-next-steps")).toHaveTextContent(
      "How should failing status checks be handled?",
    );
    expect(screen.queryByTestId("workspace-next-steps-progress")).not.toBeInTheDocument();
    expect(screen.getByTestId("workspace-next-steps")).not.toHaveTextContent("2/4");
    expect(screen.getByTestId("workspace-next-steps")).not.toHaveTextContent("3/4");
    expect(screen.getByTestId("workspace-next-step-cta-pr-checks-handler")).toHaveTextContent("Configure");
    expect(screen.getByTestId("workspace-next-step-later")).toHaveTextContent("Later");
  });

  it("moves the status-checks banner into a header badge when the user chooses Later", async () => {
    useFactoryPRFeedbackHandlers.mockReturnValue({
      data: [{ id: "handler-discussion", source: "SOURCE_PULL_REQUEST_DISCUSSION", healthy: true }],
    });
    const user = userEvent.setup();
    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, LANE_BANNERS);

    await user.click(screen.getByTestId("workspace-next-step-later"));

    expect(screen.queryByTestId("workspace-next-steps")).not.toBeInTheDocument();
    const restore = screen.getByTestId("workspace-next-steps-restore");
    expect(screen.queryByTestId("workspace-next-steps-progress")).not.toBeInTheDocument();
    expect(restore).not.toHaveTextContent("2/4");
    expect(restore).not.toHaveTextContent("3/4");
    expect(restore).toHaveTextContent("Configure status checks");
    expect(screen.getByTestId("lines-detail-header")).toContainElement(restore);
    const trial = screen.queryByTestId("hosted-credit-header-kicker");
    if (trial) {
      expect(trial.compareDocumentPosition(restore) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    }

    await user.click(restore);

    expect(screen.getByTestId("workspace-next-steps")).toHaveTextContent(
      "How should failing status checks be handled?",
    );
    expect(screen.queryByTestId("workspace-next-steps-restore")).not.toBeInTheDocument();
  });

  it("keeps the deferred status-checks badge after a reload", async () => {
    useFactoryPRFeedbackHandlers.mockReturnValue({
      data: [{ id: "handler-discussion", source: "SOURCE_PULL_REQUEST_DISCUSSION", healthy: true }],
    });
    const user = userEvent.setup();
    const { unmount } = renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, LANE_BANNERS);
    await user.click(screen.getByTestId("workspace-next-step-later"));
    expect(screen.queryByTestId("workspace-next-steps-progress")).not.toBeInTheDocument();
    expect(screen.getByTestId("workspace-next-steps-restore")).not.toHaveTextContent("2/4");
    expect(screen.getByTestId("workspace-next-steps-restore")).not.toHaveTextContent("3/4");
    expect(screen.getByTestId("workspace-next-steps-restore")).toHaveTextContent("Configure status checks");
    unmount();

    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, LANE_BANNERS);

    expect(screen.queryByTestId("workspace-next-steps")).not.toBeInTheDocument();
    expect(screen.queryByTestId("workspace-next-steps-progress")).not.toBeInTheDocument();
    expect(screen.getByTestId("workspace-next-steps-restore")).not.toHaveTextContent("2/4");
    expect(screen.getByTestId("workspace-next-steps-restore")).not.toHaveTextContent("3/4");
    expect(screen.getByTestId("workspace-next-steps-restore")).toHaveTextContent("Configure status checks");
  });

  it("keeps next steps hidden while PR feedback handlers load", () => {
    useFactoryPRFeedbackHandlers.mockReturnValue({ data: [], isPending: true });
    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, LANE_BANNERS);

    expect(screen.queryByTestId("workspace-next-steps")).not.toBeInTheDocument();
    expect(screen.queryByTestId("workspace-next-steps-restore")).not.toBeInTheDocument();
  });

  it("keeps next steps hidden when PR feedback handlers fail to load", () => {
    useFactoryPRFeedbackHandlers.mockReturnValue({ isPending: false, isError: true });
    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, LANE_BANNERS);

    expect(screen.queryByTestId("workspace-next-steps")).not.toBeInTheDocument();
    expect(screen.queryByTestId("workspace-next-steps-restore")).not.toBeInTheDocument();
  });

  it("hides next steps when both handlers are configured", () => {
    useFactoryPRFeedbackHandlers.mockReturnValue({
      data: [
        { id: "handler-discussion", source: "SOURCE_PULL_REQUEST_DISCUSSION", healthy: true },
        { id: "handler-checks", source: "SOURCE_PULL_REQUEST_CHECKS", healthy: true },
      ],
    });
    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, LANE_BANNERS);

    expect(screen.queryByTestId("workspace-next-steps")).not.toBeInTheDocument();
  });

  it("opens the comments setup page from the next-step CTA", async () => {
    const user = userEvent.setup();
    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, LANE_BANNERS);

    await user.click(screen.getByTestId("workspace-next-step-cta-pr-comments-handler"));

    expect(screen.getByTestId("discussion-pr-feedback-setup")).toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      factoryPRFeedbackSetupPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT, "comments"),
    );
    expect(createFactoryPRFeedbackHandler).not.toHaveBeenCalled();
  });

  it("opens the status-checks setup page from the next-step CTA", async () => {
    useFactoryPRFeedbackHandlers.mockReturnValue({
      data: [{ id: "handler-discussion", source: "SOURCE_PULL_REQUEST_DISCUSSION", healthy: true }],
    });
    const user = userEvent.setup();
    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, LANE_BANNERS);

    await user.click(screen.getByTestId("workspace-next-step-cta-pr-checks-handler"));

    expect(screen.getByTestId("checks-pr-feedback-setup")).toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      factoryPRFeedbackSetupPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT, "checks"),
    );
    expect(createFactoryPRFeedbackHandler).not.toHaveBeenCalled();
  });
});

describe("LinesPage board extras", () => {
  beforeEach(async () => {
    await resetLinesBoardMocks();
  });

  it("offers Add automation on Backlog, Verify, and Done", async () => {
    useFactoryPRFeedbackHandlers.mockReturnValue({
      data: [{ id: "handler-discussion", source: "SOURCE_PULL_REQUEST_DISCUSSION", healthy: true }],
      isPending: false,
    });
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-backlog-menu"));
    expect(screen.getByRole("menuitem", { name: "Add automation" })).toBeInTheDocument();
    await user.keyboard("{Escape}");

    await user.click(screen.getByTestId("lines-verify-menu"));
    expect(screen.getByRole("menuitem", { name: "Add automation" })).toBeInTheDocument();
    await user.keyboard("{Escape}");

    await user.click(screen.getByTestId("lines-done-menu"));
    expect(screen.getByRole("menuitem", { name: "Add automation" })).toBeInTheDocument();
  });

  it("opens the Verify catalog without opt-in", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    expect(screen.queryByTestId("lines-verify-add-pr-feedback")).not.toBeInTheDocument();
    await user.click(screen.getByTestId("lines-verify-menu"));
    await user.click(screen.getByTestId("lines-verify-menu-add-automation"));

    expect(screen.getByTestId("add-column-automation-picker")).toBeInTheDocument();
    expect(screen.getByTestId("add-column-automation-template-discussion")).toBeInTheDocument();
    expect(screen.getByTestId("add-column-automation-template-checks")).toBeInTheDocument();
    expect(screen.getByTestId("add-column-automation-template-risk-score")).toBeInTheDocument();
    expect(screen.getByTestId("add-column-automation-template-visual-evidence")).toBeInTheDocument();
    expect(screen.getByTestId("add-column-automation-template-custom-verification")).toBeInTheDocument();
  });

  it("opens the risk score setup page from the Verify catalog", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-verify-menu"));
    await user.click(screen.getByTestId("lines-verify-menu-add-automation"));
    await user.click(screen.getByTestId("add-column-automation-template-risk-score"));

    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      factoryRiskScoreSetupPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT),
    );
  });

  it("opens custom Verify setup when only custom automation remains", async () => {
    useFactoryPRFeedbackHandlers.mockReturnValue({
      data: [
        { id: "handler-discussion", source: "SOURCE_PULL_REQUEST_DISCUSSION", healthy: true },
        { id: "handler-checks", source: "SOURCE_PULL_REQUEST_CHECKS", healthy: true },
      ],
      isPending: false,
    });
    useFactoryAutomations.mockReturnValue({
      data: [
        { id: "app-risk", name: "Risk score", columnKey: "verify" },
        { id: "app-evidence", name: "Visual Evidence", columnKey: "verify" },
      ],
    });
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-verify-menu"));
    await user.click(screen.getByTestId("lines-verify-menu-add-automation"));

    expect(screen.queryByTestId("add-column-automation-picker")).not.toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      factoryCustomAutomationSetupPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT),
    );
  });

  it("opens custom Verify setup from the catalog", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-verify-menu"));
    await user.click(screen.getByTestId("lines-verify-menu-add-automation"));
    await user.click(screen.getByTestId("add-column-automation-template-custom-verification"));

    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      factoryCustomAutomationSetupPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT),
    );
  });

  it("opens reused custom setup with Backlog triggers from Add intake", async () => {
    const user = userEvent.setup();
    renderLinesBoard();
    await user.click(screen.getByTestId("lines-backlog-menu"));
    await user.click(screen.getByTestId("lines-backlog-menu-add-intake"));
    await user.click(screen.getByTestId("add-intake-template-custom-verification"));
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent("automationColumn=backlog");
    await user.click(screen.getByRole("button", { name: "Add trigger" }));
    expect(screen.getByRole("menuitem", { name: /When a task enters Backlog/ })).toBeEnabled();
    expect(screen.getByRole("menuitem", { name: /Every pull request commit/ })).toBeEnabled();
  });

  it("opens the created scheduled intake in the board automation view", async () => {
    enabledExperimentalFeatures.add(FEATURE_FACTORY_SCHEDULED_INTAKE);
    createFactoryAutomationMutateAsync.mockResolvedValueOnce({ id: "canvas-scheduled", name: "Scheduled intake" });
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-backlog-menu"));
    await user.click(screen.getByTestId("lines-backlog-menu-add-intake"));
    await user.click(screen.getByTestId("add-intake-template-scheduled-intake"));
    await user.click(screen.getByRole("button", { name: "Create intake" }));

    await waitFor(() => {
      expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
        factoryColumnAutomationViewPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT, "canvas-scheduled"),
      );
    });
    expect(screen.getByTestId("column-automation-view")).toBeInTheDocument();
    expect(screen.queryByLabelText("What should the agent look for?")).not.toBeInTheDocument();
  });

  it.each([
    {
      id: "app-create-env",
      name: "Create env",
      columnKey: "verify",
      row: "lines-verify-automation-rows-row-custom-app-create-env",
      templateId: undefined,
    },
    {
      id: "app-pr-closure",
      name: "PR Closure",
      columnKey: undefined,
      row: "lines-done-automation-rows-row-closure-app-pr-closure",
      templateId: "pr-closure",
    },
    {
      id: "app-risk-score",
      name: "Merge confidence",
      columnKey: "verify",
      row: "lines-verify-automation-rows-row-risk-score-app-risk-score",
      templateId: "risk-score",
    },
  ])("deletes $name from the view modal", async ({ id, name, columnKey, row, templateId }) => {
    const listRuns = vi.spyOn(apiClient, "canvasesListRuns").mockResolvedValue({
      data: { runs: [] },
      request: new Request("http://localhost/runs"),
      response: new Response(),
    });
    try {
      useFactoryAutomations.mockReturnValue({
        data: [{ id, name, columnKey, templateId }],
      });
      let completeDeletion = () => {};
      const deletion = new Promise<void>((resolve) => {
        completeDeletion = resolve;
      });
      deleteFactoryAutomationMutateAsync.mockImplementationOnce(async () => {
        await deletion;
        useFactoryAutomations.mockReturnValue({ data: [] });
      });
      const user = userEvent.setup();
      renderLinesBoard();

      await user.click(screen.getByTestId(row));
      const popup = screen.getByTestId(templateId ? "merge-confidence-config" : "column-automation-view");
      const deleteTestId = templateId ? "merge-confidence-config-delete" : "column-automation-view-delete";
      expect(within(popup).getByTestId(deleteTestId)).toBeVisible();
      if (templateId === "pr-closure") {
        expect(within(popup).queryByRole("tab")).not.toBeInTheDocument();
        expect(await within(popup).findByText("No runs yet")).toBeInTheDocument();
      }
      if (templateId === "risk-score") {
        await user.click(within(popup).getByRole("tab", { name: "Runs" }));
        expect(within(popup).getByTestId(deleteTestId)).toBeVisible();
      }
      await user.click(within(popup).getByTestId(deleteTestId));
      expect(deleteFactoryAutomationMutateAsync).not.toHaveBeenCalled();
      const cancellation = templateId ? screen.getByRole("alertdialog") : popup;
      await user.click(within(cancellation).getByRole("button", { name: "Keep automation" }));
      expect(deleteFactoryAutomationMutateAsync).not.toHaveBeenCalled();
      expect(popup).toBeInTheDocument();
      await user.click(within(popup).getByTestId(deleteTestId));
      const confirmation = templateId ? screen.getByRole("alertdialog") : popup;
      await user.click(within(confirmation).getByRole("button", { name: "Delete automation" }));
      expect(popup).toBeInTheDocument();
      completeDeletion();

      await waitFor(() => {
        expect(deleteFactoryAutomationMutateAsync).toHaveBeenCalledWith(id);
        expect(deleteFactoryAutomationMutateAsync).toHaveBeenCalledTimes(1);
        // Poll a boolean to avoid formatting the Happy DOM tree before unmount.
        expect(popup.isConnected).toBe(false);
      });
      if (id === "app-pr-closure") {
        await user.click(await screen.findByTestId("lines-done-menu"));
        await user.click(screen.getByTestId("lines-done-menu-add-automation"));
        expect(screen.getByTestId("add-column-automation-template-pr-closure")).toBeEnabled();
      }
    } finally {
      listRuns.mockRestore();
    }
  });

  it.each(["app-pr-closure", "app-risk-score"])(
    "hides deletion without workspace update permission for %s",
    async (id) => {
      permissions.canUpdateFactories = false;
      useFactoryAutomations.mockReturnValue({ data: [{ id, name: id }] });
      renderLinesBoard(factoryColumnAutomationViewPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT, id));
      const popup = await screen.findByTestId("merge-confidence-config");
      expect(within(popup).queryByRole("button", { name: "Delete" })).not.toBeInTheDocument();
      expect(deleteFactoryAutomationMutateAsync).not.toHaveBeenCalled();
    },
  );

  it("keeps PR Closure available when deletion fails", async () => {
    const { showErrorToast } = await import("@/lib/toast");
    const deletionError = new Error("Deletion unavailable");
    deleteFactoryAutomationMutateAsync.mockRejectedValueOnce(deletionError);
    useFactoryAutomations.mockReturnValue({
      data: [{ id: "app-pr-closure", name: "PR Closure", templateId: "pr-closure" }],
    });
    renderLinesBoard();
    const user = userEvent.setup();
    await user.click(screen.getByTestId("lines-done-automation-rows-row-closure-app-pr-closure"));
    const popup = screen.getByTestId("merge-confidence-config");
    await user.click(within(popup).getByRole("button", { name: "Delete" }));
    await user.click(within(screen.getByRole("alertdialog")).getByRole("button", { name: "Delete automation" }));
    await waitFor(() => expect(showErrorToast).toHaveBeenCalledWith(deletionError.message));
    expect(screen.getByRole("alertdialog")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Keep automation" }));
    expect(popup).toBeInTheDocument();
    expect(screen.getByTestId("lines-done-automation-rows-row-closure-app-pr-closure")).toBeInTheDocument();
  });

  it("readds task analysis through the Backlog automation picker", async () => {
    createFactoryAutomationMutateAsync.mockResolvedValueOnce({ id: "new-analysis" });
    const user = userEvent.setup();
    renderLinesBoard();
    await user.click(screen.getByTestId("lines-backlog-menu"));
    await user.click(screen.getByTestId("lines-backlog-menu-add-automation"));
    await user.click(screen.getByTestId("add-column-automation-template-analysis"));
    await waitFor(() =>
      expect(createFactoryAutomationMutateAsync).toHaveBeenCalledWith(
        expect.objectContaining({ templateId: "backlog" }),
      ),
    );
    expect(screen.queryByTestId("add-column-automation-picker")).not.toBeInTheDocument();
  });

  it("lists two intakes on the same source", () => {
    useFactoryIntakes.mockReturnValue({
      data: [
        GITHUB_ISSUES_INTAKE,
        { id: "intake-triage", canvasId: "app-triage", name: "Triage issues", source: "SOURCE_GITHUB_ISSUES" },
      ],
    });
    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, LANE_BANNERS);

    expect(screen.getByTestId(`line-intake-source-${GITHUB_ISSUES_INTAKE_ID}`)).toHaveTextContent(
      "Listening to GitHub issues",
    );
    expect(screen.getByTestId("line-intake-source-intake-triage")).toHaveTextContent("Listening to Triage issues");
  });

  it("opens webhook intake setup without optional features in a modal on the board", async () => {
    const user = userEvent.setup();
    renderLinesBoard();
    const location = screen.getByTestId("lines-test-location").textContent;

    await user.click(screen.getByTestId("lines-backlog-menu"));
    await user.click(screen.getByTestId("lines-backlog-menu-add-intake"));
    await user.click(screen.getByTestId("add-intake-template-webhook"));

    expect(screen.getByTestId("webhook-intake-setup")).toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(location ?? "");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByTestId("webhook-intake-setup")).not.toBeInTheDocument();
  });

  it("opens GitHub intake setup from the picker", async () => {
    const user = userEvent.setup();
    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, { addIntakeControl: true, columnAutomations: false });

    await user.click(screen.getByTestId("line-intake-add"));
    await user.click(screen.getByTestId("add-intake-template-github-issues"));

    expect(screen.getByTestId("github-intake-setup")).toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      factoryGitHubIntakeSetupPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT),
    );
    expect(createFactoryIntakeMutateAsync).not.toHaveBeenCalled();
  });

  it("offers Add intake from the overflow menu", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-backlog-menu"));
    expect(screen.getByTestId("lines-backlog-menu-add-intake")).toBeInTheDocument();
  });

  it("offers Refresh backlog when a readable intake exists", async () => {
    useFactoryIntakes.mockReturnValue({ data: [GITHUB_ISSUES_INTAKE] });
    refreshBacklogMutateAsync.mockResolvedValueOnce({
      archivedCount: 1,
      failedItemCount: 0,
      failedSourceCount: 0,
    });
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-backlog-menu"));
    await user.click(screen.getByTestId("lines-backlog-menu-refresh-backlog"));

    await waitFor(() => {
      expect(refreshBacklogMutateAsync).toHaveBeenCalledTimes(1);
    });
  });

  it("hides Refresh backlog when no readable intake exists", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-backlog-menu"));
    expect(screen.queryByTestId("lines-backlog-menu-refresh-backlog")).not.toBeInTheDocument();
  });

  it("marks flagged intake sources as coming soon when the organization feature is off", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-backlog-menu"));
    await user.click(screen.getByTestId("lines-backlog-menu-add-intake"));

    expect(screen.getByTestId("add-intake-template-github-issues")).toBeEnabled();
    expect(screen.getByTestId("add-intake-template-dependabot-alerts")).toBeEnabled();
    expect(screen.getByTestId("add-intake-template-dependabot-alerts")).not.toHaveTextContent(
      ADD_INTAKE_COPY.comingSoon,
    );
    expect(screen.getByTestId("add-intake-template-jira-issues")).toBeEnabled();
    expect(screen.getByTestId("add-intake-template-jira-issues")).not.toHaveTextContent(ADD_INTAKE_COPY.comingSoon);
    expect(screen.getByTestId("add-intake-template-sentry-exceptions")).toBeEnabled();
    expect(screen.getByTestId("add-intake-template-sentry-exceptions")).not.toHaveTextContent(
      ADD_INTAKE_COPY.comingSoon,
    );
    expect(screen.getByTestId("add-intake-template-datadog")).toHaveTextContent(ADD_INTAKE_COPY.comingSoon);
    expect(screen.getByTestId("add-intake-template-linear-issues")).toBeEnabled();
    expect(screen.getByTestId("add-intake-template-linear-issues")).not.toHaveTextContent(ADD_INTAKE_COPY.comingSoon);
    expect(screen.getByTestId("add-intake-template-notion")).toHaveTextContent(ADD_INTAKE_COPY.comingSoon);

    await user.click(screen.getByTestId("add-intake-template-datadog"));

    expect(screen.queryByTestId("jira-intake-setup")).not.toBeInTheDocument();
    expect(screen.queryByTestId("productive-intake-setup")).not.toBeInTheDocument();
    expect(createFactoryIntakeMutateAsync).not.toHaveBeenCalled();
  });

  it("opens guided Datadog setup from the overflow menu", async () => {
    enabledExperimentalFeatures.add(FEATURE_FACTORY_DATADOG_INTAKE);
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-backlog-menu"));
    await user.click(screen.getByTestId("lines-backlog-menu-add-intake"));

    const datadog = screen.getByTestId("add-intake-template-datadog");
    expect(datadog).toBeEnabled();
    expect(datadog).not.toHaveTextContent(ADD_INTAKE_COPY.comingSoon);

    await user.click(datadog);

    expect(screen.getByTestId("datadog-intake-setup")).toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      factoryDatadogIntakeSetupPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT),
    );
    expect(createFactoryIntakeMutateAsync).not.toHaveBeenCalled();
  });

  it("opens guided Linear setup from the overflow menu", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-backlog-menu"));
    await user.click(screen.getByTestId("lines-backlog-menu-add-intake"));

    const linear = screen.getByTestId("add-intake-template-linear-issues");
    expect(linear).toBeEnabled();
    expect(linear).not.toHaveTextContent(ADD_INTAKE_COPY.comingSoon);

    await user.click(linear);

    expect(screen.getByTestId("linear-intake-setup")).toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      factoryLinearIntakeSetupPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT),
    );
    expect(createFactoryIntakeMutateAsync).not.toHaveBeenCalled();
  });

  it("opens guided Sentry setup from the overflow menu", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-backlog-menu"));
    await user.click(screen.getByTestId("lines-backlog-menu-add-intake"));

    expect(screen.getByTestId("add-intake-template-github-issues")).toBeInTheDocument();
    expect(screen.getByTestId("add-intake-template-sentry-exceptions")).toBeInTheDocument();
    expect(screen.getByTestId("add-intake-template-jira-issues")).toBeEnabled();
    expect(screen.getByTestId("add-intake-template-jira-issues")).not.toHaveTextContent(ADD_INTAKE_COPY.comingSoon);
    expect(screen.getByTestId("add-intake-template-datadog")).toHaveTextContent(ADD_INTAKE_COPY.comingSoon);
    expect(screen.getByTestId("add-intake-template-linear-issues")).toBeEnabled();
    expect(screen.getByTestId("add-intake-template-notion")).toHaveTextContent(ADD_INTAKE_COPY.comingSoon);
    expect(screen.queryByTestId("add-intake-template-pagerduty-incidents")).not.toBeInTheDocument();

    await user.click(screen.getByTestId("add-intake-template-sentry-exceptions"));

    expect(screen.getByTestId("sentry-intake-setup")).toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      factorySentryIntakeSetupPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT),
    );
    expect(createFactoryIntakeMutateAsync).not.toHaveBeenCalled();
  });

  it("opens guided Dependabot setup from the overflow menu", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-backlog-menu"));
    await user.click(screen.getByTestId("lines-backlog-menu-add-intake"));
    await user.click(screen.getByTestId("add-intake-template-dependabot-alerts"));

    expect(screen.getByTestId("dependabot-intake-setup")).toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      factoryDependabotIntakeSetupPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT),
    );
    expect(createFactoryIntakeMutateAsync).not.toHaveBeenCalled();
  });

  it("marks a configured GitHub intake as already set up", async () => {
    useFactoryIntakes.mockReturnValue({ data: [GITHUB_ISSUES_INTAKE] });
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-backlog-menu"));
    await user.click(screen.getByTestId("lines-backlog-menu-add-intake"));

    const github = screen.getByTestId("add-intake-template-github-issues");
    expect(github).toBeDisabled();
    expect(github).toHaveTextContent(ADD_INTAKE_COPY.sourceTaken);
  });

  it("hides the backlog Sentry setup banner", () => {
    renderLinesBoard();

    expect(screen.queryByTestId("lines-backlog-setup-sentry")).not.toBeInTheDocument();
    expect(screen.queryByTestId("lines-backlog-setup-jira")).not.toBeInTheDocument();
  });

  it("opens guided Jira setup from the overflow menu", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-backlog-menu"));
    await user.click(screen.getByTestId("lines-backlog-menu-add-intake"));

    expect(screen.getByTestId("add-intake-template-github-issues")).toBeInTheDocument();
    expect(screen.getByTestId("add-intake-template-jira-issues")).toBeInTheDocument();
    expect(screen.getByTestId("add-intake-template-sentry-exceptions")).toBeInTheDocument();

    await user.click(screen.getByTestId("add-intake-template-jira-issues"));
    expect(screen.getByTestId("jira-intake-setup")).toBeInTheDocument();
    expect(createFactoryIntakeMutateAsync).not.toHaveBeenCalled();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      factoryJiraIntakeSetupPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT),
    );
  });

  it("sends a legacy Jira OAuth return to the setup page", () => {
    renderLinesBoard(
      `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}?jiraIntake=1&jiraIntegrationId=int-new`,
      vi.fn(),
      REFUND_FACTORY,
      LANE_BANNERS,
    );

    expect(screen.getByTestId("jira-intake-setup")).toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      factoryJiraIntakeSetupPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT, {
        integrationId: "int-new",
      }),
    );
  });

  it("shows only declared intakes", () => {
    useFactoryIntakes.mockReturnValue({ data: [GITHUB_ISSUES_INTAKE] });
    renderLinesBoard(
      `/org-1/workspaces/${ACME_ONBOARDING_FACTORY_ROUTE_SEGMENT}`,
      vi.fn(),
      ACME_ONBOARDING_FACTORY,
      LANE_BANNERS,
    );

    expect(screen.getByTestId(`line-intake-source-${GITHUB_ISSUES_INTAKE_ID}`)).toHaveTextContent(
      "Listening to GitHub issues",
    );
    expect(screen.queryByText("Listening to Sentry exceptions")).not.toBeInTheDocument();
    expect(screen.queryByTestId(`line-intake-source-${PAGERDUTY_INTAKE_ID}`)).not.toBeInTheDocument();
  });

  it("opens intake run history from the row and shares the selected tab", async () => {
    useFactoryIntakes.mockReturnValue({ data: [GITHUB_ISSUES_INTAKE] });
    const user = userEvent.setup();
    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, LANE_BANNERS);

    await user.click(screen.getByRole("button", { name: `Open ${GITHUB_ISSUES_INTAKE.name} settings` }));
    await user.click(screen.getByRole("tab", { name: "Runs" }));

    expect(screen.getByRole("table", { name: "Runs" })).toBeInTheDocument();
    const location = screen.getByTestId("lines-test-location");
    expect(location).toHaveTextContent(`intakeId=${GITHUB_ISSUES_INTAKE_ID}`);
    expect(location).toHaveTextContent("settings=runs");
    expect(screen.queryByTestId("intake-source-automation")).not.toBeInTheDocument();
  });

  it("opens the settings of the intake whose row was used", async () => {
    useFactoryIntakes.mockReturnValue({
      data: [
        GITHUB_ISSUES_INTAKE,
        {
          id: "intake-triage",
          canvasId: "app-triage",
          name: "Triage issues",
          source: "SOURCE_GITHUB_ISSUES",
          settings: { labels: ["triage"] },
        },
      ],
    });
    const user = userEvent.setup();
    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, LANE_BANNERS);

    await user.click(screen.getByRole("button", { name: "Open Triage issues settings" }));

    expect(screen.getByTestId("lines-test-location")).toHaveTextContent("intakeId=intake-triage");
    expect(within(screen.getByTestId("intake-source-settings")).getByText("triage")).toBeInTheDocument();
  });

  it("does not list intake runs under the GitHub issues row", () => {
    useFactoryIntakes.mockReturnValue({ data: [GITHUB_ISSUES_INTAKE] });
    renderLinesBoard(
      `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}?intake=1&intakeId=${GITHUB_ISSUES_INTAKE_ID}`,
      vi.fn(),
      REFUND_FACTORY,
      LANE_BANNERS,
    );

    expect(screen.getByTestId(`line-intake-source-${GITHUB_ISSUES_INTAKE_ID}`)).toBeInTheDocument();
    expect(screen.queryByText("No intake runs in progress.")).not.toBeInTheDocument();
    expect(screen.queryByText("Handle duplicate refunds on retry")).not.toBeInTheDocument();
  });
});

describe("LinesPage board pull request", () => {
  beforeEach(async () => {
    await resetLinesBoardMocks();
  });

  it("shows an attached pull request on the task card", () => {
    useFactoryWorkOrders.mockReturnValue({
      data: [
        {
          ...BOARD_IMPLEMENT_NOTIFY_ORDER,
          pullRequests: [
            {
              id: "pr-114",
              workOrderId: BOARD_IMPLEMENT_NOTIFY_ORDER.id,
              number: "114",
              url: "https://github.com/acme/payments/pull/114",
              title: "Notify on status change after a reopen",
              state: "STATE_CLOSED",
            },
          ],
        },
      ],
    });
    renderLinesBoard();

    const card = screen.getByTestId("work-order-card-wo-board-implement-notify");
    const pill = within(card).getByRole("link", { name: "Closed pull request #114." });
    expect(pill).toHaveTextContent("Closed #114");
    expect(pill).toHaveAttribute("href", "https://github.com/acme/payments/pull/114");
  });
});

describe("LinesPage stage editing", () => {
  beforeEach(async () => {
    await resetLinesBoardMocks();
  });

  const stageShellOrder = () =>
    [...screen.getByTestId("lines-phase-board").children].map((element) => element.getAttribute("data-testid"));

  const enterStageEditing = async (user: ReturnType<typeof userEvent.setup>) => {
    await user.click(screen.getByTestId("lines-board-view-menu"));
    await user.click(screen.getByRole("menuitem", { name: "Edit stages" }));
  };

  it("keeps board stage editing available when the visual editor is off", async () => {
    renderLinesBoard();

    expect(screen.queryByRole("button", { name: "Edit" }) === null).toBe(true);
    await enterStageEditing(userEvent.setup());
    expect(screen.getByRole("button", { name: "Add stage" })).toBeVisible();
  });

  it("opens a PR for the reviewed draft without updating the live stages", async () => {
    enabledExperimentalFeatures.add(FEATURE_FACTORY_EDITOR);
    const user = userEvent.setup();
    const request = vi
      .spyOn(apiClient, "factoriesOpenFactoryConfigurationPullRequest")
      .mockImplementation(async (options) => ({
        request: new Request("http://localhost/preview"),
        response: new Response(),
        data: options.body.previewOnly
          ? { previewToken: "reviewed", proposed: [] }
          : { url: "https://github.com/acme/app/pull/7" },
      }));
    try {
      renderLinesBoard(undefined, undefined, {
        ...REFUND_FACTORY,
        onboarding: { ...REFUND_FACTORY.onboarding, appRepository: "acme/app", defaultBranch: "release" },
      });
      await user.click(screen.getByRole("button", { name: "Edit" }));
      expect(screen.getByRole("button", { name: "Delete Verify" })).toBeDisabled();
      expect(
        within(screen.getByTestId("lines-stage-shell-phase-0")).getByRole("button", { name: /^Delete / }),
      ).toBeDisabled();
      await user.click(within(screen.getByTestId("lines-stage-shell-phase-0")).getByRole("switch"));
      await user.click(screen.getByRole("button", { name: "Save changes" }));
      const branch = await screen.findByLabelText("Branch name");
      await user.clear(branch);
      await user.type(branch, "team/review");
      const message = screen.getByLabelText("Pull request message");
      await user.clear(message);
      await user.type(message, "Review auto-advance");
      expect(request).toHaveBeenCalledTimes(1);
      expect(request.mock.calls[0][0].body.previewOnly).toBe(true);
      await user.click(screen.getByRole("button", { name: "Open pull request" }));
      expect(await screen.findByRole("link", { name: "View pull request" })).toHaveAttribute(
        "href",
        "https://github.com/acme/app/pull/7",
      );
      expect(request.mock.calls[1][0].body).toMatchObject({
        branch: "team/review",
        baseBranch: "release",
        description: "Review auto-advance",
        previewToken: "reviewed",
        stageConfiguration: {
          stages: expect.arrayContaining([expect.objectContaining({ key: "phase-0", autoAdvance: false })]),
        },
      });
      expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();
    } finally {
      request.mockRestore();
    }
  });

  it("opens the stage picker without discarding the canvas draft", async () => {
    enabledExperimentalFeatures.add(FEATURE_FACTORY_EDITOR);
    const user = userEvent.setup();
    renderLinesBoard();
    await user.click(screen.getByRole("button", { name: "Edit" }));
    const stage = within(screen.getByTestId("lines-stage-shell-verify"));
    await user.click(stage.getByRole("switch"));
    await user.click(stage.getByRole("button", { name: /^Add automation/ }));
    expect(await screen.findByTestId("add-column-automation-template-checks")).toBeVisible();
    await user.keyboard("{Escape}");
    expect(screen.getByRole("button", { name: "Save changes" })).toBeEnabled();
    expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();
  });

  it("keeps incoming events with their automation and omits stage-triggered work", async () => {
    enabledExperimentalFeatures.add(FEATURE_FACTORY_EDITOR);
    useFactoryIntakes.mockReturnValue({ data: [GITHUB_ISSUES_INTAKE] });
    useFactoryAutomations.mockReturnValue({
      data: [{ id: "app-pr-closure", name: "PR Closure", templateId: "pr-closure" }],
    });
    renderLinesBoard();
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Edit" }));
    const canvas = within(screen.getByRole("region", { name: "Factory editor" }));
    const incoming = { name: /External event from GitHub/ };
    expect(canvas.getAllByRole("group", incoming)).toHaveLength(2);
    const incomingEventsSwitch = canvas.getByRole("switch", { name: "Show incoming events" });
    await user.click(incomingEventsSwitch);
    expect(canvas.queryAllByRole("group", incoming)).toHaveLength(0);
    await user.click(incomingEventsSwitch);
    expect(within(canvas.getByTestId("lines-stage-shell-backlog")).getByRole("group", incoming)).toBeVisible();
    const done = within(canvas.getByTestId("lines-stage-shell-done"));
    fireEvent.keyDown(done.getByRole("button", { name: "Move PR Closure" }), { key: "ArrowUp" });
    expect(done.queryByRole("group", incoming)).not.toBeInTheDocument();
    expect(within(canvas.getByTestId("lines-stage-shell-verify")).getByRole("group", incoming)).toBeVisible();
  });

  it("opens PR Closure from the direct route into the final stage", async () => {
    enabledExperimentalFeatures.add(FEATURE_FACTORY_EDITOR);
    useFactoryAutomations.mockReturnValue({
      data: [{ id: "app-pr-closure", name: "PR Closure", templateId: "pr-closure" }],
    });
    const user = userEvent.setup();
    renderLinesBoard();
    await user.click(screen.getByRole("button", { name: "Edit" }));
    const paths = screen.getByRole("switch", { name: "Show transitions paths" });
    const closure = { name: /any stage.*Done/i };
    expect(screen.getByRole("button", closure)).toBeVisible();
    await user.click(paths);
    expect(screen.queryAllByRole("button", closure)).toHaveLength(0);
    await user.click(paths);
    await user.click(screen.getByRole("button", closure));
    const dialog = await screen.findByTestId("merge-confidence-config");
    expect(within(dialog).getByRole("heading", { name: "PR Closure" })).toBeVisible();
    expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();
  });

  it("returns to the unsaved factory draft after editing an automation", async () => {
    enabledExperimentalFeatures.add(FEATURE_FACTORY_EDITOR);
    useFactoryAutomations.mockReturnValue({ data: [{ id: "app-refund-implementer", name: "Implement" }] });
    const user = userEvent.setup();
    renderLinesBoard();
    await user.click(screen.getByRole("button", { name: "Edit" }));
    const initialLocation = screen.getByTestId("lines-test-location").textContent;
    const stage = within(screen.getByTestId("lines-stage-shell-phase-0"));
    await user.click(stage.getByRole("switch"));
    await user.click(stage.getByRole("button", { name: /^Edit automation:/ }));
    const editor = await screen.findByTestId("merge-confidence-config");
    expect(screen.getByTestId("lines-test-location").textContent).toBe(initialLocation);
    expect(within(editor).getByRole("spinbutton", { name: "Maximum simultaneous runs" })).toBeEnabled();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(editor).not.toBeInTheDocument());
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    expect(stage.getByRole("switch")).not.toBeChecked();
    expect(screen.getByRole("button", { name: "Save changes" })).toBeEnabled();
    expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();
  });

  it.each(["pointer", "stage picker"])("moves an automation to another stage with the %s", async (interaction) => {
    enabledExperimentalFeatures.add(FEATURE_FACTORY_EDITOR);
    useFactoryAutomations.mockReturnValue({
      data: [{ id: "app-pr-closure", name: "PR Closure", templateId: "pr-closure" }],
    });
    const user = userEvent.setup();
    renderLinesBoard();
    await user.click(screen.getByRole("button", { name: "Edit" }));

    const done = within(screen.getByTestId("lines-stage-shell-done"));
    const verifyStage = screen.getByTestId("lines-stage-shell-verify");
    const handle = done.getByRole("button", { name: "Move PR Closure" });
    if (interaction === "pointer") {
      const hitTest = vi.spyOn(document, "elementFromPoint").mockReturnValue(verifyStage);
      const row = done.getByRole("listitem");
      const bounds = vi.spyOn(row, "getBoundingClientRect").mockReturnValue(new DOMRect(10, 180, 240, 30));
      try {
        fireEvent.pointerDown(handle, { pointerId: 1, isPrimary: true, button: 0, clientX: 25, clientY: 200 });
        fireEvent.pointerMove(handle, { pointerId: 1, clientX: 25, clientY: 100 });
        const preview = screen.getByTestId("automation-drag-preview");
        expect(preview).toHaveTextContent("Closes tasks when all linked pull requests merge or close");
        expect(preview).toHaveTextContent("Drop in Verify");
        expect(preview.style.width).toBe("240px");
        expect(preview.style.transform).toBe("translate3d(10px, 80px, 0) scale(1)");
        hitTest.mockReturnValue(handle);
        fireEvent.pointerMove(handle, { pointerId: 1, clientX: 25, clientY: 200 });
        expect(preview).toHaveTextContent("No drop target");
        hitTest.mockReturnValue(verifyStage);
        fireEvent.pointerMove(handle, { pointerId: 1, clientX: 25, clientY: 100 });
        fireEvent.pointerUp(handle, { pointerId: 1, clientX: 25, clientY: 100 });
        expect(screen.queryByTestId("automation-drag-preview")).not.toBeInTheDocument();
      } finally {
        bounds.mockRestore();
        hitTest.mockRestore();
      }
    } else {
      await user.click(handle);
      await user.click(screen.getByRole("button", { name: "Verify" }));
    }

    const verify = within(verifyStage);
    expect(verify.getByRole("button", { name: "Move PR Closure" })).toHaveFocus();
    expect(done.queryAllByRole("button", { name: "Move PR Closure" })).toHaveLength(0);
    expect(screen.getByRole("button", { name: "Save changes" })).toBeEnabled();
  });

  it("edits stage settings and automation placement together from the board header", async () => {
    enabledExperimentalFeatures.add(FEATURE_FACTORY_EDITOR);
    const user = userEvent.setup();
    updateFactoryLineMutateAsync.mockResolvedValueOnce({});
    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, ICON_VIEW);
    await user.click(within(screen.getByTestId("lines-detail-header")).getByRole("button", { name: "Edit" }));

    const canvas = within(await screen.findByRole("region", { name: "Factory editor" }));
    const source = within(canvas.getByTestId("lines-stage-shell-phase-0"));
    fireEvent.keyDown(source.getByRole("button", { name: /^Move / }), { key: "ArrowDown" });
    await user.click(source.getByRole("switch"));
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();
    await user.click(within(screen.getByRole("alertdialog")).getByRole("button", { name: "Save changes" }));
    expect(updateFactoryLineMutateAsync).toHaveBeenCalledTimes(1);
    expect(updateFactoryLineMutateAsync.mock.calls[0][0].stageConfiguration).toMatchObject({
      stages: expect.arrayContaining([expect.objectContaining({ key: "phase-0", autoAdvance: false })]),
      automationMoves: [expect.objectContaining({ sourceKey: "phase-0", destinationKey: "phase-1" })],
    });
    expect(await screen.findByRole("button", { name: "Edit" })).toBeVisible();
  });

  it("shows reorder handles only while editing stages", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    expect(screen.queryByTestId("lines-stage-reorder-phase-0")).not.toBeInTheDocument();
    await enterStageEditing(user);

    expect(screen.getByTestId("lines-stage-reorder-phase-0")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Reorder Backlog" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Reorder Done" })).not.toBeInTheDocument();
  });

  it("moves an agent without reordering stages and saves only the confirmed placement", async () => {
    const user = userEvent.setup();
    renderLinesBoard(undefined, vi.fn(), REFUND_FACTORY, ICON_VIEW);
    await enterStageEditing(user);
    const order = stageShellOrder();
    const source = within(screen.getByTestId("lines-stage-shell-phase-0"));
    const target = screen.getByTestId("lines-stage-shell-phase-1");
    const handle = source.getByRole("button", { name: /^Move / });
    const label = handle.getAttribute("aria-label")!;
    const content = source.getByRole("button", { name: /^Open automation:/ });
    const dataTransfer = { effectAllowed: "none", setData: vi.fn() };
    fireEvent.dragStart(content, { dataTransfer });
    fireEvent.dragEnter(target);
    fireEvent.dragEnd(content);
    expect(screen.queryByRole("button", { name: "Save changes" })).not.toBeInTheDocument();
    fireEvent.dragStart(content, { dataTransfer });
    fireEvent.dragOver(target);
    fireEvent.drop(target);
    expect(stageShellOrder()).toEqual(order);
    expect(source.queryByRole("button", { name: label })).not.toBeInTheDocument();
    expect(within(target).getByRole("button", { name: label })).toBeInTheDocument();
    fireEvent.keyDown(within(target).getByRole("button", { name: label }), { key: "ArrowLeft" });
    expect(source.getByRole("button", { name: label })).toHaveFocus();
    expect(screen.queryByRole("button", { name: "Save changes" })).not.toBeInTheDocument();
    fireEvent.keyDown(source.getByRole("button", { name: label }), { key: "ArrowRight" });
    await user.click(screen.getByRole("button", { name: "Discard" }));
    await user.click(screen.getByRole("button", { name: "Discard changes" }));
    await enterStageEditing(user);
    fireEvent.keyDown(source.getByRole("button", { name: label }), { key: "ArrowRight" });
    expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();
    updateFactoryLineMutateAsync.mockResolvedValueOnce({});
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    await user.click(within(screen.getByRole("alertdialog")).getByRole("button", { name: "Save changes" }));
    expect(updateFactoryLineMutateAsync.mock.calls[0][0].stageConfiguration.automationMoves).toEqual([
      expect.objectContaining({
        type: "agent-step",
        executionKey: "phase-0",
        sourceKey: "phase-0",
        destinationKey: "phase-1",
      }),
    ]);
  });

  it("offers Save only after a change and exits with Done when nothing changed", async () => {
    const user = userEvent.setup();
    renderLinesBoard();
    await enterStageEditing(user);

    expect(screen.queryByRole("button", { name: "Save changes" })).not.toBeInTheDocument();
    await user.type(screen.getByTestId("lines-stage-reorder-phase-0"), "{ArrowRight}");
    expect(screen.getByRole("button", { name: "Save changes" })).toBeInTheDocument();
    await user.type(screen.getByTestId("lines-stage-reorder-phase-0"), "{ArrowLeft}");

    await user.click(screen.getByRole("button", { name: "Done" }));
    expect(screen.queryByTestId("line-stage-edit-toolbar")).not.toBeInTheDocument();
    expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();
  });

  it("saves the reordered draft once after confirmation", async () => {
    updateFactoryLineMutateAsync.mockResolvedValueOnce({});
    const user = userEvent.setup();
    renderLinesBoard();
    await enterStageEditing(user);

    await user.type(screen.getByTestId("lines-stage-reorder-phase-0"), "{ArrowRight}");
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: "Save changes" }));
    const saveDialog = screen.getByTestId("save-line-stages-dialog");
    expect(within(saveDialog).getByTestId("save-line-stages-summary")).toHaveTextContent("Stage order changes");
    await user.click(within(saveDialog).getByRole("button", { name: "Save changes" }));

    await waitFor(() => expect(updateFactoryLineMutateAsync).toHaveBeenCalledTimes(1));
    const stages = updateFactoryLineMutateAsync.mock.calls[0][0].stageConfiguration.stages;
    expect(stages.map((stage: { key: string }) => stage.key)).toEqual([
      "backlog",
      "phase-1",
      "phase-0",
      "verify",
      "done",
    ]);
    await waitFor(() => expect(screen.queryByTestId("line-stage-edit-toolbar")).not.toBeInTheDocument());
  });

  it.each(["keyboard", "drag"])(
    "keeps a %s draft and blocks confirmation after the saved stages change",
    async (interaction) => {
      const user = userEvent.setup();
      const view = renderLinesBoard();
      await enterStageEditing(user);
      if (interaction === "keyboard")
        await user.type(screen.getByTestId("lines-stage-reorder-phase-0"), "{ArrowRight}");
      const handle = screen.getByTestId("lines-stage-reorder-phase-0");
      if (interaction === "drag") {
        // Start the first drag before the saved stages refresh.
        fireEvent.dragStart(handle, { dataTransfer: { effectAllowed: "none", setData: vi.fn() } });
        fireEvent.dragEnter(screen.getByTestId("lines-stage-shell-phase-1"));
      }
      const draftOrder = stageShellOrder();
      if (interaction === "keyboard") await user.click(screen.getByRole("button", { name: "Save changes" }));

      const updatedFactory: FactoriesFactory = {
        ...REFUND_FACTORY,
        lines: REFUND_FACTORY.lines?.map((line) =>
          line.id === REFUND_LINE_PLAN_ID
            ? {
                ...line,
                stages: [
                  { id: "backlog", key: "backlog", name: "Backlog", kind: "STAGE_KIND_BACKLOG", autoAdvance: true },
                  {
                    id: "phase-0",
                    key: "phase-0",
                    name: "Synced implementation",
                    kind: "STAGE_KIND_PHASE",
                    stepIndex: 0,
                    autoAdvance: true,
                  },
                  {
                    id: "phase-1",
                    key: "phase-1",
                    name: "Verify changes",
                    kind: "STAGE_KIND_PHASE",
                    stepIndex: 1,
                    autoAdvance: true,
                  },
                  { id: "verify", key: "verify", name: "Verify", kind: "STAGE_KIND_PHASE", autoAdvance: false },
                  { id: "done", key: "done", name: "Done", kind: "STAGE_KIND_DONE", autoAdvance: true },
                ] satisfies FactoryLineStage[],
              }
            : line,
        ),
      };
      view.rerender(<LinesBoardSpecHarness factory={updatedFactory} />);
      if (interaction === "drag") {
        fireEvent.dragEnd(handle);
        await user.click(screen.getByRole("button", { name: "Save changes" }));
      }
      const confirmation = within(screen.getByTestId("save-line-stages-dialog"));
      await user.click(confirmation.getByRole("button", { name: "Save changes" }));

      expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();
      expect(confirmation.getByRole("alert")).toBeVisible();
      expect(stageShellOrder()).toEqual(draftOrder);
    },
  );

  it("restores the saved order when changes are discarded", async () => {
    const user = userEvent.setup();
    renderLinesBoard();
    await enterStageEditing(user);

    await user.type(screen.getByTestId("lines-stage-reorder-phase-0"), "{ArrowRight}");
    await user.click(screen.getByRole("button", { name: "Discard" }));
    await user.click(screen.getByRole("button", { name: "Discard changes" }));

    expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();
    expect(screen.queryByTestId("line-stage-edit-toolbar")).not.toBeInTheDocument();
    expect(stageShellOrder()).toEqual([
      "lines-stage-shell-backlog",
      "lines-stage-shell-phase-0",
      "lines-stage-shell-phase-1",
      "lines-stage-shell-verify",
      "lines-stage-shell-done",
    ]);
  });

  it("leaves a deleted draft stage out of the save", async () => {
    updateFactoryLineMutateAsync.mockResolvedValueOnce({});
    const user = userEvent.setup();
    renderLinesBoard();
    await enterStageEditing(user);

    await user.click(screen.getByTestId("lines-stage-delete-phase-1"));
    expect(screen.queryByTestId("lines-stage-shell-phase-1")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    await user.click(
      within(screen.getByTestId("save-line-stages-dialog")).getByRole("button", { name: "Save changes" }),
    );

    await waitFor(() => expect(updateFactoryLineMutateAsync).toHaveBeenCalledTimes(1));
    const stages = updateFactoryLineMutateAsync.mock.calls[0][0].stageConfiguration.stages;
    expect(stages.map((stage: { key: string }) => stage.key)).toEqual(["backlog", "phase-0", "verify", "done"]);
  });

  it("deletes a stage from the column menu only in the draft", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-phase-menu-1"));
    expect(screen.queryByTestId("lines-phase-menu-1-delete-stage")).not.toBeInTheDocument();
    await user.keyboard("{Escape}");

    await enterStageEditing(user);
    await user.click(screen.getByTestId("lines-phase-menu-1"));
    await user.click(screen.getByTestId("lines-phase-menu-1-delete-stage"));

    expect(screen.queryByTestId("lines-stage-shell-phase-1")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save changes" })).toBeInTheDocument();
    expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();
  });

  it("keeps a drag move in the draft when the target emits repeated drag events", async () => {
    const user = userEvent.setup();
    renderLinesBoard();
    await enterStageEditing(user);
    const handle = screen.getByTestId("lines-stage-reorder-phase-0");
    const target = screen.getByTestId("lines-stage-shell-phase-1");
    const dataTransfer = { effectAllowed: "none", setData: vi.fn() };

    fireEvent.dragStart(handle, { dataTransfer });
    fireEvent.dragEnter(target);
    fireEvent.dragEnter(target);
    fireEvent.dragEnd(handle);

    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    expect(stageShellOrder()).toEqual([
      "lines-stage-shell-backlog",
      "lines-stage-shell-phase-1",
      "lines-stage-shell-phase-0",
      "lines-stage-shell-verify",
      "lines-stage-shell-done",
    ]);
  });
});

describe("LinesPage board editing", () => {
  beforeEach(async () => {
    await resetLinesBoardMocks();
  });

  it("shows the workspace name and does not rename the line", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    const title = screen.getByTestId("workspace-page-header-title");
    expect(title).toHaveTextContent("Semaphore");
    expect(title).not.toHaveTextContent("Plan and Implement");
    await user.click(title);
    expect(screen.queryByTestId("lines-board-title-input")).not.toBeInTheDocument();
    expect(updateFactoryLineMutateAsync).not.toHaveBeenCalled();
  });

  it("shows an emoji workspace name as stored", () => {
    renderLinesBoard(undefined, vi.fn(), { ...REFUND_FACTORY, name: "SuperPlane Prod 🚀" });

    expect(screen.getByTestId("workspace-page-header-title")).toHaveTextContent("SuperPlane Prod 🚀");
  });

  it("shows Workspace when the workspace name is empty", () => {
    renderLinesBoard(undefined, vi.fn(), { ...REFUND_FACTORY, name: "   " });

    expect(screen.getByTestId("workspace-page-header-title")).toHaveTextContent(/^Workspace$/);
  });

  it("renames a column title on Enter", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-column-title-backlog"));
    const input = await screen.findByTestId("lines-column-title-backlog-input");
    await waitFor(() => expect(input).toHaveFocus());
    await user.clear(input);
    await user.type(input, "Inbox");
    await user.keyboard("{Enter}");

    expect(screen.getByTestId("lines-column-title-backlog")).toHaveTextContent("Inbox");
  });

  it("opens backlog settings in a modal and does not open a canvas", async () => {
    const user = userEvent.setup();
    const linePath = `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`;
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-backlog-menu"));
    await user.click(screen.getByTestId("lines-backlog-menu-edit"));

    expect(screen.getByTestId("lines-backlog-settings")).toBeInTheDocument();
    expect(screen.getByLabelText("Name")).toHaveValue("Backlog");
    expect(screen.getByLabelText("Size")).toBeInTheDocument();
    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(linePath);
    expect(screen.getByTestId("lines-test-location")).not.toHaveTextContent("configure=1");
  });

  it("saves the backlog name from the settings modal", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-backlog-menu"));
    await user.click(screen.getByTestId("lines-backlog-menu-edit"));
    const name = screen.getByLabelText("Name");
    await user.clear(name);
    await user.type(name, "Inbox");
    await user.click(screen.getByTestId("lines-backlog-settings-save"));

    expect(screen.queryByTestId("lines-backlog-settings")).not.toBeInTheDocument();
    expect(screen.getByTestId("lines-column-title-backlog")).toHaveTextContent("Inbox");
  });

  it("opens the automation view from the header icon without an Edit menu", async () => {
    useFactoryAutomations.mockReturnValue({ data: [{ id: "app-refund-implementer", name: "Implement" }] });
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-phase-0-automation-rows-row-step-0-app-refund-implementer"));
    expect(screen.queryByTestId("column-automations-popup")).not.toBeInTheDocument();
    expect(screen.getByTestId("merge-confidence-config")).toBeInTheDocument();
    expect(screen.queryByTestId("column-automation-view")).not.toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Edit Agent" })).not.toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Edit Automation" })).not.toBeInTheDocument();
  });

  it("saves supported Implement settings after the user confirms", async () => {
    useFactoryAutomations.mockReturnValue({ data: [{ id: "app-refund-implementer", name: "Implement" }] });
    renderLinesBoard();

    fireEvent.click(screen.getByTestId("lines-phase-0-automation-rows-row-step-0-app-refund-implementer"));
    const dialog = await screen.findByTestId("merge-confidence-config");
    const concurrency = within(dialog).getByRole("spinbutton", { name: "Maximum simultaneous runs" });
    fireEvent.change(concurrency, { target: { value: "3" } });
    expect(updateCanvasVersionMutateAsync).not.toHaveBeenCalled();
    expect(commitCanvasStagingMutateAsync).not.toHaveBeenCalled();

    await act(async () => {
      fireEvent.click(within(dialog).getByTestId("implement-settings-save"));
    });

    expect(commitCanvasStagingMutateAsync).toHaveBeenCalledWith("Update step");
    const saved = updateCanvasVersionMutateAsync.mock.calls.at(-1)?.[0] as { canvasYaml?: string };
    const savedAgent = dematerializeCanvasSpec(saved.canvasYaml ?? "")?.nodes?.find(
      (node) => node.id === "implementation-agent-no-issue",
    );
    expect(savedAgent?.concurrency?.max).toBe(3);
    expect(savedAgent?.configuration?.steps).toEqual(implementerCanvas.spec.nodes[1].configuration.steps);
    expect(screen.queryByTestId("merge-confidence-config")).not.toBeInTheDocument();
  }, 15000);

  it("keeps Backlog Edit as the only edit action", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-backlog-menu"));
    expect(screen.getByTestId("lines-backlog-menu-edit")).toHaveTextContent("Edit");
    expect(screen.queryByTestId("lines-backlog-menu-edit-agent")).not.toBeInTheDocument();
    expect(screen.queryByTestId("lines-backlog-menu-parallelism")).not.toBeInTheDocument();
    expect(screen.queryByTestId("lines-backlog-menu-edit-automation")).not.toBeInTheDocument();
  });

  it.each([false, true])("saves a new parallelism cap with YAML management set to %s", async (yamlManaged) => {
    updateFactoryLineMutateAsync.mockResolvedValueOnce({});
    const user = userEvent.setup();
    renderLinesBoard(undefined, undefined, { ...REFUND_FACTORY, configurationSource: { enabled: yamlManaged } });

    await user.click(screen.getByTestId("lines-phase-menu-0"));
    expect(screen.getByTestId("lines-phase-menu-0-parallelism")).toHaveTextContent("Set parallelism (10)");
    await user.click(screen.getByTestId("lines-phase-menu-0-parallelism"));

    const input = screen.getByTestId("lines-parallelism-input");
    await user.clear(input);
    await user.type(input, "20");
    await user.click(screen.getByTestId("lines-parallelism-save"));

    await waitFor(() => {
      expect(updateFactoryLineMutateAsync).toHaveBeenCalledWith(
        expect.objectContaining({
          lineId: REFUND_LINE_PLAN_ID,
          steps: expect.arrayContaining([expect.objectContaining({ maxParallelism: 20 })]),
        }),
      );
    });
  });

  it.each([
    ["Teal", "teal"],
    ["Purple", "purple"],
  ])("shows persisted %s as selected on mount", async (label, color) => {
    const user = userEvent.setup();
    renderLinesBoard(undefined, undefined, {
      ...REFUND_FACTORY,
      lines: REFUND_FACTORY.lines?.map((line) =>
        line.id === REFUND_LINE_PLAN_ID ? { ...line, columnColors: { backlog: color } } : line,
      ),
    });

    await user.click(screen.getByRole("button", { name: "Backlog menu" }));
    expect(screen.getByRole("option", { name: label, selected: true })).toBeInTheDocument();
  });

  it("picking a color saves it on the line and updates the lane immediately", async () => {
    updateFactoryLineMutateAsync.mockResolvedValueOnce({
      id: REFUND_LINE_PLAN_ID,
      columnColors: { backlog: "lime", "phase-0": "sky" },
    });
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-phase-menu-0"));
    await user.click(screen.getByTestId("lines-phase-menu-0-color-sky"));

    await waitFor(() => {
      expect(updateFactoryLineMutateAsync).toHaveBeenCalledWith({
        lineId: REFUND_LINE_PLAN_ID,
        columnColors: { backlog: "lime", "phase-0": "sky" },
      });
    });

    const phaseLane = screen.getByTestId("lines-phase-column-0");
    for (const className of lineBoardColumnLaneProps("sky").surfaceClassName!.split(" ")) {
      expect(phaseLane).toHaveClass(className);
    }
  });

  it("keeps the picked color when the save completes before the factory refetch", async () => {
    const view = renderLinesBoard();
    updateFactoryLineMutateAsync.mockImplementation(async (input) => {
      updateLineIsPending.value = true;
      view.rerender(
        <LinesBoardSpecHarness path={`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`} factory={REFUND_FACTORY} />,
      );
      await Promise.resolve();
      updateLineIsPending.value = false;
      view.rerender(
        <LinesBoardSpecHarness path={`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`} factory={REFUND_FACTORY} />,
      );
      return {
        id: REFUND_LINE_PLAN_ID,
        columnColors: input.columnColors,
      };
    });
    const user = userEvent.setup();

    await user.click(screen.getByTestId("lines-phase-menu-0"));
    await user.click(screen.getByTestId("lines-phase-menu-0-color-sky"));

    await waitFor(() => {
      expect(updateFactoryLineMutateAsync).toHaveBeenCalled();
    });

    const phaseLane = screen.getByTestId("lines-phase-column-0");
    for (const className of lineBoardColumnLaneProps("sky").surfaceClassName!.split(" ")) {
      expect(phaseLane).toHaveClass(className);
    }
  });

  it("rolls back the color and shows an error toast when saving fails", async () => {
    const { showErrorToast } = await import("@/lib/toast");
    updateFactoryLineMutateAsync.mockRejectedValueOnce(new Error("network error"));
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-phase-menu-0"));
    await user.click(screen.getByTestId("lines-phase-menu-0-color-sky"));

    await waitFor(() => {
      expect(showErrorToast).toHaveBeenCalled();
    });

    const phaseLane = screen.getByTestId("lines-phase-column-0");
    for (const className of lineBoardColumnLaneProps("sky").surfaceClassName!.split(" ")) {
      expect(phaseLane).not.toHaveClass(className);
    }
  });

  it("hides Edit on the Done column", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-done-menu"));
    expect(screen.queryByTestId("lines-done-menu-edit")).not.toBeInTheDocument();
    expect(screen.queryByTestId("lines-done-create")).not.toBeInTheDocument();
  });

  it("shows one Backlog card when My is on and the same draft is in every column list", async () => {
    const user = userEvent.setup();
    useFactoryWorkOrders.mockReturnValue({
      data: [DRAFT_WORK_ORDER, DRAFT_WORK_ORDER, DRAFT_WORK_ORDER],
    });
    renderLinesBoard();

    await user.click(screen.getByTestId("work-orders-scope-my"));

    const cardId = `work-order-card-${DRAFT_WORK_ORDER.id}`;
    expect(within(screen.getByTestId("lines-backlog-column")).getAllByTestId(cardId)).toHaveLength(1);
    expect(screen.getAllByTestId(cardId)).toHaveLength(1);
  });

  it("hides the phase path and shows work-order filters", async () => {
    const user = userEvent.setup();
    window.localStorage.setItem(`sp:work-orders:filters:${PRIMARY_FACTORY_ID}`, '{"taskLabelIds":["security"]}');
    renderLinesBoard();
    expect(useFactoryBoardWorkOrders.mock.calls.at(-1)?.[2]).toMatchObject({ labelIds: ["security"] });

    const header = screen.getByTestId("lines-detail-header");
    expect(within(header).queryByText(/→/)).not.toBeInTheDocument();
    const actions = within(header).getByTestId("workspace-page-header-actions");
    const scopeAll = within(actions).getByTestId("work-orders-scope-all");
    const filter = within(actions).getByTestId("work-orders-filter-trigger");
    const search = within(actions).getByTestId("work-orders-search-trigger");
    expect(within(actions).queryByTestId("work-orders-scope-active")).not.toBeInTheDocument();
    expect(scopeAll).toHaveTextContent("All");
    const scopeMy = within(actions).getByTestId("work-orders-scope-my");
    const scopeUnassigned = within(actions).getByTestId("work-orders-scope-unassigned");
    expect(scopeMy).toHaveTextContent("My");
    expect(scopeUnassigned).toHaveTextContent("Unassigned");
    expect(scopeAll.compareDocumentPosition(scopeMy) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(scopeMy.compareDocumentPosition(scopeUnassigned) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(scopeAll.className).toMatch(/rounded-full/);
    expect(filter).toHaveAccessibleName("Filter");
    expect(filter).not.toHaveTextContent("Filter");
    expect(within(filter).queryByText("F")).not.toBeInTheDocument();
    expect(scopeAll.compareDocumentPosition(filter) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(filter.compareDocumentPosition(search) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(within(header).queryByTestId("lines-edit-menu")).not.toBeInTheDocument();
    expect(within(header).queryByRole("button", { name: "Plan and Implement menu" })).not.toBeInTheDocument();
    expect(within(header).getByTestId("lines-board-view-menu")).toBeInTheDocument();
    expect(
      filter.compareDocumentPosition(within(header).getByTestId("lines-board-view-menu")) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(within(header).queryByTestId("work-order-list-create-button")).not.toBeInTheDocument();

    await user.click(within(header).getByTestId("work-orders-filter-trigger"));
    expect(screen.getByTestId("work-orders-filter-statuses")).toBeInTheDocument();
    expect(screen.getByTestId("work-orders-filter-taskLabelIds")).toHaveTextContent("Label");
    expect(screen.getByTestId("work-orders-filter-labels")).toHaveTextContent("Pull request");
    expect(screen.queryByTestId("work-orders-filter-lineIds")).not.toBeInTheDocument();
    expect(screen.getByTestId("work-orders-filter-sourceIds")).toBeInTheDocument();
    expect(screen.getByTestId("work-orders-filter-assigneeIds")).toBeInTheDocument();
  });

  it("filters Rejected on the board without opening a dialog", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("work-orders-filter-trigger"));
    await user.hover(screen.getByTestId("work-orders-filter-statuses"));
    fireEvent.click(await screen.findByTestId("work-orders-filter-statuses-rejected"));

    expect(screen.queryByTestId("work-order-closed-status-dialog")).not.toBeInTheDocument();
    expect(screen.getByTestId("work-orders-filter-chips")).toHaveTextContent("Rejected");
  });

  it("treats a leftover Active scope as All and keeps every card", () => {
    window.localStorage.setItem(`sp:work-orders:scope:${PRIMARY_FACTORY_ID}`, "active");
    useFactoryWorkOrders.mockReturnValue({
      data: [DRAFT_WORK_ORDER, BOARD_IMPLEMENT_NOTIFY_ORDER],
    });
    renderLinesBoard();

    const actions = within(screen.getByTestId("lines-detail-header")).getByTestId("workspace-page-header-actions");
    expect(within(actions).queryByTestId("work-orders-scope-active")).not.toBeInTheDocument();
    expect(within(actions).getByTestId("work-orders-scope-all")).toHaveAttribute("aria-pressed", "true");
    expect(within(actions).getByTestId("work-orders-scope-my")).toHaveAttribute("aria-pressed", "false");
    expect(screen.getByText("Draft: rework refund telemetry")).toBeInTheDocument();
    expect(screen.getByText("Notify on status change after a reopen")).toBeInTheDocument();
    expect(window.localStorage.getItem(`sp:work-orders:scope:${PRIMARY_FACTORY_ID}`)).toBe("active");
  });

  it("keeps Unassigned pressed and requests only tasks with no owner", async () => {
    const user = userEvent.setup();
    const closedUnassigned: FactoriesWorkOrder = {
      id: "wo-closed-unassigned",
      title: "Close stale refund draft",
      state: "STATE_CLOSED",
      result: "RESULT_COMPLETED",
      assignees: [],
      lineDispatches: [{ id: "dispatch-closed", line: { id: REFUND_LINE_PLAN_ID } }],
    };
    useFactoryWorkOrders.mockReturnValue({
      data: [DRAFT_WORK_ORDER, BOARD_IMPLEMENT_NOTIFY_ORDER, closedUnassigned],
    });
    renderLinesBoard();

    await user.click(screen.getByTestId("work-orders-scope-unassigned"));

    const actions = within(screen.getByTestId("lines-detail-header")).getByTestId("workspace-page-header-actions");
    expect(within(actions).getByTestId("work-orders-scope-unassigned")).toHaveAttribute("aria-pressed", "true");
    expect(within(actions).getByTestId("work-orders-scope-all")).toHaveAttribute("aria-pressed", "false");
    expect(within(actions).getByTestId("work-orders-scope-my")).toHaveAttribute("aria-pressed", "false");
    expect(screen.getByText("Draft: rework refund telemetry")).toBeInTheDocument();
    expect(screen.getByText("Close stale refund draft")).toBeInTheDocument();
    expect(screen.queryByText("Notify on status change after a reopen")).not.toBeInTheDocument();

    const options = useFactoryBoardWorkOrders.mock.calls.at(-1)?.[2] as { userId?: string; unassigned?: boolean };
    expect(options.unassigned).toBe(true);
    expect(options.userId).toBeUndefined();
  });

  it("restores a saved Unassigned choice and does not add a selected owner to the request", () => {
    window.localStorage.setItem(`sp:work-orders:scope:${PRIMARY_FACTORY_ID}`, "unassigned");
    window.localStorage.setItem(
      `sp:work-orders:filters:${PRIMARY_FACTORY_ID}`,
      JSON.stringify({ assigneeIds: ["storybook-user"] }),
    );
    renderLinesBoard();

    const actions = within(screen.getByTestId("lines-detail-header")).getByTestId("workspace-page-header-actions");
    expect(within(actions).getByTestId("work-orders-scope-unassigned")).toHaveAttribute("aria-pressed", "true");
    expect(within(actions).getByTestId("work-orders-scope-all")).toHaveAttribute("aria-pressed", "false");

    const options = useFactoryBoardWorkOrders.mock.calls.at(-1)?.[2] as { userId?: string; unassigned?: boolean };
    expect(options.unassigned).toBe(true);
    expect(options.userId).toBeUndefined();
  });

  it("lists Source in the filter menu from configured intakes", async () => {
    const user = userEvent.setup();
    useFactoryIntakes.mockReturnValue({ data: CONFIGURED_INTAKES });
    renderLinesBoard();

    await user.click(screen.getByTestId("work-orders-filter-trigger"));
    expect(screen.getByTestId("work-orders-filter-sourceIds")).toHaveTextContent("Source");
    expect(screen.queryByTestId("work-orders-filter-lineIds")).not.toBeInTheDocument();
  });

  it("narrows the board when a Source filter is selected", async () => {
    const user = userEvent.setup();
    useFactoryIntakes.mockReturnValue({ data: CONFIGURED_INTAKES });
    useFactoryWorkOrders.mockReturnValue({
      data: [dispatchDraftToImplement(OPEN_WORK_ORDER, OPEN_WORK_ORDER.updatedAt!), BOARD_IMPLEMENT_NOTIFY_ORDER],
    });
    renderLinesBoard();

    expect(screen.getByText("Reconcile duplicate refunds in ledger")).toBeInTheDocument();
    expect(screen.getByText("Notify on status change after a reopen")).toBeInTheDocument();

    await user.click(screen.getByTestId("work-orders-filter-trigger"));
    await user.hover(screen.getByTestId("work-orders-filter-sourceIds"));
    fireEvent.click(await screen.findByTestId("work-orders-filter-sourceIds-github-issues"));

    const board = screen.getByTestId("lines-detail-page");
    expect(within(board).getByText("Source is GitHub issues")).toBeInTheDocument();
    expect(within(board).getByText("Reconcile duplicate refunds in ledger")).toBeInTheDocument();
    expect(within(board).queryByText("Notify on status change after a reopen")).not.toBeInTheDocument();
  });

  it("lets a workspace label with no loaded tasks narrow the board and removes it by name", async () => {
    const user = userEvent.setup();
    useFactoryWorkOrders.mockReturnValue({ data: [BOARD_IMPLEMENT_NOTIFY_ORDER] });
    renderLinesBoard();
    await user.click(screen.getByTestId("work-orders-filter-trigger"));
    expect(screen.getByTestId("work-orders-filter-labels")).toHaveTextContent("Pull request");
    await user.hover(screen.getByTestId("work-orders-filter-taskLabelIds"));
    fireEvent.click(await screen.findByTestId("work-orders-filter-taskLabelIds-review-id"));
    expect(useFactoryBoardWorkOrders.mock.calls.at(-1)?.[2]).toMatchObject({ labelIds: ["review-id"] });
    expect(screen.queryByText(BOARD_IMPLEMENT_NOTIFY_ORDER.title!)).not.toBeInTheDocument();
    await user.keyboard("{Escape}");
    await user.click(screen.getByRole("button", { name: "Remove filter Label · Review" }));
    expect(screen.getByText(BOARD_IMPLEMENT_NOTIFY_ORDER.title!)).toBeInTheDocument();
  });

  it("narrows the board when the Review pull request filter is selected", async () => {
    const user = userEvent.setup();
    useFactoryWorkOrders.mockReturnValue({
      data: [
        {
          ...dispatchDraftToImplement(OPEN_WORK_ORDER, OPEN_WORK_ORDER.updatedAt!),
          pullRequests: [
            {
              id: "pr-review",
              workOrderId: OPEN_WORK_ORDER.id,
              number: "101",
              url: "https://github.com/acme/payments/pull/101",
              title: "Reconcile duplicate refunds in ledger",
              state: "STATE_OPEN",
            },
          ],
        },
        BOARD_IMPLEMENT_NOTIFY_ORDER,
      ],
    });
    renderLinesBoard();

    expect(screen.getByText("Reconcile duplicate refunds in ledger")).toBeInTheDocument();
    expect(screen.getByText("Notify on status change after a reopen")).toBeInTheDocument();

    await user.click(screen.getByTestId("work-orders-filter-trigger"));
    await user.hover(screen.getByTestId("work-orders-filter-labels"));
    fireEvent.click(await screen.findByTestId("work-orders-filter-labels-review"));
    await user.keyboard("{Escape}");

    const board = screen.getByTestId("lines-detail-page");
    expect(within(board).getByRole("button", { name: "Remove filter Pull request · Review" })).toBeInTheDocument();
    expect(within(board).getByText("Reconcile duplicate refunds in ledger")).toBeInTheDocument();
    expect(within(board).queryByText("Notify on status change after a reopen")).not.toBeInTheDocument();
  });

  it("narrows the board when the search query changes", async () => {
    const user = userEvent.setup();
    useFactoryWorkOrders.mockReturnValue({
      data: [dispatchDraftToImplement(OPEN_WORK_ORDER, OPEN_WORK_ORDER.updatedAt!), BOARD_IMPLEMENT_NOTIFY_ORDER],
    });
    renderLinesBoard();

    expect(screen.getByText("Reconcile duplicate refunds in ledger")).toBeInTheDocument();
    expect(screen.getByText("Notify on status change after a reopen")).toBeInTheDocument();

    await user.click(screen.getByTestId("work-orders-search-trigger"));
    await user.type(screen.getByTestId("work-orders-search-input"), "reconcile");

    expect(screen.getByText("Reconcile duplicate refunds in ledger")).toBeInTheDocument();
    expect(screen.queryByText("Notify on status change after a reopen")).not.toBeInTheDocument();
  });

  it("does not show a line overflow Edit menu", () => {
    renderLinesBoard();

    expect(screen.queryByTestId("lines-edit-menu")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Plan and Implement menu" })).not.toBeInTheDocument();
  });

  it("shows automation names and the header view menu by default", () => {
    useFactoryIntakes.mockReturnValue({ data: [GITHUB_ISSUES_INTAKE] });
    renderLinesBoard();

    expect(screen.getByTestId("lines-backlog-automation-rows")).toHaveTextContent("Listens to GitHub issues");
    expect(screen.queryByTestId("lines-backlog-automations")).not.toBeInTheDocument();
    expect(screen.getByTestId("lines-board-view-menu")).toBeInTheDocument();
  });

  it("lets the header view menu hide column colors and persist the choice", async () => {
    const user = userEvent.setup();
    const first = renderLinesBoard();

    expect(screen.getByTestId("lines-backlog-column")).toHaveClass("line-board-color-lime", "line-board-column-vivid");

    await user.click(screen.getByTestId("lines-board-view-menu"));
    await user.hover(screen.getByTestId("lines-board-view-column-color"));
    fireEvent.click(await screen.findByTestId("lines-board-view-no-column-colors"));

    expect(screen.getByTestId("lines-backlog-column")).not.toHaveClass("line-board-color-lime");
    expect(screen.getByTestId("lines-backlog-column")).toHaveClass("bg-muted");

    first.unmount();
    renderLinesBoard();

    expect(screen.getByTestId("lines-backlog-column")).not.toHaveClass("line-board-color-lime");
    expect(screen.getByTestId("lines-backlog-column")).toHaveClass("bg-muted");
  });

  it("lets the header view menu show column colors as borders", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    await user.click(screen.getByTestId("lines-board-view-menu"));
    await user.hover(screen.getByTestId("lines-board-view-column-color"));
    fireEvent.click(await screen.findByTestId("lines-board-view-colored-borders"));

    const backlog = screen.getByTestId("lines-backlog-column");
    expect(backlog).toHaveClass("line-board-color-lime", "line-board-column-bordered", "bg-card");
    expect(backlog).not.toHaveClass("line-board-column-vivid");
  });

  it("lets the header view menu show soft column colors", async () => {
    const user = userEvent.setup();
    renderLinesBoard();

    const backlog = screen.getByTestId("lines-backlog-column");
    expect(backlog).toHaveClass("line-board-color-lime", "line-board-column-vivid");

    await user.click(screen.getByTestId("lines-board-view-menu"));
    await user.hover(screen.getByTestId("lines-board-view-column-color"));
    fireEvent.click(await screen.findByTestId("lines-board-view-dim-column-colors"));

    const softBacklog = screen.getByTestId("lines-backlog-column");
    expect(softBacklog).toHaveClass("line-board-color-lime", "line-board-column-soft");
    expect(softBacklog).not.toHaveClass("line-board-column-vivid");
  });

  it("lets the header view menu switch automation names to icons and persist the choice", async () => {
    useFactoryIntakes.mockReturnValue({ data: [GITHUB_ISSUES_INTAKE] });
    const user = userEvent.setup();
    const first = renderLinesBoard();

    expect(screen.getByTestId("lines-backlog-automation-rows")).toHaveTextContent("Listens to GitHub issues");
    expect(screen.queryByTestId("lines-backlog-automations")).not.toBeInTheDocument();

    await user.click(screen.getByTestId("lines-board-view-menu"));
    await user.hover(screen.getByTestId("lines-board-view-automations"));
    fireEvent.click(await screen.findByTestId("lines-board-view-icons"));

    expect(screen.queryByTestId("lines-backlog-automation-rows")).not.toBeInTheDocument();
    expect(screen.getByTestId("lines-backlog-automations")).toBeInTheDocument();

    first.unmount();
    renderLinesBoard();

    expect(screen.queryByTestId("lines-backlog-automation-rows")).not.toBeInTheDocument();
    expect(screen.getByTestId("lines-backlog-automations")).toBeInTheDocument();
  });
});

function stubElementHeights({ scrollHeight, clientHeight }: { scrollHeight: number; clientHeight: number }) {
  Object.defineProperty(HTMLElement.prototype, "scrollHeight", { configurable: true, value: scrollHeight });
  Object.defineProperty(HTMLElement.prototype, "clientHeight", { configurable: true, value: clientHeight });
  return () => {
    delete (HTMLElement.prototype as unknown as { scrollHeight?: number }).scrollHeight;
    delete (HTMLElement.prototype as unknown as { clientHeight?: number }).clientHeight;
  };
}

function implementPhaseCards() {
  return within(screen.getByTestId("lines-phase-column-0")).queryAllByTestId(/^lines-phase-run-/);
}

describe("LinesPage Implement phase window", () => {
  let restoreHeights: (() => void) | undefined;

  beforeEach(async () => {
    await resetLinesBoardMocks();
  });

  afterEach(() => {
    restoreHeights?.();
    restoreHeights = undefined;
  });

  it("keeps every Implement card after five consecutive dispatches", async () => {
    restoreHeights = stubElementHeights({ scrollHeight: 80, clientHeight: 400 });
    const drafts = [0, 1, 2, 3, 4].map(kickoffDraft);
    const orders = [...drafts];
    useFactoryWorkOrders.mockReturnValue({ data: orders });
    const view = renderLinesBoard();

    expect(implementPhaseCards()).toHaveLength(0);

    for (let index = 0; index < drafts.length; index++) {
      const at = new Date(Date.now() + index * 1000).toISOString();
      orders[index] = dispatchDraftToImplement(drafts[index], at);
      useFactoryWorkOrders.mockReturnValue({ data: [...orders] });
      view.rerender(<LinesBoardSpecHarness path={`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`} />);

      await waitFor(() => {
        expect(implementPhaseCards()).toHaveLength(index + 1);
      });
    }

    expect(implementPhaseCards()).toHaveLength(5);
    expect(screen.getByTestId("lines-phase-run-exec-wo-kickoff-4")).toBeInTheDocument();
  });

  it("loads more in the Implement column after a scroll during a refresh", async () => {
    restoreHeights = stubElementHeights({ scrollHeight: 2000, clientHeight: 240 });
    const orders = Array.from({ length: 8 }, (_, index) =>
      dispatchDraftToImplement(kickoffDraft(index), new Date(Date.now() + index * 1000).toISOString()),
    );
    const fetchNextOpen = vi.fn();
    useFactoryWorkOrders.mockReturnValue({ data: orders });
    const board = {
      workOrders: orders,
      isLoading: false,
      isPlaceholderData: false,
      backlog: idleBoardPage(),
      open: { hasNextPage: true, isFetching: true, isFetchingNextPage: false, fetchNextPage: fetchNextOpen },
      done: idleBoardPage(),
    };
    useFactoryBoardWorkOrders.mockReturnValue(board);
    const view = renderLinesBoard();

    expect(implementPhaseCards()).toHaveLength(8);

    const scroller = screen.getByTestId("lines-phase-column-scroll-0");
    scroller.scrollTop = 1760;
    fireEvent.scroll(scroller);
    expect(fetchNextOpen).not.toHaveBeenCalled();

    useFactoryBoardWorkOrders.mockReturnValue({ ...board, open: { ...board.open, isFetching: false } });
    view.rerender(<LinesBoardSpecHarness path={`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`} />);

    await waitFor(() => expect(fetchNextOpen).toHaveBeenCalledTimes(1));
  });

  it("keeps Implement column scroll after a card opens and closes", async () => {
    restoreHeights = stubElementHeights({ scrollHeight: 2000, clientHeight: 240 });
    const orders = Array.from({ length: 8 }, (_, index) =>
      dispatchDraftToImplement(kickoffDraft(index), new Date(Date.now() + index * 1000).toISOString()),
    );
    useFactoryWorkOrders.mockReturnValue({ data: orders });
    useWorkOrder.mockReturnValue({ data: orders[0] });
    const user = userEvent.setup();
    renderLinesBoard();

    const scroller = screen.getByTestId("lines-phase-column-scroll-0");
    scroller.scrollTop = 1760;
    fireEvent.scroll(scroller);
    expect(scroller.scrollTop).toBe(1760);
    expect(screen.getByTestId("lines-backlog-column-scroll").scrollTop).toBe(0);

    await user.click(screen.getByRole("button", { name: "Open Kickoff task 0" }));

    expect(screen.getByTestId("work-order-split-run")).toBeInTheDocument();
    expect(screen.getByTestId("lines-phase-column-scroll-0").scrollTop).toBe(1760);
    expect(screen.getByTestId("lines-backlog-column-scroll").scrollTop).toBe(0);

    await user.click(within(screen.getByTestId("work-order-split-run")).getByRole("button", { name: "Close" }));
    await waitFor(() => {
      expect(screen.queryByTestId("work-order-split-run")).not.toBeInTheDocument();
    });

    expect(screen.getByTestId("lines-phase-column-scroll-0").scrollTop).toBe(1760);
    expect(screen.getByTestId("lines-backlog-column-scroll").scrollTop).toBe(0);
  });

  it("keeps Implement column scroll after a filter placeholder stretch", () => {
    restoreHeights = stubElementHeights({ scrollHeight: 2000, clientHeight: 240 });
    const orders = Array.from({ length: 8 }, (_, index) =>
      dispatchDraftToImplement(kickoffDraft(index), new Date(Date.now() + index * 1000).toISOString()),
    );
    useFactoryWorkOrders.mockReturnValue({ data: orders });
    useFactoryBoardWorkOrders.mockReturnValue({
      workOrders: orders,
      isLoading: false,
      isPlaceholderData: false,
      backlog: idleBoardPage(),
      open: idleBoardPage(),
      done: idleBoardPage(),
    });
    const view = renderLinesBoard();

    const scroller = screen.getByTestId("lines-phase-column-scroll-0");
    scroller.scrollTop = 1760;
    fireEvent.scroll(scroller);
    expect(scroller.scrollTop).toBe(1760);

    useFactoryBoardWorkOrders.mockReturnValue({
      workOrders: orders,
      isLoading: false,
      isPlaceholderData: true,
      backlog: idleBoardPage(),
      open: idleBoardPage(),
      done: idleBoardPage(),
    });
    view.rerender(<LinesBoardSpecHarness path={`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`} />);

    const pending = screen.getByTestId("lines-phase-column-scroll-0");
    pending.scrollTop = 40;
    fireEvent.scroll(pending);

    useFactoryBoardWorkOrders.mockReturnValue({
      workOrders: orders,
      isLoading: false,
      isPlaceholderData: false,
      backlog: idleBoardPage(),
      open: idleBoardPage(),
      done: idleBoardPage(),
    });
    view.rerender(<LinesBoardSpecHarness path={`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`} />);

    expect(screen.getByTestId("lines-phase-column-scroll-0").scrollTop).toBe(1760);
  });

  it("does not keep backlog scroll when the line changes", async () => {
    restoreHeights = stubElementHeights({ scrollHeight: 2000, clientHeight: 240 });
    const orders = Array.from({ length: 8 }, (_, index) => kickoffDraft(index));
    useFactoryWorkOrders.mockReturnValue({ data: orders });
    const user = userEvent.setup();
    render(
      <LinesBoardSpecHarness
        path={`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`}
        navigateTo={`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}?lineId=${REFUND_LINE_HOTFIX_ID}`}
      />,
    );

    const scroller = screen.getByTestId("lines-backlog-column-scroll");
    scroller.scrollTop = 1760;
    fireEvent.scroll(scroller);
    expect(scroller.scrollTop).toBe(1760);

    await user.click(screen.getByTestId("lines-test-navigate"));

    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}?lineId=${REFUND_LINE_HOTFIX_ID}`,
    );
    expect(screen.getByTestId("lines-backlog-column-scroll").scrollTop).toBe(0);

    await user.click(screen.getByTestId("lines-test-back"));

    expect(screen.getByTestId("lines-test-location")).toHaveTextContent(
      `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`,
    );
    expect(screen.getByTestId("lines-backlog-column-scroll").scrollTop).toBe(1760);
  });
});
