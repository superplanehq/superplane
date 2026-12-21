import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "bun:test";

import type {
  FactoriesFactory,
  FactoriesWorkOrder,
  OrganizationsDescribeOrganizationBillingResponse,
} from "@/api-client";

import {
  PRIMARY_FACTORY_ROUTE_SEGMENT,
  REFUND_FACTORY,
  REFUND_LINE_HOTFIX_ID,
  REFUND_LINE_PLAN_ID,
  DRAFT_WORK_ORDER,
  RUNNING_WORK_ORDER,
  factoryWithPlanning,
} from "../__fixtures__/factoryPageResponses";
import { MobileTaskTestHarness } from "../__fixtures__/MobileTaskTestHarness";

const useWorkOrder = vi.fn((): { data: FactoriesWorkOrder | undefined; isLoading: boolean; isError: boolean } => ({
  data: undefined,
  isLoading: true,
  isError: false,
}));

const {
  onDispatch,
  dispatchingIds,
  canUpdateWorkOrder,
  updateAssignees,
  findPlanningSession,
  sendPlanningMessage,
  answerPlanningSurvey,
  liveCanvas,
} = vi.hoisted(() => ({
  onDispatch: vi.fn(),
  dispatchingIds: { current: new Set<string>() },
  canUpdateWorkOrder: { current: true },
  updateAssignees: vi.fn(),
  findPlanningSession: vi.fn(),
  sendPlanningMessage: vi.fn(),
  answerPlanningSurvey: vi.fn(),
  liveCanvas: { current: undefined as unknown },
}));

vi.mock("../pages/planningSessionClient", () => ({
  findPlanningSessionByWorkOrder: (...args: unknown[]) => findPlanningSession(...args),
  sendPlanningSessionMessage: (...args: unknown[]) => sendPlanningMessage(...args),
  answerPlanningSessionSurvey: (...args: unknown[]) => answerPlanningSurvey(...args),
}));

vi.mock("../pages/usePlanningSessionLiveRun", () => ({
  usePlanningSessionLiveRun: (_organizationId: string, view: unknown) => ({ view, run: undefined }),
}));

vi.mock("../pages/work-order-split-run/useSplitRunLiveCanvas", () => ({
  useSplitRunLiveCanvas: () =>
    liveCanvas.current ?? { enabled: false, isError: false, isLoading: false, canvas: undefined, stream: [] },
}));

vi.mock("@/hooks/useFactoryData", () => ({
  useFactory: () => ({ data: REFUND_FACTORY, isPending: false, isError: false, refetch: vi.fn() }),
  useWorkOrder: () => useWorkOrder(),
  useWorkOrderArtifacts: () => ({ data: [] }),
  useFactoryAutomations: () => ({ data: [] }),
  useWorkOrderEvents: () => ({ data: { pages: [] } }),
  useCloseWorkOrder: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useDispatchWorkOrder: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useUpdateWorkOrderStatus: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useUpdateWorkOrder: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useUpdateWorkOrderAssignees: () => ({ mutateAsync: updateAssignees, isPending: false }),
}));

vi.mock("@/hooks/useFactoryPRFeedbackData", () => ({
  useFactoryPRFeedbackHandlers: () => ({ data: [] }),
}));

vi.mock("@/hooks/useWorkOrderCardActions", () => ({
  useWorkOrderCardActions: () => ({
    dispatchingOrderIds: dispatchingIds.current,
    isAssigneesSaving: false,
    onDispatch,
    onAssigneesSave: vi.fn(),
  }),
}));

vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({ canAct: () => canUpdateWorkOrder.current, currentUserId: "user-1", isLoading: false }),
}));

vi.mock("@/lib/toast", () => ({
  showSuccessToast: vi.fn(),
  showErrorToast: vi.fn(),
}));

vi.mock("@/hooks/useOrganizationData", () => ({
  useOrganizationUsers: () => ({
    data: [
      {
        metadata: { id: "user-1", email: "casey@example.com" },
        spec: { displayName: "Casey Reviewer" },
      },
    ],
    isLoading: false,
  }),
}));

vi.mock("@/hooks/useFactoryIntakeData", () => ({
  useFactoryIntakes: () => ({ data: [] }),
}));

beforeAll(() => {
  Element.prototype.hasPointerCapture ??= () => false;
  Element.prototype.setPointerCapture ??= () => {};
  Element.prototype.releasePointerCapture ??= () => {};
  Element.prototype.scrollIntoView ??= () => {};
});

const originalFetch = globalThis.fetch.bind(globalThis);
let cursorAccess: boolean;
let invalidCursorDefault: boolean;

function mockLineCatalog(catalog: object | ((url: URL) => object)) {
  vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
    const request = input instanceof Request ? input : new Request(input, init);
    const url = new URL(request.url);
    if (url.pathname.endsWith("/line-runner-models")) {
      return Response.json(typeof catalog === "function" ? catalog(url) : catalog);
    }
    return originalFetch(input, init);
  });
}

beforeEach(() => {
  cursorAccess = true;
  invalidCursorDefault = false;
  mockLineCatalog({
    models: [
      { id: "claude-opus-4-6", name: "claude-opus-4-6" },
      { id: "long-model", name: "Anthropic Claude Opus 4.6 with extended context" },
    ],
  });
});

afterEach(() => vi.unstubAllGlobals());

function renderTask(
  entry: string | { pathname: string; search?: string; state?: unknown },
  factory: FactoriesFactory = REFUND_FACTORY,
  billing?: OrganizationsDescribeOrganizationBillingResponse,
) {
  return render(<MobileTaskTestHarness {...{ entry, factory, billing, cursorAccess, invalidCursorDefault }} />);
}

function resetPlanningSession() {
  findPlanningSession.mockReset();
  findPlanningSession.mockResolvedValue(null);
  sendPlanningMessage.mockReset();
  answerPlanningSurvey.mockReset();
  liveCanvas.current = undefined;
}

describe("MobileTaskDetailPage back link", () => {
  beforeEach(() => {
    resetPlanningSession();
    useWorkOrder.mockReset();
    useWorkOrder.mockReturnValue({ data: undefined, isLoading: true, isError: false });
    onDispatch.mockReset();
    dispatchingIds.current = new Set();
    canUpdateWorkOrder.current = true;
    updateAssignees.mockReset();
    updateAssignees.mockResolvedValue({ assignees: [] });
  });

  it.each([
    { column: "verify", suffix: "?column=verify" },
    { column: undefined, suffix: "" },
  ])("returns to the selected line with column $column from navigation state", async ({ column, suffix }) => {
    renderTask({
      pathname: `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/task/42`,
      state: { lineId: REFUND_LINE_HOTFIX_ID, column },
    });
    await userEvent.setup().click(screen.getByTestId("mobile-task-back"));
    const location = screen.getByTestId("mobile-task-location");
    expect(location).toHaveTextContent(`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}${suffix}`);
    if (!column) expect(location).not.toHaveTextContent("column=");
  });

  it("returns to the line in the task URL when that line still exists", async () => {
    const user = userEvent.setup();
    renderTask(`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/task/42?lineId=${REFUND_LINE_HOTFIX_ID}`);

    await user.click(screen.getByTestId("mobile-task-back"));

    expect(screen.getByTestId("mobile-task-location")).toHaveTextContent(
      `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`,
    );
  });

  it("does not open the first line while a refreshed task is loading", async () => {
    const user = userEvent.setup();
    renderTask(`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/task/42`);

    const back = screen.getByTestId("mobile-task-back");
    expect(back).toBeDisabled();
    await user.click(back);

    expect(screen.queryByTestId("mobile-task-location")).toBeNull();
    expect(screen.getByText("Loading task…")).toBeTruthy();
  });

  it("returns to the task dispatch line after a refresh", async () => {
    useWorkOrder.mockReturnValue({
      data: {
        id: "wo-42",
        number: "42",
        title: "Fix refund rounding",
        lineDispatches: [
          { id: "dispatch-hotfix", createdAt: "2026-09-28T00:00:00.000Z", line: { id: REFUND_LINE_HOTFIX_ID } },
        ],
      },
      isLoading: false,
      isError: false,
    });
    const user = userEvent.setup();
    renderTask(`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/task/42`);

    await user.click(screen.getByTestId("mobile-task-back"));

    expect(screen.getByTestId("mobile-task-location")).toHaveTextContent(
      `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`,
    );
  });

  it("ignores a deleted line id and uses the task dispatch line", async () => {
    useWorkOrder.mockReturnValue({
      data: {
        id: "wo-42",
        number: "42",
        title: "Fix refund rounding",
        lineDispatches: [
          { id: "dispatch-plan", createdAt: "2026-09-28T00:00:00.000Z", line: { id: REFUND_LINE_PLAN_ID } },
        ],
      },
      isLoading: false,
      isError: false,
    });
    const user = userEvent.setup();
    renderTask(`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/task/42?lineId=deleted-line`);

    await user.click(screen.getByTestId("mobile-task-back"));

    expect(screen.getByTestId("mobile-task-location")).toHaveTextContent(
      `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`,
    );
  });
});

const PLAN_LINE_NAME = "plan-and-implement";

function expectDraftDispatch(model?: string, thinkingLevel?: string) {
  expect(onDispatch).toHaveBeenLastCalledWith(DRAFT_WORK_ORDER.id, { lineName: PLAN_LINE_NAME, model, thinkingLevel });
}

function renderDraft(factory: FactoriesFactory = REFUND_FACTORY, search = `?lineId=${REFUND_LINE_PLAN_ID}`) {
  useWorkOrder.mockReturnValue({ data: DRAFT_WORK_ORDER, isLoading: false, isError: false });
  return renderTask(
    `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/task/${DRAFT_WORK_ORDER.number}${search}`,
    factory,
  );
}

const PAUSED_BILLING = {
  hostedExecutionAllowed: false,
  hostedCreditAvailable: false,
  polarSubscriptionStatus: "paused",
};

describe("MobileTaskDetailPage model select", () => {
  beforeEach(() => {
    resetPlanningSession();
    useWorkOrder.mockReset();
    onDispatch.mockReset();
    dispatchingIds.current = new Set();
    canUpdateWorkOrder.current = true;
    updateAssignees.mockReset();
    updateAssignees.mockResolvedValue({ assignees: [] });
  });

  it("shows a model control next to Start on a draft when planning is on", () => {
    renderDraft();

    expect(screen.getByTestId("split-run-draft-model")).toHaveAccessibleName(/openai\/gpt-6.1-sol.*High.*Default/);
    expect(screen.getByRole("button", { name: "Start" })).toBeEnabled();
  });

  it.each([true, false])("offers and starts with the execution owner's models when assigned=%s", async (assigned) => {
    const order = { ...DRAFT_WORK_ORDER, assignees: assigned ? [{ id: "owner", name: "Task Owner" }] : [] };
    useWorkOrder.mockReturnValue({ data: order, isLoading: false, isError: false });
    mockLineCatalog((url) => {
      const model = url.searchParams.get("orderId") === order.id ? "owner-model" : "caller-model";
      return { models: [{ id: model, name: model }] };
    });
    const user = userEvent.setup();
    renderTask(`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/task/${order.number}?lineId=${REFUND_LINE_PLAN_ID}`);
    await user.click(screen.getByTestId("split-run-draft-model"));
    const expectedModel = assigned ? "owner-model" : "caller-model";
    await user.click(await screen.findByRole("menuitem", { name: expectedModel }));
    await user.click(screen.getByRole("button", { name: "Start" }));
    expect(onDispatch).toHaveBeenCalledWith(order.id, {
      lineName: PLAN_LINE_NAME,
      model: expectedModel,
      thinkingLevel: undefined,
    });
  });

  it("blocks a regular Start and shows the billing reason when the subscription is paused", async () => {
    useWorkOrder.mockReturnValue({ data: DRAFT_WORK_ORDER, isLoading: false, isError: false });
    renderTask(
      `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/task/${DRAFT_WORK_ORDER.number}?lineId=${REFUND_LINE_PLAN_ID}`,
      REFUND_FACTORY,
      PAUSED_BILLING,
    );

    const start = screen.getByRole("button", { name: "Start" });
    expect(start).toBeDisabled();
    expect(screen.getByRole("heading", { name: "Subscription paused" })).toBeVisible();
    expect(
      screen.getByText("This agent run is blocked. Resume the subscription in Billing to run agents."),
    ).toBeVisible();
    await userEvent.setup().click(start);
    expect(onDispatch).not.toHaveBeenCalled();
  });

  it("starts a Verify handoff without a model when the subscription is paused", async () => {
    const order = { ...DRAFT_WORK_ORDER, pendingHandoff: { column: "verify", lineId: REFUND_LINE_PLAN_ID } };
    useWorkOrder.mockReturnValue({ data: order, isLoading: false, isError: false });
    mockLineCatalog({ catalogStatus: "unavailable", models: [] });
    renderTask(
      `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/task/${order.number}?lineId=${REFUND_LINE_PLAN_ID}`,
      { ...REFUND_FACTORY, onboarding: { codexSubscription: true, subscriptionProvider: "cursor" } },
      PAUSED_BILLING,
    );

    const start = screen.getByRole("button", { name: "Start" });
    expect(start).toBeEnabled();
    expect(screen.queryByRole("heading", { name: "Subscription paused" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-draft-model")).not.toBeInTheDocument();
    await userEvent.setup().click(start);
    expectDraftDispatch();
  });

  it("uses the assignee's funding when hosted credits are empty", async () => {
    const order = { ...DRAFT_WORK_ORDER, assignees: [{ id: "owner", name: "Task Owner" }] };
    useWorkOrder.mockReturnValue({ data: order, isLoading: false, isError: false });
    mockLineCatalog((url) => ({
      catalogStatus: "ready",
      effectiveDefaultModelId: "composer",
      models: [{ id: "composer", name: "Composer" }],
      usesHostedFunding: url.searchParams.get("orderId") !== order.id,
    }));
    renderTask(
      `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/task/${order.number}?lineId=${REFUND_LINE_PLAN_ID}`,
      { ...REFUND_FACTORY, onboarding: { codexSubscription: true, subscriptionProvider: "cursor" } },
      { hostedExecutionAllowed: true, hostedCreditAvailable: false },
    );

    await screen.findByTestId("split-run-draft-model");
    const start = screen.getByRole("button", { name: "Start" });
    expect(start).toBeEnabled();
    await userEvent.setup().click(start);
    expectDraftDispatch();
  });

  it("opens model and thinking choices in one menu and updates the closed label", async () => {
    const user = userEvent.setup();
    renderDraft();

    await user.click(screen.getByTestId("split-run-draft-model"));

    expect(screen.getByRole("menuitem", { name: "Default (openai/gpt-6.1-sol)" })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "Default (High)" })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "claude-opus-4-6" })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "Low" })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "Medium" })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "High" })).toBeInTheDocument();

    await user.click(screen.getByRole("menuitem", { name: "claude-opus-4-6" }));

    expect(screen.getByTestId("split-run-draft-model")).toHaveAccessibleName(/claude-opus-4-6.*High \(Default\)/);
  });

  it("keeps the full model name in the accessible label", async () => {
    const user = userEvent.setup();
    renderDraft();

    await user.click(screen.getByTestId("split-run-draft-model"));
    await user.click(screen.getByRole("menuitem", { name: "Anthropic Claude Opus 4.6 with extended context" }));

    expect(
      screen.getByRole("button", { name: /Anthropic Claude Opus 4.6 with extended context.*High/ }),
    ).toBeInTheDocument();
  });

  it("opens the selector without creating overrides and starts with saved defaults", async () => {
    const user = userEvent.setup();
    renderDraft();

    await user.click(screen.getByTestId("split-run-draft-model"));
    await user.keyboard("{Escape}");

    await user.click(screen.getByRole("button", { name: "Start" }));

    expectDraftDispatch();
  });

  it("sends the chosen model and thinking level when Start runs", async () => {
    const user = userEvent.setup();
    renderDraft();

    await user.click(screen.getByTestId("split-run-draft-model"));
    await user.click(screen.getByRole("menuitem", { name: "High" }));
    await user.click(screen.getByTestId("split-run-draft-model"));
    await user.click(screen.getByRole("menuitem", { name: "claude-opus-4-6" }));
    await user.click(screen.getByRole("button", { name: "Start" }));

    expectDraftDispatch("claude-opus-4-6", "high");
    await user.click(screen.getByRole("button", { name: "Save defaults" }));
    expect(screen.getByTestId("split-run-draft-model")).toHaveAccessibleName(/claude-opus-4-6.*High$/);
    await user.click(screen.getByTestId("split-run-draft-model"));
    await user.click(screen.getByRole("menuitem", { name: "Default (saved-model)" }));
    await user.click(screen.getByRole("button", { name: "Start" }));
    expectDraftDispatch(undefined, "high");
  });

  it.each(["model", "thinking"])(
    "refreshes the inherited field and clears an independent %s override",
    async (field) => {
      const user = userEvent.setup();
      renderDraft();
      await user.click(screen.getByTestId("split-run-draft-model"));
      await user.click(screen.getByRole("menuitem", { name: field === "model" ? "claude-opus-4-6" : "High" }));
      await user.click(screen.getByRole("button", { name: "Save defaults" }));
      expect(screen.getByTestId("split-run-draft-model")).toHaveAccessibleName(
        field === "model" ? /claude-opus-4-6.*Low \(Default\)/ : /saved-model.*Default.*High$/,
      );
      await user.click(screen.getByRole("button", { name: "Start" }));
      expectDraftDispatch(field === "model" ? "claude-opus-4-6" : undefined, field === "thinking" ? "high" : undefined);
      await user.click(screen.getByTestId("split-run-draft-model"));
      await user.click(screen.getByRole("menuitem", { name: "Use defaults" }));
      expect(screen.getByTestId("split-run-draft-model")).toHaveAccessibleName(/saved-model.*Default.*Low \(Default\)/);
      await user.click(screen.getByRole("button", { name: "Start" }));
      expectDraftDispatch();
    },
  );

  it("does not start with a model from the previous line", async () => {
    const user = userEvent.setup();
    renderDraft();

    await user.click(screen.getByTestId("split-run-draft-model"));
    await user.click(screen.getByRole("menuitem", { name: "High" }));
    await user.click(screen.getByTestId("split-run-draft-model"));
    await user.click(screen.getByRole("menuitem", { name: "claude-opus-4-6" }));
    await user.click(screen.getByTestId("mobile-task-test-line"));

    expect(screen.getByTestId("split-run-draft-model")).toHaveAccessibleName(/High \(Default\)/);
    await user.click(screen.getByRole("button", { name: "Start" }));

    expect(onDispatch).toHaveBeenCalledWith(DRAFT_WORK_ORDER.id, {
      lineName: "hotfix",
      model: undefined,
      thinkingLevel: undefined,
    });
  });

  it("hides the model control on a running task", () => {
    useWorkOrder.mockReturnValue({ data: RUNNING_WORK_ORDER, isLoading: false, isError: false });
    renderTask(
      `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/task/${RUNNING_WORK_ORDER.number}?lineId=${REFUND_LINE_PLAN_ID}`,
    );

    expect(screen.queryByTestId("split-run-draft-model")).not.toBeInTheDocument();
  });

  it("hides the model control and omits thinking when planning is off", async () => {
    const user = userEvent.setup();
    renderDraft(factoryWithPlanning(REFUND_FACTORY, { enabled: false, clarity: false, confidence: false }));

    expect(screen.queryByTestId("split-run-draft-model")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Start" }));

    expectDraftDispatch();
  });

  it.each([
    [false, false],
    [false, true],
    [true, true],
  ])("starts a script-only or Grok Build line: catalog %s, access %s", async (hasDefault, access) => {
    const user = userEvent.setup();
    cursorAccess = access;
    const catalog = { catalogStatus: "ready", effectiveDefaultModelId: "composer", models: [{ id: "composer" }] };
    mockLineCatalog(hasDefault ? catalog : { models: [] });
    const factory = factoryWithPlanning(REFUND_FACTORY, { enabled: false, clarity: false, confidence: false });
    renderDraft({ ...factory, onboarding: { codexSubscription: true, subscriptionProvider: "cursor" } });
    await waitFor(() => expect(screen.getByRole("button", { name: "Start" })).toBeEnabled());
    expect(Boolean(screen.queryByTestId("split-run-draft-model"))).toBe(hasDefault);
    await user.click(screen.getByRole("button", { name: "Start" }));
    expectDraftDispatch();
  });

  it("keeps the regular planning controls for a line without Grok Build stages", async () => {
    cursorAccess = false;
    renderDraft({ ...REFUND_FACTORY, onboarding: { codexSubscription: true, subscriptionProvider: "cursor" } });
    const picker = await screen.findByTestId("split-run-draft-model");
    expect(picker).toHaveAccessibleName(/Thinking: High \(Default\)/);
    await userEvent.click(picker);
    expect(screen.getByRole("menuitem", { name: "claude-opus-4-6" })).toBeVisible();
  });

  it("keeps Start disabled when the Grok Build catalog is unavailable", async () => {
    mockLineCatalog({ catalogStatus: "unavailable", models: [] });
    renderDraft({ ...REFUND_FACTORY, onboarding: { codexSubscription: true, subscriptionProvider: "cursor" } });
    await screen.findByTestId("split-run-draft-model");
    expect(screen.getByRole("button", { name: "Start" })).toBeDisabled();
  });

  it("allows Start without a shared Grok Build model and dispatches a chosen model when planning is off", async () => {
    const user = userEvent.setup();
    const factory = factoryWithPlanning(REFUND_FACTORY, { enabled: false, clarity: false, confidence: false });
    invalidCursorDefault = true;
    mockLineCatalog({
      catalogStatus: "ready",
      models: [{ id: "composer", name: "Composer", cursorVariants: [{ id: "effort-high", name: "High effort" }] }],
    });
    renderDraft({ ...factory, onboarding: { codexSubscription: true, subscriptionProvider: "cursor" } });
    const selectModel = await screen.findByTestId("split-run-draft-model");
    const start = screen.getByRole("button", { name: "Start" });
    expect(start).toBeEnabled();
    await user.click(start);
    expect(onDispatch.mock.lastCall?.[1].model).toBeUndefined();
    await user.click(selectModel);
    await user.click(await screen.findByRole("menuitem", { name: "Composer" }));
    await user.click(screen.getByTestId("split-run-draft-model"));
    await user.click(screen.getByRole("menuitem", { name: "High effort" }));
    await user.click(screen.getByRole("button", { name: "Start" }));
    expect(onDispatch).toHaveBeenLastCalledWith(DRAFT_WORK_ORDER.id, {
      lineName: PLAN_LINE_NAME,
      model: "composer",
      cursorVariant: "effort-high",
      thinkingLevel: undefined,
    });
  });

  it("disables the model control while start is busy", () => {
    dispatchingIds.current = new Set([DRAFT_WORK_ORDER.id ?? ""]);
    renderDraft();

    expect(screen.getByTestId("split-run-draft-model")).toBeDisabled();
    expect(screen.getByRole("button", { name: "Start" })).toBeDisabled();
  });

  it("keeps Start disabled and does not list models from another line when the start line has no name", async () => {
    renderDraft(
      {
        ...REFUND_FACTORY,
        lines: [
          { id: REFUND_LINE_PLAN_ID, name: " " },
          { id: REFUND_LINE_HOTFIX_ID, name: "hotfix" },
        ],
      },
      `?lineId=${REFUND_LINE_PLAN_ID}`,
    );

    expect(screen.getByRole("button", { name: "Start" })).toBeDisabled();
    await userEvent.setup().click(screen.getByTestId("split-run-draft-model"));
    expect(screen.queryByRole("menuitem", { name: "claude-opus-4-6" })).not.toBeInTheDocument();
  });
});
