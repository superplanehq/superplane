import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, renderHook, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ComponentProps } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";

import { ThemeProvider } from "@/contexts/ThemeProvider";
import type * as FactoryData from "@/hooks/useFactoryData";
import { factoryQueryKeys, useDispatchWorkOrder } from "@/hooks/useFactoryData";
import { factoryStageRunsKey } from "@/hooks/useFactoryStageRuns";
import { canvasKeys } from "@/hooks/useCanvasData";
import { unmockedSrc } from "@/test/unmockedModule";
import { TooltipProvider } from "@/ui/tooltip";
import { FEATURE_FACTORY_PULL_REQUEST_MERGE, FEATURE_TASK_CHAT } from "@/lib/experimentalFeatures";
import { organizationBillingQueryKey } from "@/hooks/useOrganizationBilling";
import { factoryLineRunnerModelsQueryKey } from "@/hooks/useFactoryLineRunnerModels";
import type { FactoriesFactory, OrganizationsDescribeOrganizationBillingResponse } from "@/api-client";
import { CursorSubscriptionAccessContext } from "../../subscriptions/subscriptionActionContext";

import type { PlanningSessionPayload } from "../planningSessionView";

const factoryPlanning = { current: { enabled: true, clarity: true, confidence: true } };
const factoryOnboarding: { current?: FactoriesFactory["onboarding"] } = {};
const factoryLines: { current?: FactoriesFactory["lines"] } = {};
const billingProductEnabled = { current: true };
const refinementModels = {
  current: [] as Array<{ value: string; label: string }>,
};

vi.mock("../../useWorkOrderRefinementModels", () => ({
  useWorkOrderRefinementModels: () => ({ defaultModel: "", options: refinementModels.current, isLoading: false }),
}));

vi.mock("@/hooks/useBillingProductEnabled", () => ({
  useBillingProductEnabled: () => billingProductEnabled.current,
}));
const { closeMutateAsync } = vi.hoisted(() => ({
  closeMutateAsync: vi.fn(),
}));
const mergeability = {
  current: {
    canMerge: true,
    allowedMethods: ["MERGE_METHOD_SQUASH", "MERGE_METHOD_REBASE"],
    headSha: "abc123",
  } as {
    canMerge: boolean;
    blockedReason?: string;
    message?: string;
    allowedMethods: string[];
    headSha: string;
  },
};

vi.mock("@/hooks/useFactoryData", () => {
  const actual = unmockedSrc<typeof FactoryData>("hooks/useFactoryData");
  return {
    ...actual,
    useFactory: () => ({
      data: {
        id: "factory-1",
        planning: factoryPlanning.current,
        onboarding: factoryOnboarding.current,
        lines: factoryLines.current,
      },
      isPending: false,
    }),
    useCloseWorkOrder: () => ({ mutateAsync: closeMutateAsync, isPending: false }),
  };
});

vi.mock("@/lib/toast", () => ({
  showSuccessToast: vi.fn(),
  showErrorToast: vi.fn(),
}));

vi.mock("@/hooks/useFactoryPullRequestMergeability", () => ({
  useFactoryPullRequestMergeability: () => ({ data: mergeability.current }),
}));

const useLiveLogStreamMock = vi.fn();
const findPlanningSessionMock = vi.fn<(...args: unknown[]) => Promise<PlanningSessionPayload | null>>(async () => null);

const taskChatFeature = vi.hoisted(() => ({ on: true }));

vi.mock("@/hooks/useExperimentalFeature", () => ({
  useExperimentalFeature: () => ({
    has: (feature: string) =>
      feature === FEATURE_FACTORY_PULL_REQUEST_MERGE || (feature === FEATURE_TASK_CHAT && taskChatFeature.on),
    enabledExperimentalFeatures: [],
    isLoading: false,
  }),
}));

vi.mock("@monaco-editor/react", () => ({
  default: ({ value }: { value?: string }) => <pre data-testid="monaco-stub">{value}</pre>,
}));

vi.mock("@/ui/CanvasPage/RunnerLiveLogDialog/useLiveLogStream", () => ({
  useLiveLogStream: (...args: unknown[]) => useLiveLogStreamMock(...args),
}));

import { showSuccessToast } from "@/lib/toast";

import {
  DRAFT_WORK_ORDER,
  FACTORIES_ORGANIZATION_ID,
  FAILED_WORK_ORDER,
  INGEST_DRAFT_WORK_ORDER,
  OPEN_WORK_ORDER,
  PRIMARY_FACTORY_ID,
  PRIMARY_FACTORY_KEY,
  REFUND_FACTORY_LINES,
  REFUND_LINE_HOTFIX_ID,
  REFUND_LINE_PLAN_ID,
  RUNNING_WORK_ORDER,
} from "../../__fixtures__/factoryPageResponses";
import {
  BOARD_DONE_REJECTED_ORDER,
  BOARD_IMPLEMENT_FAILED_ORDER,
  BOARD_IMPLEMENT_NOTIFY_ORDER,
} from "../../__fixtures__/lineMetricsBoardOrders";
import {
  LINE_BOARD_DONE_RECEIPTS_ORDER,
  LINE_BOARD_VERIFY_ENUM_ORDER,
} from "../../__fixtures__/lineMetricsFactoriesFixture";
import { OPEN_WORK_ORDER_CHECKS, VERIFY_STEP_CHECKS } from "../../__fixtures__/workOrderCheckFixtures";
import { factorySettingsSectionPath } from "../../lib/factoryPagePaths";
import { SPEC_ARTIFACT_NAME } from "../../lib/intentDocument";
import type { BacklogAnalysisRun } from "../../lib/backlogAnalysis";
import { REVIEW_CANDIDATE_WORK_ORDERS } from "../onboarding/first-run/reviewCandidates";
import { idleLiveLogStream } from "./PhaseLogCard.testHelpers";
import { LiveHeaderSpendProvider } from "./liveHeaderSpendContext";
import { AutomationsConsoleVariant } from "./redesign/AutomationsConsoleVariant";
import { WorkOrderSplitRunPopup } from "./WorkOrderSplitRunPopup";
import { buildSplitRunFooter } from "./splitRunFooter";
import { SPLIT_RUN_RUNNING, splitRunFixtureForWorkOrder, type SplitRunFixture } from "./splitRunMocks";
import { WORK_ORDER_FULL_PAGE_STORAGE_KEY } from "./workOrderFullPagePreference";

function planningRunForSpend(
  executionId: string,
  state: "STATE_STARTED" | "STATE_FINISHED" = "STATE_STARTED",
): BacklogAnalysisRun {
  return {
    canvasId: "canvas-plan",
    workOrderId: DRAFT_WORK_ORDER.id ?? "",
    run: {
      id: `run-${executionId}`,
      state,
      result: state === "STATE_FINISHED" ? "RESULT_PASSED" : undefined,
      executions: [{ id: executionId }],
    },
  };
}

function withPublishedSpec(fixture: SplitRunFixture): SplitRunFixture {
  const spec = {
    id: "art-spec-test",
    type: "TYPE_MARKDOWN" as const,
    data: {
      name: SPEC_ARTIFACT_NAME,
      title: SPEC_ARTIFACT_NAME,
      body: "# Spec\n\n## Executive summary\n\nA published plan.\n",
    },
  };
  const [first, ...rest] = fixture.phases;
  if (!first) {
    return fixture;
  }
  return { ...fixture, phases: [{ ...first, artifacts: [...first.artifacts, spec] }, ...rest] };
}

function fixtureWithReviewPullRequest(state: "STATE_OPEN" | "STATE_MERGED"): SplitRunFixture {
  const fixture = splitRunFixtureForWorkOrder(OPEN_WORK_ORDER);
  const [first, ...rest] = fixture.phases;
  if (!first) {
    return fixture;
  }
  return {
    ...fixture,
    phases: [
      {
        ...first,
        stream: [
          ...first.stream,
          {
            id: "pr-review-line",
            at: "now",
            componentName: "Pull request",
            status: "passed",
            pullRequest: {
              id: "pr-open",
              provider: "PROVIDER_GITHUB",
              url: "https://github.com/superplanehq/superplane/pull/6812",
              number: "6812",
              state,
            },
          },
        ],
      },
      ...rest,
    ],
  };
}

function renderPopup(
  props: ComponentProps<typeof WorkOrderSplitRunPopup>,
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } }),
) {
  const ui = (next: ComponentProps<typeof WorkOrderSplitRunPopup>) => (
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <ThemeProvider>
          <TooltipProvider>
            <CursorSubscriptionAccessContext.Provider value={{ enabled: true }}>
              <WorkOrderSplitRunPopup {...next} />
            </CursorSubscriptionAccessContext.Provider>
          </TooltipProvider>
        </ThemeProvider>
      </MemoryRouter>
    </QueryClientProvider>
  );
  const view = render(ui(props));
  return {
    ...view,
    queryClient: client,
    rerenderPopup: (next: ComponentProps<typeof WorkOrderSplitRunPopup> = props) => view.rerender(ui(next)),
  };
}

function renderSplitRun() {
  return renderPopup({ fixture: SPLIT_RUN_RUNNING });
}

/**
 * The draft fixture starts on "plan-and-implement"; mark its line as hosted.
 * Hosted runnerClaudeCode, runnerCodex, and runnerOpenRouter lines return
 * plain model IDs, so the footer must follow the response funding flag.
 */
function seedHostedLineModels(client: QueryClient) {
  client.setQueryData(
    factoryLineRunnerModelsQueryKey(FACTORIES_ORGANIZATION_ID, PRIMARY_FACTORY_ID, "plan-and-implement"),
    { models: [{ id: "claude-sonnet-4-6", name: "claude-sonnet-4-6" }], usesHostedFunding: true },
  );
}

function liveUsageTelemetry(inputTokens: number, totalCostUsd: number) {
  return {
    num_turns: 1,
    usage: {
      input_tokens: inputTokens,
      output_tokens: 0,
      cache_read_input_tokens: 0,
      cache_creation_input_tokens: 0,
      reasoning_tokens: 0,
      total_cost_usd: totalCostUsd,
    },
    tool_counts: { bash: 1 },
    turns: [
      {
        turn: 1,
        usage: {
          input_tokens: inputTokens,
          output_tokens: 0,
          cache_read_input_tokens: 0,
          cache_creation_input_tokens: 0,
          reasoning_tokens: 0,
        },
        tools: [{ kind: "bash", text: "git status" }],
      },
    ],
  };
}

function runningImplementWithZeroSavedSpend(): SplitRunFixture {
  const fixture = splitRunFixtureForWorkOrder({
    ...RUNNING_WORK_ORDER,
    totalTokens: "0",
    totalCostCents: "0",
    usageByModel: [],
    usageByMachineType: [],
  });
  return {
    ...fixture,
    costUsd: "$0.00",
    tokensLabel: "0 tokens",
    usageByModel: [],
    usageByMachineType: [],
    phases: fixture.phases.map((phase) =>
      phase.id.startsWith("implement")
        ? {
            ...phase,
            canvasKey: null,
            costCents: "0",
            totalTokens: "0",
            appId: "canvas-1",
            stream: [
              {
                id: "impl-agent",
                nodeId: "impl-agent",
                at: "12:00",
                componentName: "Agent",
                component: "runnerClaudeCode",
                executionId: "exec-1",
                status: "running" as const,
              },
            ],
          }
        : phase,
    ),
  };
}

describe("WorkOrderSplitRunPopup", () => {
  afterEach(() => vi.unstubAllGlobals());

  beforeEach(() => {
    window.localStorage.clear();
    billingProductEnabled.current = true;
    factoryPlanning.current = { enabled: true, clarity: true, confidence: true };
    factoryOnboarding.current = undefined;
    factoryLines.current = undefined;
    refinementModels.current = [];
    useLiveLogStreamMock.mockReset();
    useLiveLogStreamMock.mockReturnValue(idleLiveLogStream(vi.fn()));
    findPlanningSessionMock.mockReset();
    findPlanningSessionMock.mockResolvedValue(null);
    closeMutateAsync.mockReset().mockResolvedValue({});
    vi.mocked(showSuccessToast).mockReset();
    mergeability.current = {
      canMerge: true,
      allowedMethods: ["MERGE_METHOD_SQUASH", "MERGE_METHOD_REBASE"],
      headSha: "abc123",
    };
  });

  it.each([undefined, "inspect-task", "other-automation"])(
    "starts an eligible Backlog automation from a draft popup with previous automation=%s",
    async (previousAutomationId) => {
      const originalFetch = globalThis.fetch.bind(globalThis);
      const requests: unknown[] = [];
      vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
        const request = input instanceof Request ? input : new Request(input, init);
        const path = new URL(request.url).pathname;
        if (path === `/api/v1/factories/${PRIMARY_FACTORY_ID}/orders/${DRAFT_WORK_ORDER.id}/artifacts`) {
          return Response.json({ artifacts: [] });
        }
        if (path === `/api/v1/factories/${PRIMARY_FACTORY_ID}/orders/${DRAFT_WORK_ORDER.id}`) {
          return Response.json({ order: DRAFT_WORK_ORDER });
        }
        if (
          request.method === "POST" &&
          path === `/api/v1/factories/${PRIMARY_FACTORY_ID}/custom-automations/inspect-task:run`
        ) {
          requests.push(await request.json());
          return Response.json({ runId: "first-run" });
        }
        return originalFetch(input, init);
      });
      const props = {
        organizationId: FACTORIES_ORGANIZATION_ID,
        factoryId: PRIMARY_FACTORY_ID,
        orderId: DRAFT_WORK_ORDER.id,
        fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, {
          demoArtifacts: false,
          backlogCustomRuns: previousAutomationId
            ? [
                {
                  canvasId: previousAutomationId,
                  workOrderId: DRAFT_WORK_ORDER.id!,
                  run: { id: "previous-run", state: "STATE_FINISHED", result: "RESULT_PASSED" },
                },
              ]
            : [],
        }),
        manualCustomAutomations: [
          { id: "inspect-task", name: "Inspect task", columnKey: "backlog" as const },
          { id: "inspect-pr", name: "Inspect pull request", columnKey: "verify" as const },
        ],
        canUpdate: true,
      };
      const popup = renderPopup(props);
      const backlog = await screen.findByRole("region", { name: "Backlog automations" });
      await userEvent.click(within(backlog).getByRole("button", { name: /Backlog automations/ }));
      expect(within(backlog).queryByText("Inspect pull request")).not.toBeInTheDocument();
      await userEvent.click(within(backlog).getByRole("button", { name: "Run" }));
      await waitFor(() => expect(requests).toEqual([{ workOrderId: DRAFT_WORK_ORDER.id }]));

      popup.rerenderPopup({ ...props, canUpdate: false });
      expect(screen.queryByRole("button", { name: "Run" })).not.toBeInTheDocument();
    },
  );

  it("shows a failed Backlog run before a planning session exists and clears it for a newer run", async () => {
    const failed: BacklogAnalysisRun = {
      canvasId: "backlog-canvas",
      workOrderId: DRAFT_WORK_ORDER.id!,
      run: {
        id: "backlog-failed",
        createdAt: "2026-11-02T10:00:00Z",
        state: "STATE_FINISHED",
        result: "RESULT_FAILED",
        errors: [
          'model "gpt-5.4": the selected model is unavailable for this task owner; select another model or clear the override',
        ],
      },
    };
    const props = {
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      orderId: DRAFT_WORK_ORDER.id,
      fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER),
      analysisRuns: [failed],
    };
    const popup = renderPopup(props);

    const alert = await screen.findByRole("alert", { name: "Planning failed" });
    expect(alert).toHaveTextContent('Model "gpt-5.4" is not available for the current task owner.');
    expect(alert).toHaveTextContent(
      "Change the model in Planning settings, or select another model for this task below.",
    );
    expect(screen.queryByRole("button", { name: "Try planning again" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-intent-thinking")).not.toBeInTheDocument();

    popup.rerenderPopup({
      ...props,
      analysisRuns: [
        failed,
        {
          ...failed,
          run: { id: "backlog-new", createdAt: "2026-11-02T10:01:00Z", state: "STATE_STARTED" },
        },
      ],
    });

    expect(screen.queryByRole("alert", { name: "Planning failed" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-intent-thinking")).not.toBeInTheDocument();
  });

  it.each([true, false])("offers the execution owner's Start models when assigned=%s", async (assigned) => {
    const originalFetch = globalThis.fetch.bind(globalThis);
    const order = { ...DRAFT_WORK_ORDER, assignees: assigned ? [{ id: "owner", name: "Task Owner" }] : [] };
    vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
      const request = input instanceof Request ? input : new Request(input, init);
      const url = new URL(request.url);
      if (url.pathname === `/api/v1/factories/${PRIMARY_FACTORY_ID}/orders/${order.id}`) {
        return Response.json({ order });
      }
      if (url.pathname === `/api/v1/factories/${PRIMARY_FACTORY_ID}/orders/${order.id}/artifacts`) {
        return Response.json({
          artifacts: [{ id: "spec", type: "TYPE_MARKDOWN", data: { name: SPEC_ARTIFACT_NAME, body: "# Plan" } }],
        });
      }
      if (url.pathname === `/api/v1/factories/${PRIMARY_FACTORY_ID}/line-runner-models`) {
        const model = url.searchParams.get("orderId") === order.id ? "owner-model" : "caller-model";
        return Response.json({ models: [{ id: model, name: model }] });
      }
      return originalFetch(input, init);
    });
    renderPopup({
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      orderId: order.id,
      fixture: withPublishedSpec(splitRunFixtureForWorkOrder(order)),
      canDispatch: true,
      onDispatch: vi.fn(),
    });
    const user = userEvent.setup();
    await user.click(await screen.findByTestId("split-run-draft-model"));
    await user.hover(screen.getByTestId("split-run-draft-model-list"));
    expect(await screen.findByRole("menuitem", { name: assigned ? "owner-model" : "caller-model" })).toBeVisible();
  });

  it.each([false, true])(
    "shares the assigned Grok Build catalog with billing when planning is %s",
    async (planning) => {
      factoryPlanning.current.enabled = planning;
      factoryOnboarding.current = { codexSubscription: true, subscriptionProvider: "cursor" };
      const order = { ...DRAFT_WORK_ORDER, assignees: [{ id: "owner", name: "Task Owner" }] };
      const catalogOrders: Array<string | null> = [];
      const originalFetch = globalThis.fetch.bind(globalThis);
      vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
        const request = input instanceof Request ? input : new Request(input, init);
        const url = new URL(request.url);
        if (url.pathname === `/api/v1/factories/${PRIMARY_FACTORY_ID}/orders/${order.id}`) {
          return Response.json({ order });
        }
        if (url.pathname === `/api/v1/factories/${PRIMARY_FACTORY_ID}/orders/${order.id}/artifacts`) {
          return Response.json({
            artifacts: [{ id: "spec", type: "TYPE_MARKDOWN", data: { name: SPEC_ARTIFACT_NAME, body: "# Plan" } }],
          });
        }
        if (url.pathname === `/api/v1/factories/${PRIMARY_FACTORY_ID}/line-runner-models`) {
          const catalogOrder = url.searchParams.get("orderId");
          catalogOrders.push(catalogOrder);
          return Response.json(
            catalogOrder === order.id
              ? {
                  catalogStatus: "ready",
                  models: [{ id: "composer", name: "Composer" }],
                  effectiveDefaultModelId: "composer",
                  usesHostedFunding: false,
                }
              : { usesHostedFunding: true },
          );
        }
        return originalFetch(input, init);
      });
      const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      client.setQueryData(organizationBillingQueryKey(FACTORIES_ORGANIZATION_ID), {
        hostedExecutionAllowed: true,
        hostedCreditAvailable: false,
      });
      renderPopup(
        {
          organizationId: FACTORIES_ORGANIZATION_ID,
          factoryId: PRIMARY_FACTORY_ID,
          orderId: order.id,
          fixture: withPublishedSpec(splitRunFixtureForWorkOrder(order)),
          canDispatch: true,
          onDispatch: vi.fn(),
        },
        client,
      );

      const model = await screen.findByTestId("split-run-draft-model");
      expect(model).toHaveTextContent("Composer");
      expect(screen.getByRole("button", { name: "Start" })).toBeEnabled();
      expect(catalogOrders).toEqual([order.id]);
    },
  );

  function renderGrokHandoff(
    column: "implement" | "verify",
    billing: OrganizationsDescribeOrganizationBillingResponse = {
      hostedExecutionAllowed: true,
      hostedCreditAvailable: false,
    },
  ) {
    factoryPlanning.current.enabled = false;
    factoryOnboarding.current = { codexSubscription: true, subscriptionProvider: "cursor" };
    factoryLines.current = REFUND_FACTORY_LINES;
    const orderId = DRAFT_WORK_ORDER.id!;
    const order = {
      ...DRAFT_WORK_ORDER,
      assignees: [{ id: "owner", name: "Task Owner" }],
      pendingHandoff: { column, lineId: REFUND_LINE_PLAN_ID },
    };
    const requests: unknown[] = [];
    const originalFetch = globalThis.fetch.bind(globalThis);
    vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
      const request = input instanceof Request ? input : new Request(input, init);
      const url = new URL(request.url);
      if (url.pathname === `/api/v1/factories/${PRIMARY_FACTORY_ID}/orders/${orderId}`) {
        return Response.json({ order });
      }
      if (url.pathname === `/api/v1/factories/${PRIMARY_FACTORY_ID}/line-runner-models`) {
        if (column === "verify") return Response.json({ catalogStatus: "unavailable", models: [] });
        const lineName = url.searchParams.get("lineName");
        const variants =
          lineName === "plan-and-implement"
            ? [{ id: "effort-high", name: "High effort" }]
            : [{ id: "effort-low", name: "Low effort" }];
        return Response.json({
          catalogStatus: "ready",
          effectiveDefaultModelId: "composer",
          models: [{ id: "composer", name: "Composer", cursorVariants: variants }],
          usesHostedFunding: false,
        });
      }
      if (
        request.method === "POST" &&
        url.pathname === `/api/v1/factories/${PRIMARY_FACTORY_ID}/work-orders/${orderId}:resume-handoff`
      ) {
        requests.push(await request.json());
        return Response.json({ order: { ...order, pendingHandoff: undefined, state: "STATE_OPEN" } });
      }
      return originalFetch(input, init);
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    client.setQueryData(organizationBillingQueryKey(FACTORIES_ORGANIZATION_ID), billing);
    client.setQueryData(
      factoryQueryKeys.workOrderDetail(FACTORIES_ORGANIZATION_ID, PRIMARY_FACTORY_ID, orderId),
      order,
    );
    const { result: dispatch } = renderHook(() => useDispatchWorkOrder(FACTORIES_ORGANIZATION_ID, PRIMARY_FACTORY_ID), {
      wrapper: ({ children }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>,
    });
    renderPopup(
      {
        organizationId: FACTORIES_ORGANIZATION_ID,
        factoryId: PRIMARY_FACTORY_ID,
        orderId,
        lineId: REFUND_LINE_HOTFIX_ID,
        fixture: splitRunFixtureForWorkOrder(order, { lineName: "hotfix" }),
        canDispatch: true,
        onDispatch: async (model, thinkingLevel, cursorVariant) => {
          await dispatch.current.mutateAsync({ orderId, lineName: "hotfix", model, thinkingLevel, cursorVariant });
        },
      },
      client,
    );

    return { dispatch, requests };
  }

  it("resumes a Verify handoff without a model when billing is paused and the board catalog is unavailable", async () => {
    const { dispatch, requests } = renderGrokHandoff("verify", {
      hostedExecutionAllowed: false,
      hostedCreditAvailable: false,
      polarSubscriptionStatus: "paused",
    });
    const start = await screen.findByRole("button", { name: "Start" });
    expect(start).toBeEnabled();
    await userEvent.setup().click(start);
    await waitFor(() => expect(dispatch.current.isSuccess).toBe(true));
    expect(requests).toEqual([{}]);
    expect(screen.queryByTestId("split-run-draft-model")).not.toBeInTheDocument();
  });

  it("starts an implementation handoff with a Grok Build variant from its saved line", async () => {
    const { dispatch, requests } = renderGrokHandoff("implement");
    const user = userEvent.setup();
    await user.click(await screen.findByTestId("split-run-draft-model"));
    await user.hover(screen.getByTestId("split-run-draft-variant"));
    expect(await screen.findByRole("menuitem", { name: "High effort" })).toBeVisible();
    expect(screen.queryByRole("menuitem", { name: "Low effort" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("menuitem", { name: "High effort" }));
    await user.keyboard("{Escape}");
    await user.click(await screen.findByRole("button", { name: "Start" }));
    await waitFor(() => expect(dispatch.current.isSuccess).toBe(true));
    expect(requests).toEqual([{ model: "composer", cursorVariant: "effort-high" }]);
  });

  it("saves a new planning model from the failure alert and shows a save error inline", async () => {
    const orderId = DRAFT_WORK_ORDER.id!;
    const originalFetch = globalThis.fetch.bind(globalThis);
    const requests: Array<{ refinementModel?: string }> = [];
    let rejectSave = true;
    refinementModels.current = [
      { value: "gpt-5.6-luna", label: "gpt-5.6-luna" },
      { value: "gpt-6.1-sol", label: "gpt-6.1-sol" },
    ];
    vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
      const request = input instanceof Request ? input : new Request(input, init);
      const path = new URL(request.url).pathname;
      if (path !== `/api/v1/factories/${PRIMARY_FACTORY_ID}/orders/${orderId}`) {
        return originalFetch(input, init);
      }
      if (request.method === "GET") {
        return Response.json({ order: { ...DRAFT_WORK_ORDER, refinementModel: "gpt-5.6-luna" } });
      }
      if (request.method === "PATCH") {
        requests.push(await request.json());
        if (rejectSave) {
          return Response.json({ message: "Could not save the planning model." }, { status: 500 });
        }
        return Response.json({ order: { ...DRAFT_WORK_ORDER, refinementModel: "gpt-6.1-sol" } });
      }
      return originalFetch(input, init);
    });

    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    renderPopup(
      {
        organizationId: FACTORIES_ORGANIZATION_ID,
        factoryId: PRIMARY_FACTORY_ID,
        orderId,
        fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER),
        analysisRuns: [
          {
            canvasId: "backlog-canvas",
            workOrderId: orderId,
            run: {
              id: "backlog-failed",
              createdAt: "2026-11-02T10:00:00Z",
              state: "STATE_FINISHED",
              result: "RESULT_FAILED",
              errors: ['model "gpt-6.1-terra" is unavailable'],
            },
          },
        ],
      },
      queryClient,
    );

    const alert = await screen.findByRole("alert", { name: "Planning failed" });
    const modelSelect = within(alert).getByRole("button", { name: "Model: gpt-5.6-luna" });
    await userEvent.click(modelSelect);
    await userEvent.click(screen.getByRole("menuitemradio", { name: "gpt-6.1-sol" }));
    expect(requests).toEqual([{ refinementModel: "gpt-6.1-sol" }]);
    expect(await within(alert).findByText("Could not save the planning model.")).toBeInTheDocument();

    rejectSave = false;
    await userEvent.click(modelSelect);
    await userEvent.click(screen.getByRole("menuitemradio", { name: "gpt-6.1-sol" }));
    await waitFor(() => expect(requests).toHaveLength(2));
    expect(requests[1]).toEqual({ refinementModel: "gpt-6.1-sol" });
    await waitFor(() =>
      expect(within(alert).queryByText("Could not save the planning model.")).not.toBeInTheDocument(),
    );
    await waitFor(() =>
      expect(invalidate).toHaveBeenCalledWith({ queryKey: ["backlog-analysis-runs", FACTORIES_ORGANIZATION_ID] }),
    );
  });

  it("shows a Planning failure from the latest run", async () => {
    const failed: BacklogAnalysisRun = {
      canvasId: "planning-canvas",
      workOrderId: DRAFT_WORK_ORDER.id!,
      run: {
        id: "planning-run",
        createdAt: "2026-11-02T10:00:00Z",
        state: "STATE_FINISHED",
        result: "RESULT_FAILED",
        errors: ["The selected model is unavailable."],
      },
    };
    const props = {
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      orderId: DRAFT_WORK_ORDER.id,
      fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER),
      analysisRuns: [failed],
    };
    const popup = renderPopup(props);

    const alert = await screen.findByRole("alert", { name: "Planning failed" });
    expect(alert).toHaveTextContent("The selected model is unavailable.");
    expect(alert).toHaveTextContent(
      "Change the model in Planning settings, or select another model for this task below.",
    );
    expect(alert).not.toHaveTextContent("send a new message");

    popup.rerenderPopup({
      ...props,
      analysisRuns: [
        failed,
        {
          ...failed,
          run: { id: "planning-retry", createdAt: "2026-11-02T10:01:00Z", state: "STATE_STARTED" },
        },
      ],
    });

    expect(screen.queryByRole("alert", { name: "Planning failed" })).not.toBeInTheDocument();
  });

  it("shows the Grok Build error from the latest failed run", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    client.setQueryData(canvasKeys.eventExecution("planning-canvas", "root-event"), {
      executions: [
        {
          id: "planning-execution",
          outputs: { failed: [{ type: "runnerCursor.finished", data: { error: "Provider lost the stream." } }] },
        },
      ],
    });
    renderPopup(
      {
        organizationId: FACTORIES_ORGANIZATION_ID,
        factoryId: PRIMARY_FACTORY_ID,
        orderId: DRAFT_WORK_ORDER.id,
        fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER),
        analysisRuns: [
          {
            canvasId: "planning-canvas",
            workOrderId: DRAFT_WORK_ORDER.id!,
            run: {
              id: "planning-run",
              createdAt: "2026-11-02T10:00:00Z",
              state: "STATE_FINISHED",
              result: "RESULT_FAILED",
              errors: ["The planning run failed."],
              rootEvent: { id: "root-event" },
              executions: [{ id: "planning-execution", state: "STATE_FINISHED" }],
            },
          },
        ],
      },
      client,
    );

    const alert = await screen.findByRole("alert", { name: "Planning failed" });
    expect(alert).toHaveTextContent("Provider lost the stream.");
  });

  it("shows a newer failed Backlog run when an older run has no failure", async () => {
    const failed: BacklogAnalysisRun = {
      canvasId: "backlog-canvas",
      workOrderId: DRAFT_WORK_ORDER.id!,
      run: {
        id: "backlog-failed",
        createdAt: "2026-11-02T10:00:00Z",
        state: "STATE_FINISHED",
        result: "RESULT_FAILED",
        errors: ['model "gpt-6.1-terra": the selected model is unavailable for this task owner'],
      },
    };
    const props = {
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      orderId: DRAFT_WORK_ORDER.id,
      fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER),
      analysisRuns: [failed],
    };
    const popup = renderPopup(props);

    const alert = await screen.findByRole("alert", { name: "Planning failed" });
    expect(alert).toHaveTextContent('model "gpt-6.1-terra"');
    expect(screen.queryByTestId("split-run-intent-thinking")).not.toBeInTheDocument();

    popup.rerenderPopup({
      ...props,
      analysisRuns: [
        failed,
        {
          ...failed,
          run: { id: "backlog-retry", createdAt: "2026-11-02T10:01:00Z", state: "STATE_STARTED" },
        },
      ],
    });

    expect(screen.queryByRole("alert", { name: "Planning failed" })).not.toBeInTheDocument();
  });

  it("does not request a planning session", async () => {
    renderPopup({
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      orderId: DRAFT_WORK_ORDER.id,
      fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER),
    });

    expect(await screen.findByTestId("work-order-split-run")).toBeInTheDocument();
    expect(findPlanningSessionMock).not.toHaveBeenCalled();
  });

  it("does not put an expand control on the Log heading", () => {
    renderPopup({
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryKey: PRIMARY_FACTORY_KEY,
      orderNumber: BOARD_IMPLEMENT_NOTIFY_ORDER.number,
      fixture: splitRunFixtureForWorkOrder(BOARD_IMPLEMENT_NOTIFY_ORDER),
    });

    expect(screen.queryByTestId("split-run-log-expand")).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Open automation run" })).not.toBeInTheDocument();
  });

  it("shows the console without tabs when pull request activity exists", () => {
    renderPopup({
      fixture: splitRunFixtureForWorkOrder(OPEN_WORK_ORDER, {
        prFeedbackRuns: [
          {
            canvasId: "canvas-fb",
            handlerName: "Address PR feedback",
            pullRequestNumber: "12",
            pullRequest: {
              id: "pr-12",
              number: "12",
              title: "feat: add endpoint to re-shuffle an existing deck",
              url: "https://github.com/example/repo/pull/12",
              state: "STATE_OPEN",
            },
            run: {
              id: "run-fb",
              canvasId: "canvas-fb",
              state: "STATE_STARTED",
              result: "RESULT_UNKNOWN",
              createdAt: "2026-08-26T11:00:00Z",
            },
          },
        ],
      }),
    });

    expect(screen.queryByRole("tablist", { name: "Task views" })).not.toBeInTheDocument();
    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-task-automations")).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-pull-request-activity")).not.toBeInTheDocument();
  });

  it("keeps a queued activity title and uses the waiting clock", async () => {
    renderPopup({
      fixture: splitRunFixtureForWorkOrder(OPEN_WORK_ORDER, {
        prFeedbackRuns: [
          {
            canvasId: "canvas-fb",
            title:
              "[@lucaspin](https://github.com/lucaspin) left a [review](https://github.com/acme/app/pull/12#pullrequestreview-1)",
            description: "Read the requested changes.",
            waitingForAccess: true,
            pullRequest: {
              id: "pr-12",
              number: "12",
              title: "feat: add endpoint to re-shuffle an existing deck",
              url: "https://github.com/example/repo/pull/12",
              state: "STATE_OPEN",
            },
            run: {
              id: "run-queued",
              canvasId: "canvas-fb",
              state: "STATE_STARTED",
              result: "RESULT_UNKNOWN",
              createdAt: "2026-08-26T11:00:00Z",
            },
          },
        ],
      }),
    });

    expect(screen.queryByRole("tablist", { name: "Task views" })).not.toBeInTheDocument();
    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-phase-pr-feedback-run-queued")).not.toBeInTheDocument();
  });

  it("switches an open task between the chat and the run summary", async () => {
    const user = userEvent.setup();
    renderPopup({
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      factoryKey: PRIMARY_FACTORY_KEY,
      orderId: OPEN_WORK_ORDER.id,
      fixture: splitRunFixtureForWorkOrder(OPEN_WORK_ORDER),
    });

    expect(screen.getByRole("tab", { name: "Chat" })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByTestId("task-popup-chat-view")).not.toHaveClass("hidden");
    expect(screen.getByTestId("task-popup-summary-view")).toHaveClass("hidden");

    await user.click(screen.getByRole("tab", { name: "Summary" }));

    expect(screen.getByTestId("task-popup-chat-view")).toHaveClass("hidden");
    expect(screen.getByTestId("task-popup-summary-view")).not.toHaveClass("hidden");
    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
  });

  it("opens the run page when a task run has no summary column", async () => {
    const user = userEvent.setup();
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const orderId = OPEN_WORK_ORDER.id ?? "";
    const scope = [FACTORIES_ORGANIZATION_ID, PRIMARY_FACTORY_ID, orderId] as const;
    client.setQueryData(
      [...factoryStageRunsKey(scope[0], scope[1]), "task", orderId],
      [{ stageKey: "removed-stage", run: { id: "run-unplaced", canvasId: "canvas-unplaced" } }],
    );
    client.setQueryData(factoryQueryKeys.taskChat(...scope), {
      state: "idle",
      messages: [
        {
          id: "event-unplaced",
          kind: "run_event",
          text: "Automation finished",
          dataJson: JSON.stringify({ state: "finished", run_id: "run-unplaced", canvas_id: "canvas-unplaced" }),
        },
      ],
    });
    const assign = vi.spyOn(window.location, "assign").mockImplementation(() => undefined);
    try {
      renderPopup(
        {
          organizationId: scope[0],
          factoryId: scope[1],
          factoryKey: PRIMARY_FACTORY_KEY,
          orderId,
          fixture: splitRunFixtureForWorkOrder(OPEN_WORK_ORDER),
        },
        client,
      );
      await user.click(screen.getByText("Automation finished"));
      await user.click(screen.getByRole("button", { name: "Open the run" }));
      expect(assign).toHaveBeenCalledWith(expect.stringContaining("run-unplaced"));
      expect(screen.getByRole("tab", { name: "Chat" })).toHaveAttribute("aria-selected", "true");
    } finally {
      assign.mockRestore();
      client.clear();
    }
  });

  it("shows only the run summary on an open task without the task chat feature", () => {
    taskChatFeature.on = false;
    try {
      renderPopup({
        organizationId: FACTORIES_ORGANIZATION_ID,
        factoryId: PRIMARY_FACTORY_ID,
        factoryKey: PRIMARY_FACTORY_KEY,
        orderId: OPEN_WORK_ORDER.id,
        fixture: splitRunFixtureForWorkOrder(OPEN_WORK_ORDER),
      });

      expect(screen.queryByRole("tablist", { name: "Task views" })).not.toBeInTheDocument();
      expect(screen.queryByTestId("task-chat-panel")).not.toBeInTheDocument();
      expect(screen.getByTestId("task-popup-summary-view")).not.toHaveClass("hidden");
      expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    } finally {
      taskChatFeature.on = true;
    }
  });

  it("shows pull request activity as a flat timestamp-first timeline", () => {
    renderPopup({
      fixture: splitRunFixtureForWorkOrder(OPEN_WORK_ORDER, {
        prFeedbackRuns: [
          {
            canvasId: "canvas-fb",
            pullRequest: {
              id: "pr-12",
              number: "12",
              title: "feat: add endpoint to re-shuffle an existing deck",
              url: "https://github.com/example/repo/pull/12",
              state: "STATE_OPEN",
            },
            title:
              "[@lucaspin](https://github.com/lucaspin) left a [comment](https://github.com/acme/app/pull/12#issuecomment-1)",
            description: "Read the [requested changes](https://example.com/review).",
            run: {
              id: "run-comment",
              canvasId: "canvas-fb",
              state: "STATE_FINISHED",
              result: "RESULT_PASSED",
              createdAt: "2026-08-26T11:00:00Z",
            },
          },
          {
            canvasId: "canvas-checks",
            pullRequest: {
              id: "pr-12",
              number: "12",
              title: "feat: add endpoint to re-shuffle an existing deck",
              url: "https://github.com/example/repo/pull/12",
              state: "STATE_OPEN",
            },
            revision: { id: "revision-a", sha: "a82fd91" },
            title: "Wait for checks",
            run: {
              id: "run-checks",
              canvasId: "canvas-checks",
              state: "STATE_FINISHED",
              result: "RESULT_PASSED",
              createdAt: "2026-08-26T10:00:00Z",
            },
          },
          {
            canvasId: "canvas-fb",
            pullRequest: {
              id: "pr-12",
              number: "12",
              title: "feat: add endpoint to re-shuffle an existing deck",
              url: "https://github.com/example/repo/pull/12",
              state: "STATE_OPEN",
            },
            revision: { id: "revision-b", sha: "d8b80c2" },
            title: "Address new review comment",
            run: {
              id: "run-new-revision",
              canvasId: "canvas-fb",
              state: "STATE_FINISHED",
              result: "RESULT_PASSED",
              createdAt: "2026-08-26T12:00:00Z",
            },
          },
        ],
      }),
    });

    expect(screen.queryByRole("tablist", { name: "Task views" })).not.toBeInTheDocument();
    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-pull-request-timeline-0")).not.toBeInTheDocument();
  });

  it("shows one Address PR feedback card for each comment run", async () => {
    const user = userEvent.setup();
    renderPopup({
      fixture: splitRunFixtureForWorkOrder(OPEN_WORK_ORDER, {
        prFeedbackRuns: [
          {
            canvasId: "canvas-comment-1",
            handlerName: "Address PR feedback",
            title: "Read the requested changes",
            pullRequestNumber: "12",
            run: {
              id: "run-comment-1",
              canvasId: "canvas-comment-1",
              state: "STATE_FINISHED",
              result: "RESULT_PASSED",
              createdAt: "2026-08-26T11:00:00Z",
            },
          },
          {
            canvasId: "canvas-comment-2",
            handlerName: "Address PR feedback",
            title: "Address new review comment",
            pullRequestNumber: "12",
            run: {
              id: "run-comment-2",
              canvasId: "canvas-comment-2",
              state: "STATE_FINISHED",
              result: "RESULT_PASSED",
              createdAt: "2026-08-26T12:00:00Z",
            },
          },
        ],
      }),
    });

    const verify = screen.getByTestId("redesign-console-column-verify");
    expect(within(verify).getAllByText("Address PR feedback")).toHaveLength(1);

    if (!within(verify).queryByRole("button", { name: "Toggle Address new review comment" })) {
      await user.click(within(verify).getByRole("button", { name: "Toggle Address PR feedback details" }));
    }
    const showDetails = within(verify).queryByRole("button", { name: "Show run details" });
    if (showDetails) await user.click(showDetails);
    // The runs list is the card's only page, so it renders without a tab bar.
    expect(within(verify).queryByRole("tab")).not.toBeInTheDocument();
    expect(within(verify).getByRole("button", { name: "Toggle Address new review comment" })).toBeInTheDocument();
    expect(within(verify).getByRole("button", { name: "Toggle Read the requested changes" })).toBeInTheDocument();
    expect(within(verify).queryByRole("button", { name: /View \d+ runs/ })).not.toBeInTheDocument();
    const header = within(verify).getByTestId(/^redesign-console-card-header-/);
    expect(within(header).getByText("2 agent runs")).toBeInTheDocument();
    expect(within(header).queryByRole("button", { name: /agent run/ })).not.toBeInTheDocument();
  });

  it("shows the agent run count as a badge on the card", () => {
    renderSplitRun();

    const implement = screen
      .getByRole("button", { name: "Toggle Implementation details" })
      .closest("[data-testid^='redesign-console-automation-']") as HTMLElement;
    const header = within(implement).getByTestId(/^redesign-console-card-header-/);

    expect(within(header).getByText("1 agent run")).toBeInTheDocument();
    expect(within(header).queryByText(/\d+ artifacts?/)).not.toBeInTheDocument();
    expect(within(header).queryByText(/\d+ checks?/)).not.toBeInTheDocument();
    expect(within(header).queryByRole("button", { name: /agent run/ })).not.toBeInTheDocument();
    expect(within(header).queryByRole("button", { name: "Full log" })).not.toBeInTheDocument();
  });

  it("shows the run console on the Automations tab", () => {
    renderSplitRun();
    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-log-scroll")).not.toBeInTheDocument();
  });

  it("moves owner and spend off the header into the summary panel", () => {
    renderPopup({
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      orderId: "wo-running",
      fixture: SPLIT_RUN_RUNNING,
    });
    expect(screen.queryByTestId("popup-owner-time-cost")).not.toBeInTheDocument();
    expect(screen.queryByRole("tablist", { name: "Task views" })).not.toBeInTheDocument();
    const panel = screen.getByTestId("redesign-console-summary");
    expect(within(panel).getByTestId("task-edit-owner")).toHaveAccessibleName(`Owner: ${SPLIT_RUN_RUNNING.owner.name}`);
    expect(within(panel).getByText("Started")).toBeInTheDocument();
    expect(within(panel).getByText("Spend")).toBeInTheDocument();
    expect(panel).toHaveTextContent("$0.73");
    expect(panel).toHaveTextContent("2.7k tokens");
    expect(within(panel).queryByText("Source")).not.toBeInTheDocument();
    expect(within(panel).queryByTestId("split-run-source-ticket")).not.toBeInTheDocument();
    const intake = screen.getByTestId("redesign-console-task-description");
    expect(within(intake).getByTestId("split-run-source-ticket")).toHaveTextContent("acme/payments-service#103");
    expect(within(intake).getByTestId("redesign-console-intake-added-by")).toHaveTextContent("Intake GitHub issues");
  });

  it("does not list attached files in the console summary", () => {
    render(
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <MemoryRouter>
          <ThemeProvider>
            <TooltipProvider>
              <LiveHeaderSpendProvider>
                <AutomationsConsoleVariant
                  fixture={SPLIT_RUN_RUNNING}
                  source={SPLIT_RUN_RUNNING.source}
                  files={[{ id: "file-bug", filename: "bug.png", downloadUrl: "https://cdn.example/bug.png" }]}
                />
              </LiveHeaderSpendProvider>
            </TooltipProvider>
          </ThemeProvider>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    const panel = screen.getByTestId("redesign-console-summary");
    expect(within(panel).queryByText("Files")).not.toBeInTheDocument();
    expect(within(panel).queryByText("bug.png")).not.toBeInTheDocument();
  });

  it("keeps the model breakdown behind the summary-panel spend hover card", async () => {
    renderPopup({ fixture: splitRunFixtureForWorkOrder(RUNNING_WORK_ORDER) });

    expect(screen.queryByTestId("popup-owner-time-cost")).not.toBeInTheDocument();
    const panel = screen.getByTestId("redesign-console-summary");
    expect(panel).toHaveTextContent("$0.73");
    expect(panel).not.toHaveTextContent("claude-sonnet-4-6");

    fireEvent.focus(within(panel).getByTestId("popup-spend-breakdown-trigger"));

    const breakdown = await screen.findByTestId("popup-spend-breakdown");
    expect(breakdown).toHaveTextContent("sonnet 4-6");
    expect(breakdown).toHaveTextContent("Machine time");
    expect(breakdown).toHaveTextContent("$0.28");
  });

  it("shows the run console while a step runs", () => {
    renderPopup({
      organizationId: FACTORIES_ORGANIZATION_ID,
      fixture: runningImplementWithZeroSavedSpend(),
    });

    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.getByTestId("redesign-console-summary")).toHaveTextContent("$0.00");
  });

  it("shows live run spend in the console summary while a step runs", async () => {
    const live = liveUsageTelemetry(2100, 0.45);
    useLiveLogStreamMock.mockReturnValue({
      ...idleLiveLogStream(vi.fn()),
      telemetry: live,
      usageSeries: [{ name: "Prompt", telemetry: live }],
    });

    renderPopup({
      organizationId: FACTORIES_ORGANIZATION_ID,
      fixture: runningImplementWithZeroSavedSpend(),
    });

    await waitFor(() => {
      expect(screen.getByTestId("redesign-console-summary")).toHaveTextContent("$0.45");
    });
    expect(screen.getByTestId("redesign-console-summary")).toHaveTextContent("2.1k tokens");
  });

  it("shows planning tokens on a draft header while the agent runs and waits", async () => {
    const earlier = liveUsageTelemetry(1500, 0.2);
    const current = liveUsageTelemetry(700, 0.05);
    useLiveLogStreamMock.mockReturnValue({
      ...idleLiveLogStream(vi.fn()),
      telemetry: current,
      usageSeries: [
        { name: "First prompt", telemetry: earlier },
        { name: "Second prompt", telemetry: current },
      ],
    });
    renderPopup({
      analysisRuns: [planningRunForSpend("exec-plan")],
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      orderId: DRAFT_WORK_ORDER.id,
      fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER),
    });

    await waitFor(() => {
      expect(screen.getByTestId("popup-owner-time-cost")).toHaveTextContent("$0.25 · 2.2k tokens");
    });
    expect(screen.queryByRole("tab", { name: "Automations" })).not.toBeInTheDocument();
    expect(useLiveLogStreamMock).toHaveBeenCalledWith("exec-plan", true, null, null, {
      organizationId: FACTORIES_ORGANIZATION_ID,
      canvasId: "canvas-plan",
    });
  });

  it("keeps planning spend on a draft header while the agent waits", async () => {
    const live = liveUsageTelemetry(2100, 0.45);
    useLiveLogStreamMock.mockReturnValue({
      ...idleLiveLogStream(vi.fn()),
      telemetry: live,
      usageSeries: [{ name: "Prompt", telemetry: live }],
    });
    renderPopup({
      analysisRuns: [planningRunForSpend("exec-plan")],
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      orderId: DRAFT_WORK_ORDER.id,
      fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER),
    });

    await waitFor(() => {
      expect(screen.getByTestId("popup-owner-time-cost")).toHaveTextContent("$0.45 · 2.1k tokens");
    });
    expect(useLiveLogStreamMock).toHaveBeenCalledWith("exec-plan", true, null, null, {
      organizationId: FACTORIES_ORGANIZATION_ID,
      canvasId: "canvas-plan",
    });
  });

  it("leaves a sub-cent planning turn at $0.00 and still shows tokens", async () => {
    const live = liveUsageTelemetry(40, 0.004);
    useLiveLogStreamMock.mockReturnValue({
      ...idleLiveLogStream(vi.fn()),
      telemetry: live,
      usageSeries: [{ name: "Prompt", telemetry: live }],
    });
    renderPopup({
      analysisRuns: [planningRunForSpend("exec-plan")],
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      orderId: DRAFT_WORK_ORDER.id,
      fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER),
    });

    await waitFor(() => {
      expect(screen.getByTestId("popup-owner-time-cost")).toHaveTextContent("$0.00 · 40 tokens");
    });
  });

  it("does not stream planning spend after the machine has stopped", async () => {
    const live = liveUsageTelemetry(2100, 0.45);
    useLiveLogStreamMock.mockReturnValue({
      ...idleLiveLogStream(vi.fn()),
      telemetry: live,
      usageSeries: [{ name: "Prompt", telemetry: live }],
    });
    renderPopup({
      analysisRuns: [planningRunForSpend("exec-plan", "STATE_FINISHED")],
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      orderId: DRAFT_WORK_ORDER.id,
      fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER),
    });

    await waitFor(() => {
      expect(screen.getByTestId("popup-owner-time-cost")).toBeInTheDocument();
    });
    expect(screen.getByTestId("popup-owner-time-cost")).toHaveTextContent("$0.00");
    expect(screen.getByTestId("popup-owner-time-cost")).toHaveTextContent("0 tokens");
    expect(useLiveLogStreamMock.mock.calls.some((call) => call[0] === "exec-plan")).toBe(false);
  });

  it("does not add saved planning spend on top of the live log", async () => {
    const live = liveUsageTelemetry(2100, 0.45);
    useLiveLogStreamMock.mockReturnValue({
      ...idleLiveLogStream(vi.fn()),
      telemetry: live,
      usageSeries: [{ name: "Prompt", telemetry: live }],
    });
    renderPopup({
      analysisRuns: [planningRunForSpend("exec-plan")],
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      orderId: DRAFT_WORK_ORDER.id,
      fixture: splitRunFixtureForWorkOrder({
        ...DRAFT_WORK_ORDER,
        totalTokens: "2100",
        totalCostCents: "45",
      }),
    });

    await waitFor(() => {
      expect(screen.getByTestId("popup-owner-time-cost")).toHaveTextContent("$0.45 · 2.1k tokens");
    });
    expect(screen.getByTestId("popup-owner-time-cost")).not.toHaveTextContent("$0.90");
    expect(screen.getByTestId("popup-owner-time-cost")).not.toHaveTextContent("4.2k tokens");
  });

  it("adds a follow-up planning run to saved draft usage", async () => {
    const live = liveUsageTelemetry(1000, 0.1);
    useLiveLogStreamMock.mockReturnValue({
      ...idleLiveLogStream(vi.fn()),
      telemetry: live,
      usageSeries: [{ name: "Prompt", telemetry: live }],
    });
    renderPopup({
      analysisRuns: [planningRunForSpend("exec-follow-up")],
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      orderId: DRAFT_WORK_ORDER.id,
      fixture: splitRunFixtureForWorkOrder({
        ...DRAFT_WORK_ORDER,
        totalTokens: "2000",
        totalCostCents: "20",
      }),
    });

    await waitFor(() => {
      expect(screen.getByTestId("popup-owner-time-cost")).toHaveTextContent("$0.30 · 3k tokens");
    });
  });

  it("does not round each planning prompt before it adds the cost", async () => {
    const first = liveUsageTelemetry(10, 0.006);
    const second = liveUsageTelemetry(12, 0.006);
    useLiveLogStreamMock.mockReturnValue({
      ...idleLiveLogStream(vi.fn()),
      telemetry: second,
      usageSeries: [
        { name: "First prompt", telemetry: first },
        { name: "Second prompt", telemetry: second },
      ],
    });
    renderPopup({
      analysisRuns: [planningRunForSpend("exec-plan")],
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      orderId: DRAFT_WORK_ORDER.id,
      fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER),
    });

    await waitFor(() => {
      expect(screen.getByTestId("popup-owner-time-cost")).toHaveTextContent("$0.01 · 22 tokens");
    });
  });

  it("does not show a model on a draft that has not started", () => {
    renderPopup({ fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER) });

    const row = screen.getByTestId("popup-owner-time-cost");
    expect(row).toHaveTextContent("$0.00");
    expect(row).toHaveTextContent("0 tokens");
    expect(row).not.toHaveTextContent("claude-sonnet-4-6");
    expect(row).not.toHaveTextContent("grok-4.6");
    expect(screen.queryByTestId("popup-spend-breakdown-trigger")).not.toBeInTheDocument();
    expect(screen.queryByTestId("popup-spend-breakdown")).not.toBeInTheDocument();
  });

  it("shows the console without tabs when no automation is running", () => {
    renderPopup({ fixture: splitRunFixtureForWorkOrder(OPEN_WORK_ORDER) });

    expect(screen.queryByRole("tablist", { name: "Task views" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("popup-owner-time-cost")).not.toBeInTheDocument();
    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.getByTestId("redesign-console-summary")).toBeInTheDocument();
  });

  it("shows the run console for a running line step", () => {
    renderPopup({ fixture: splitRunFixtureForWorkOrder(RUNNING_WORK_ORDER, { demoArtifacts: false }) });

    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-phase-duration-implement-0")).not.toBeInTheDocument();
  });

  it("does not put an Open task link next to close", () => {
    renderPopup({
      fixture: splitRunFixtureForWorkOrder(OPEN_WORK_ORDER),
    });

    expect(screen.queryByTestId("split-run-open-work-order")).not.toBeInTheDocument();

    expect(screen.queryByRole("link", { name: "Open task" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Close" })).toBeInTheDocument();
  });

  it("expands next to Close into a full page that leaves the sidebar uncovered", async () => {
    const user = userEvent.setup();
    renderPopup({
      fixture: splitRunFixtureForWorkOrder(OPEN_WORK_ORDER),
      fixed: true,
    });

    const expand = screen.getByRole("button", { name: "Open full screen" });
    const close = screen.getByRole("button", { name: "Close" });
    expect(screen.getByRole("heading", { name: "RF-101 Reconcile duplicate refunds in ledger" })).toBeInTheDocument();
    expect(expand.compareDocumentPosition(close) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(expand).toHaveClass("h-6", "w-6", "rounded-full");
    expect(close).toHaveClass("h-6", "w-6", "rounded-full");

    const dialog = screen.getByTestId("work-order-split-run");
    expect(dialog.className).toContain("w-[min(72rem");
    expect(dialog.parentElement).toHaveClass("fixed");
    expect(dialog.parentElement?.className).not.toContain("left-[var(--workspace-navigation-width)]");

    await user.click(expand);

    const fullPage = screen.getByTestId("work-order-split-run");
    expect(fullPage.className).toContain("h-full");
    expect(screen.getByRole("heading", { name: "RF-101 Reconcile duplicate refunds in ledger" })).toBeInTheDocument();
    expect(fullPage.className).toContain("w-full");
    expect(fullPage.className).not.toContain("w-[min(72rem");
    expect(fullPage.parentElement).toHaveClass("fixed");
    expect(fullPage.parentElement?.className).toContain("left-[var(--workspace-navigation-width)]");
    expect(fullPage.parentElement).not.toHaveClass("bg-black/50");
    expect(screen.getByRole("button", { name: "Exit full screen" })).toBeInTheDocument();

    expect(window.localStorage.getItem(WORK_ORDER_FULL_PAGE_STORAGE_KEY)).toBe("1");

    await user.click(screen.getByRole("button", { name: "Exit full screen" }));

    expect(screen.getByTestId("work-order-split-run").className).toContain("w-[min(72rem");
    expect(screen.getByRole("button", { name: "Open full screen" })).toBeInTheDocument();
    expect(window.localStorage.getItem(WORK_ORDER_FULL_PAGE_STORAGE_KEY)).toBe("0");
  });

  it("opens the task modal in full screen from the stored preference", () => {
    window.localStorage.setItem(WORK_ORDER_FULL_PAGE_STORAGE_KEY, "1");
    renderPopup({
      fixture: splitRunFixtureForWorkOrder(OPEN_WORK_ORDER),
      fixed: true,
    });

    const dialog = screen.getByTestId("work-order-split-run");
    expect(dialog.className).toContain("h-full");
    expect(dialog.className).toContain("w-full");
    expect(screen.getByRole("button", { name: "Exit full screen" })).toBeInTheDocument();
  });

  it("collapses finished steps and expands the running component stream", () => {
    renderSplitRun();

    const dialog = screen.getByTestId("work-order-split-run");
    expect(dialog.className).toContain("w-[min(72rem");
    expect(within(dialog).getByRole("heading", { name: "Add refund reconciliation test" })).toBeInTheDocument();
    expect(within(dialog).queryByRole("tab", { name: "Task" })).not.toBeInTheDocument();
    expect(within(dialog).queryByTestId("split-run-log-tab-dot")).not.toBeInTheDocument();
    expect(within(dialog).queryByTestId("split-run-header-actions")).not.toBeInTheDocument();
    expect(within(dialog).queryByTestId("split-run-checks")).not.toBeInTheDocument();
    expect(within(dialog).queryByRole("heading", { name: "Automations" })).not.toBeInTheDocument();
    expect(within(dialog).queryByRole("switch", { name: "Follow" })).not.toBeInTheDocument();
    expect(within(dialog).getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(within(dialog).getByRole("heading", { name: "Implement" })).toBeInTheDocument();
    expect(within(dialog).queryByTestId("split-run-log-scroll")).not.toBeInTheDocument();
    expect(within(dialog).queryByRole("region", { name: "Run" })).not.toBeInTheDocument();
    expect(within(dialog).queryByTestId("run-overlay-compact-canvas")).not.toBeInTheDocument();
    expect(screen.queryByText("Factory Lines")).not.toBeInTheDocument();
  });

  it("shows Intake as one line before Backlog and opens the original task", async () => {
    const user = userEvent.setup();
    renderSplitRun();

    const intake = screen.getByTestId("redesign-console-column-intake");
    expect(within(intake).getByText("Intake")).toBeInTheDocument();
    expect(within(intake).getByTestId("redesign-console-column-marker-intake")).toHaveTextContent("Completed");
    const description = within(intake).getByTestId("redesign-console-task-description");
    expect(description).not.toHaveTextContent("Users see duplicate refund entries");
    await user.click(within(intake).getByRole("button", { name: "Toggle task description" }));
    expect(description).toHaveTextContent("Users see duplicate refund entries");
    expect(within(description).getByTestId("split-run-source-ticket")).toHaveTextContent("acme/payments-service#103");
    expect(within(description).getByTestId("redesign-console-intake-added-by")).toHaveTextContent(
      "Intake GitHub issues",
    );
    expect(
      intake.compareDocumentPosition(screen.getByTestId("redesign-console-column-backlog")) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeGreaterThan(0);
    expect(screen.queryByRole("button", { name: "Toggle Ingest details" })).not.toBeInTheDocument();
    const summary = screen.getByTestId("redesign-console-summary");
    expect(within(summary).getByRole("button", { name: "description.md" })).toBeInTheDocument();
    expect(within(summary).getByText("Owner")).toBeInTheDocument();
    expect(within(summary).getByText("Started")).toBeInTheDocument();
    expect(within(summary).getByText("Spend")).toBeInTheDocument();
    expect(within(summary).queryByText("Source")).not.toBeInTheDocument();
    expect(within(summary).queryByTestId("split-run-source-ticket")).not.toBeInTheDocument();
  });

  it("opens produced artifacts on the card's Artifacts page", async () => {
    const user = userEvent.setup();
    renderSplitRun();

    const card = screen
      .getByRole("button", { name: "Toggle Implementation details" })
      .closest("[data-testid^='redesign-console-automation-']") as HTMLElement;
    await user.click(within(card).getByRole("button", { name: "Show run details" }));
    const logTab = within(card).getByRole("tab", { name: "Agent runs 1" });
    expect(logTab).toHaveAttribute("aria-selected", "true");
    expect(within(card).queryByRole("link", { name: /feature\/refund-retry/ })).not.toBeInTheDocument();

    await user.click(within(card).getByRole("tab", { name: /Artifacts/ }));

    expect(within(card).getByRole("link", { name: "feature/refund-retry" })).toBeInTheDocument();
    expect(within(card).getByRole("link", { name: "Open feature/refund-retry in a new tab" })).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-phase-implement")).not.toBeInTheDocument();
  });

  it("shows canvas artifacts on the run console", () => {
    renderSplitRun();

    const consoleView = screen.getByTestId("redesign-console-variant");
    expect(within(consoleView).getByRole("heading", { name: "Backlog" })).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-phase-backlog")).not.toBeInTheDocument();
  });

  it("does not use the old log line highlight on the Automations tab", () => {
    renderSplitRun();

    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-stream-line-onrun-implement")).not.toBeInTheDocument();
  });

  it("puts risk score and code quality on the verify step", async () => {
    const user = userEvent.setup();
    renderPopup({
      fixture: splitRunFixtureForWorkOrder(
        {
          ...OPEN_WORK_ORDER,
          title: "Add refund reason enum to schema",
          lineDispatches: [
            {
              id: "dispatch-verify",
              line: { id: "line-1", name: "plan-and-implement" },
              state: "STATE_ACTIVE",
              stepExecutions: [
                {
                  id: "e-impl",
                  step: "Implement",
                  stepIndex: 0,
                  state: "STATE_FINISHED",
                  result: "RESULT_PASSED",
                },
                {
                  id: "e-verify",
                  step: "Verify",
                  stepIndex: 1,
                  state: "STATE_STARTED",
                  result: "RESULT_UNKNOWN",
                  run: { id: "run-verify", appId: "app-verify" },
                },
              ],
            },
          ],
        },
        { checks: OPEN_WORK_ORDER_CHECKS },
      ),
    });

    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-phase-checks-verify-1")).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-header-actions")).not.toBeInTheDocument();

    // The tab shows the check count. The page lists every score.
    for (const button of screen.getAllByRole("button", { name: "Show run details" })) {
      await user.click(button);
    }
    await user.click(screen.getByRole("tab", { name: "Checks 2" }));
    const summary = screen.getByTestId("redesign-console-summary");
    const onChecksPage = screen.getAllByText(/Moderate risk: retry policy/).filter((node) => !summary.contains(node));
    expect(onChecksPage).toHaveLength(1);
  });

  it("pins the pull request review to the waiting implement log", () => {
    renderPopup({
      fixture: splitRunFixtureForWorkOrder({
        ...OPEN_WORK_ORDER,
        title: "Ship idempotent refund retries",
        lineDispatches: [
          {
            id: "dispatch-waiting",
            line: { id: "line-1", name: "plan-and-implement" },
            state: "STATE_FINISHED",
            stepExecutions: [
              {
                id: "e-impl",
                step: "Implement",
                stepIndex: 0,
                state: "STATE_FINISHED",
                result: "RESULT_PASSED",
              },
            ],
          },
        ],
      }),
    });

    expect(screen.getByTestId("split-run-review")).toBeInTheDocument();
  });

  it("omits the decision footer when logs are complete and the order waits with no note", () => {
    renderPopup({
      fixture: splitRunFixtureForWorkOrder({
        ...OPEN_WORK_ORDER,
        title: "dasdas",
        statusNotes: [],
        assignees: [{ id: "user-1", name: "test test" }],
        lineDispatches: [
          {
            id: "dispatch-wait",
            line: { id: "line-1", name: "plan-and-implement" },
            state: "STATE_FINISHED",
            stepExecutions: [
              {
                id: "e-1",
                step: "dasdasdas",
                stepIndex: 0,
                state: "STATE_FINISHED",
                result: "RESULT_PASSED",
              },
            ],
          },
        ],
      }),
    });

    expect(screen.queryByTestId("split-run-header-actions")).not.toBeInTheDocument();
    expect(screen.queryByText("This task needs attention from test test.")).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-attention-note")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Reject" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Approve" })).not.toBeInTheDocument();
  });

  it("keeps the running log visible when the task has no note or checks", () => {
    renderPopup({ fixture: { ...SPLIT_RUN_RUNNING, waitingNotes: [], checks: [] } });

    expect(screen.queryByTestId("split-run-header-actions")).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Automations" })).not.toBeInTheDocument();
    expect(screen.queryByRole("switch", { name: "Follow" })).not.toBeInTheDocument();
    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-log-scroll")).not.toBeInTheDocument();
  });

  it("shows pull request review guidance beside the pull request list", async () => {
    const user = userEvent.setup();
    renderPopup({ fixture: splitRunFixtureForWorkOrder(OPEN_WORK_ORDER) });

    const panel = screen.getByTestId("redesign-console-summary");
    const note = within(panel).getByTestId("split-run-attention-note");
    expect(note).toHaveAttribute("data-variant", "pull-request");
    expect(within(note).getByRole("heading", { name: "The pull request is ready for review" })).toBeInTheDocument();
    expect(within(note).queryByText("Waiting for user review")).not.toBeInTheDocument();
    expect(within(note).queryByRole("list")).not.toBeInTheDocument();
    expect(note).toHaveTextContent("This task closes when the pull request is merged or closed.");
    const heading = within(note).getByRole("heading", { name: "The pull request is ready for review" });
    const reviewLink = within(note).getByRole("link", { name: "Review PR #6812" });
    expect(reviewLink).toHaveAttribute("href", "https://github.com/superplanehq/superplane/pull/6812");
    const closing = within(note).getByText("This task closes when the pull request is merged or closed.");
    expect(closing.parentElement).toBe(heading.parentElement);
    expect(note.querySelector(".lucide-git-pull-request")).toBeNull();
    expect(within(note).queryByText("PR Closure")).not.toBeInTheDocument();
    expect(within(note).queryByText(/ago/)).not.toBeInTheDocument();
    expect(within(note).queryByRole("button", { name: /Update manually/ })).not.toBeInTheDocument();
    expect(within(note).queryByRole("button", { name: "Approve" })).not.toBeInTheDocument();
    expect(within(note).queryByRole("button", { name: "More actions" })).not.toBeInTheDocument();

    const moreActions = screen.getByRole("button", { name: "More actions" });
    expect(moreActions.closest("header")).not.toBeNull();
    await user.click(moreActions);
    const menu = await screen.findByRole("menu");
    expect(within(menu).getByRole("menuitem", { name: "Reject" })).toBeInTheDocument();
    expect(within(menu).getByRole("menuitem", { name: "Approve" })).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-header-actions")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Stop and Close" })).not.toBeInTheDocument();
  });

  it("keeps Checks separate from the pull request review", () => {
    renderPopup({
      fixture: splitRunFixtureForWorkOrder(OPEN_WORK_ORDER, { checks: VERIFY_STEP_CHECKS }),
    });

    const summary = screen.getByTestId("redesign-console-summary");
    const note = within(summary).getByTestId("split-run-attention-note");
    expect(within(note).getByRole("heading", { name: "The pull request is ready for review" })).toBeInTheDocument();
    expect(note).toHaveTextContent("This task closes when the pull request is merged or closed.");
    const checks = within(summary).getByTestId("redesign-console-checks");
    const header = within(checks).getByRole("button", { name: "Merge confidence" });
    expect(header).toHaveAttribute("aria-expanded", "false");
    expect(within(checks).queryByText("Blast radius")).not.toBeInTheDocument();
    fireEvent.click(header);
    expect(within(checks).getByText("Blast radius")).toBeInTheDocument();
    expect(within(note).queryByText("Blast radius")).not.toBeInTheDocument();
  });

  it("keeps provider review available without manual merge on the production review strip", () => {
    renderPopup({ fixture: fixtureWithReviewPullRequest("STATE_OPEN") });

    const note = within(screen.getByTestId("redesign-console-summary")).getByTestId("split-run-attention-note");
    expect(within(note).getByRole("link", { name: "Review PR #6812" })).toHaveAttribute(
      "href",
      "https://github.com/superplanehq/superplane/pull/6812",
    );
    expect(within(note).queryByRole("button", { name: "Merge" })).not.toBeInTheDocument();
    expect(within(note).queryByRole("button", { name: "Merge method" })).not.toBeInTheDocument();
  });

  it("lists the reviewed pull request once, on the review strip only", () => {
    renderPopup({ fixture: fixtureWithReviewPullRequest("STATE_OPEN") });

    const summary = screen.getByTestId("redesign-console-summary");
    const note = within(summary).getByTestId("split-run-attention-note");
    expect(within(note).getByRole("link", { name: "Review PR #6812" })).toBeInTheDocument();
    expect(within(summary).queryByTestId("redesign-console-pull-requests")).not.toBeInTheDocument();
    // "Waiting" is the status, not a duration.
    expect(within(summary).queryByText("Duration")).not.toBeInTheDocument();
  });

  it("hides merge when the pull request is merged", () => {
    renderPopup({ fixture: fixtureWithReviewPullRequest("STATE_MERGED") });

    const note = within(screen.getByTestId("redesign-console-summary")).getByTestId("split-run-attention-note");
    expect(within(note).queryByTestId("split-run-merge-button")).not.toBeInTheDocument();
    expect(within(note).getByTestId("split-run-pr-merged")).toHaveTextContent("The pull request is merged.");
  });

  it("hides work-order close actions when the user cannot update the task", () => {
    renderPopup({
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      orderId: OPEN_WORK_ORDER.id,
      fixture: splitRunFixtureForWorkOrder(OPEN_WORK_ORDER),
      canUpdate: false,
    });

    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Reject" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Approve" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-stop")).not.toBeInTheDocument();
    expect(screen.queryByTestId("popup-work-order-archive-button")).not.toBeInTheDocument();
    expect(screen.queryByTestId("popup-edit-owner")).not.toBeInTheDocument();
    expect(screen.queryByTestId("task-edit-owner")).not.toBeInTheDocument();
    expect(screen.getByTestId("redesign-console-summary")).toHaveTextContent(
      splitRunFixtureForWorkOrder(OPEN_WORK_ORDER).owner.name,
    );
  });

  it("offers automation Stop on a live running task", () => {
    renderPopup({
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      factoryKey: PRIMARY_FACTORY_KEY,
      orderId: "wo-running",
      orderNumber: "103",
      fixture: SPLIT_RUN_RUNNING,
    });

    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    // Stop shows on the running card and on the summary strip.
    expect(screen.getAllByRole("button", { name: "Stop" })).toHaveLength(2);
    expect(screen.getByTestId("redesign-console-stop-run")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "View run" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Open run" })).not.toBeInTheDocument();
  });

  it("hides automation Stop when the user cannot update the task", () => {
    renderPopup({
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      orderId: "wo-running",
      fixture: SPLIT_RUN_RUNNING,
      canUpdate: false,
    });

    expect(screen.queryByRole("button", { name: "Stop" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Reject" })).not.toBeInTheDocument();
  });

  it("hides automation Rerun when the failed phase has no step index", () => {
    renderPopup({
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      orderId: "wo-failed-implement",
      fixture: splitRunFixtureForWorkOrder({
        id: "wo-failed-implement",
        title: "Later step",
        state: "STATE_OPEN",
        lineDispatches: [
          {
            id: "d-1",
            line: { id: "line-1", name: "Software delivery" },
            state: "STATE_ACTIVE",
            stepExecutions: [
              { id: "e-plan", step: "Planning", stepIndex: 0, state: "STATE_FINISHED", result: "RESULT_PASSED" },
              { id: "e-impl", step: "Implement", state: "STATE_FINISHED", result: "RESULT_FAILED" },
              { id: "e-verify", step: "Verify", stepIndex: 2, state: "STATE_STARTED", result: "RESULT_UNKNOWN" },
            ],
          },
        ],
      }),
    });

    expect(screen.queryByTestId(/split-run-phase-rerun-/)).not.toBeInTheDocument();
  });

  it("pins a default failed note and keeps Reopen on the note", () => {
    renderPopup({
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryKey: PRIMARY_FACTORY_KEY,
      orderNumber: BOARD_IMPLEMENT_FAILED_ORDER.number,
      fixture: splitRunFixtureForWorkOrder(BOARD_IMPLEMENT_FAILED_ORDER),
    });

    const note = screen.getByTestId("split-run-attention-note");
    expect(within(note).getByRole("heading", { name: "This task is closed as failed" })).toBeInTheDocument();
    expect(within(note).getByText("Reopen this task to start the line again.")).toBeInTheDocument();
    expect(within(note).queryByRole("link", { name: "View run details" })).not.toBeInTheDocument();
    expect(within(note).getByRole("button", { name: "Send to backlog" })).toBeInTheDocument();
    expect(within(note).getByRole("button", { name: "Reopen" })).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-header-actions")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Stop and Close" })).not.toBeInTheDocument();
  });

  it("offers Reject and Rerun on a failed open implement", () => {
    renderPopup({
      fixture: splitRunFixtureForWorkOrder({
        id: "wo-2",
        title: "Test task 2",
        state: "STATE_OPEN",
        lineDispatches: [
          {
            id: "d-1",
            line: { id: "line-1", name: "Software delivery" },
            state: "STATE_FINISHED",
            stepExecutions: [
              { id: "e-plan", step: "Planning", state: "STATE_FINISHED", result: "RESULT_PASSED" },
              {
                id: "e-impl",
                step: "Implementation",
                stepIndex: 1,
                state: "STATE_FINISHED",
                result: "RESULT_FAILED",
              },
            ],
          },
        ],
      }),
    });

    const note = screen.getByTestId("split-run-attention-note");
    expect(screen.queryByTestId("split-run-header-actions")).not.toBeInTheDocument();
    expect(within(note).getByRole("button", { name: "Reject" })).toBeInTheDocument();
    expect(within(note).getByRole("button", { name: "Rerun" })).toBeInTheDocument();
    expect(within(note).queryByRole("button", { name: "Approve" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Rerun step" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Choose how to stop" })).not.toBeInTheDocument();
  });

  it("explains a hosted credit failure and links to billing", () => {
    renderPopup({
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryKey: PRIMARY_FACTORY_KEY,
      fixture: splitRunFixtureForWorkOrder({
        id: "wo-credit",
        title: "Out of credit",
        state: "STATE_OPEN",
        lineDispatches: [
          {
            id: "d-1",
            line: { id: "line-1", name: "Software delivery" },
            state: "STATE_FINISHED",
            stepExecutions: [
              {
                id: "e-impl",
                step: "Implement",
                stepIndex: 0,
                state: "STATE_FINISHED",
                result: "RESULT_FAILED",
                failureReason: "no_hosted_credit",
                run: { id: "run-1", appId: "app-1" },
              },
            ],
          },
        ],
      }),
    });

    const note = screen.getByTestId("split-run-attention-note");
    expect(within(note).getByRole("heading", { name: "Implement did not pass" })).toBeInTheDocument();
    expect(
      within(note).getByText("This agent run is blocked. The organization has no SuperPlane hosted credit."),
    ).toBeInTheDocument();
    expect(within(note).getByRole("link", { name: "Add credits" })).toHaveAttribute(
      "href",
      factorySettingsSectionPath(FACTORIES_ORGANIZATION_ID, PRIMARY_FACTORY_KEY, "organization", "billing"),
    );
    expect(within(note).queryByRole("link", { name: "View run details" })).not.toBeInTheDocument();
    expect(within(note).getByRole("button", { name: "Rerun" })).toBeInTheDocument();
  });

  it("explains a hosted credit failure when backlog analysis does not start", () => {
    renderPopup({
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      factoryKey: PRIMARY_FACTORY_KEY,
      orderId: "wo-draft-credit",
      analysisRuns: [
        {
          canvasId: "canvas-1",
          workOrderId: "wo-draft-credit",
          run: {
            id: "run-1",
            state: "STATE_FINISHED",
            result: "RESULT_FAILED",
            createdAt: "2026-09-30T14:37:29Z",
          },
        },
      ],
      fixture: splitRunFixtureForWorkOrder(
        {
          id: "wo-draft-credit",
          title: "test",
          state: "STATE_DRAFT",
          lineDispatches: [],
        },
        {
          analysisRuns: [
            {
              canvasId: "canvas-1",
              workOrderId: "wo-draft-credit",
              run: {
                id: "run-1",
                state: "STATE_FINISHED",
                result: "RESULT_FAILED",
                createdAt: "2026-09-30T14:37:29Z",
                executions: [
                  {
                    id: "exec-1",
                    result: "RESULT_FAILED",
                    resultMessage: "This organization has no hosted credit.",
                  },
                ],
              },
            },
          ],
        },
      ),
    });

    const verdict = within(screen.getByTestId("task-chat-panel"))
      .getAllByTestId("split-run-intent-verdict")
      .find((element) => element.getAttribute("data-tone") === "blocked");
    if (!verdict) throw new Error("The credit verdict is missing.");
    expect(verdict).toHaveAttribute("data-tone", "blocked");
    expect(within(verdict).getByText("No credit")).toBeInTheDocument();
    expect(verdict).not.toHaveTextContent("This task is ready to start");
    expect(
      within(verdict).getByText("This agent run is blocked. The organization has no SuperPlane hosted credit.", {
        exact: false,
      }),
    ).toBeInTheDocument();
    expect(within(verdict).getByRole("link", { name: "Add credits" })).toHaveAttribute(
      "href",
      factorySettingsSectionPath(FACTORIES_ORGANIZATION_ID, PRIMARY_FACTORY_KEY, "organization", "billing"),
    );
  });

  it("keeps the billing link when a scored draft fails analysis for credit", () => {
    renderPopup({
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      factoryKey: PRIMARY_FACTORY_KEY,
      orderId: "wo-draft-credit-scored",
      analysisRuns: [
        {
          canvasId: "canvas-1",
          workOrderId: "wo-draft-credit-scored",
          run: {
            id: "run-1",
            state: "STATE_FINISHED",
            result: "RESULT_FAILED",
            createdAt: "2026-09-30T14:37:29Z",
          },
        },
      ],
      fixture: splitRunFixtureForWorkOrder(
        {
          id: "wo-draft-credit-scored",
          title: "test",
          state: "STATE_DRAFT",
          lineDispatches: [],
        },
        {
          demoArtifacts: false,
          checks: [
            { id: "clarity", name: "Clarity score", score: 5, maxScore: 5 },
            { id: "confidence", name: "Confidence score", score: 5, maxScore: 5 },
          ],
          analysisRuns: [
            {
              canvasId: "canvas-1",
              workOrderId: "wo-draft-credit-scored",
              run: {
                id: "run-1",
                state: "STATE_FINISHED",
                result: "RESULT_FAILED",
                createdAt: "2026-09-30T14:37:29Z",
                executions: [
                  {
                    id: "exec-1",
                    result: "RESULT_FAILED",
                    resultMessage: "This organization has no hosted credit.",
                  },
                ],
              },
            },
          ],
        },
      ),
    });

    const verdict = within(screen.getByTestId("task-chat-panel"))
      .getAllByTestId("split-run-intent-verdict")
      .find((element) => element.getAttribute("data-tone") === "blocked");
    if (!verdict) throw new Error("The credit verdict is missing.");
    expect(verdict).toHaveAttribute("data-tone", "blocked");
    expect(verdict).not.toHaveTextContent("This task is ready to start");
    expect(within(verdict).getByRole("link", { name: "Add credits" })).toHaveAttribute(
      "href",
      factorySettingsSectionPath(FACTORIES_ORGANIZATION_ID, PRIMARY_FACTORY_KEY, "organization", "billing"),
    );
  });

  it("offers Reject and Rerun after a person stops the run", () => {
    renderPopup({
      fixture: splitRunFixtureForWorkOrder({
        id: "wo-stopped",
        title: "Stopped job",
        state: "STATE_OPEN",
        lineDispatches: [
          {
            id: "d-1",
            line: { id: "line-1", name: "Software delivery" },
            state: "STATE_FINISHED",
            stepExecutions: [
              {
                id: "e-impl",
                step: "Implement",
                stepIndex: 0,
                state: "STATE_FINISHED",
                result: "RESULT_CANCELLED",
              },
            ],
          },
        ],
      }),
    });

    const note = screen.getByTestId("split-run-attention-note");
    expect(within(note).getByRole("heading", { name: "A person stopped this automation" })).toBeInTheDocument();
    expect(
      within(note).getByText("This automation did not finish. This task still needs a decision."),
    ).toBeInTheDocument();
    expect(within(note).getByRole("button", { name: "Reject" })).toBeInTheDocument();
    expect(within(note).getByRole("button", { name: "Rerun" })).toBeInTheDocument();
    expect(within(note).queryByRole("link", { name: "View run details" })).not.toBeInTheDocument();
    expect(screen.queryByTestId(/split-run-phase-rerun-/)).not.toBeInTheDocument();
  });

  it("names the person who stopped the automation", () => {
    renderPopup({
      fixture: splitRunFixtureForWorkOrder(
        {
          id: "wo-stopped-named",
          title: "Stopped job",
          state: "STATE_OPEN",
          lineDispatches: [
            {
              id: "d-1",
              line: { id: "line-1", name: "Software delivery" },
              state: "STATE_FINISHED",
              stepExecutions: [
                {
                  id: "e-impl",
                  step: "Implement",
                  stepIndex: 0,
                  state: "STATE_FINISHED",
                  result: "RESULT_CANCELLED",
                },
              ],
            },
          ],
        },
        { stoppedBy: { id: "user-1", name: "Alex", initials: "A" } },
      ),
    });

    const note = screen.getByTestId("split-run-attention-note");
    expect(within(note).getByTestId("work-order-mention")).toHaveTextContent("Alex");
    expect(within(note).getByRole("heading", { name: /stopped this automation/ })).toBeInTheDocument();
  });

  it("names the person who marked the task successful, with avatar", () => {
    renderPopup({
      fixture: splitRunFixtureForWorkOrder(LINE_BOARD_DONE_RECEIPTS_ORDER, {
        closer: {
          actor: { id: "user-1", name: "Alex", initials: "A", avatarUrl: "https://example.com/alex.png" },
        },
      }),
    });

    const note = screen.getByTestId("split-run-attention-note");
    expect(within(note).getByTestId("work-order-mention")).toHaveTextContent("Alex");
    expect(within(note).getByTestId("work-order-mention").querySelector("img")).toHaveAttribute(
      "src",
      "https://example.com/alex.png",
    );
    expect(within(note).getByRole("heading", { name: /marked this task as successful/ })).toBeInTheDocument();
  });

  it("keeps Reject and Approve off the header on a running order", () => {
    renderSplitRun();

    expect(screen.queryByTestId("split-run-header-actions")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Reject" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Approve" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Stop and Close" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-stop")).not.toBeInTheDocument();
    expect(screen.queryByTestId("popup-work-order-archive-button")).not.toBeInTheDocument();
  });

  it("archives a started open task and closes the popup", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    renderPopup({
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      orderId: OPEN_WORK_ORDER.id,
      fixture: splitRunFixtureForWorkOrder(OPEN_WORK_ORDER),
      onClose,
    });

    await user.click(screen.getByTestId("popup-work-order-archive-button"));

    await waitFor(() => {
      expect(closeMutateAsync).toHaveBeenCalledWith({ orderId: OPEN_WORK_ORDER.id, result: "RESULT_ARCHIVED" });
    });
    expect(showSuccessToast).toHaveBeenCalledWith("Task archived.");
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("hides Archive while an Implement run is pending", () => {
    const fixture = splitRunFixtureForWorkOrder({
      ...OPEN_WORK_ORDER,
      lineDispatches: [
        {
          id: "dispatch-pending-implement",
          line: { id: "line-1", name: "plan-and-implement" },
          state: "STATE_ACTIVE",
          stepExecutions: [
            {
              id: "e-impl",
              step: "Implement",
              stepIndex: 0,
              state: "STATE_PENDING",
              result: "RESULT_UNKNOWN",
            },
          ],
        },
      ],
    });

    expect(fixture.footer.kind).toBe("waiting");
    expect(fixture.footer.status).toBe("running");
    renderPopup({ fixture });

    expect(screen.queryByTestId("popup-work-order-archive-button")).not.toBeInTheDocument();
  });

  it("hides Archive in the header of a closed popup", () => {
    renderPopup({ fixture: splitRunFixtureForWorkOrder(LINE_BOARD_DONE_RECEIPTS_ORDER) });

    expect(screen.queryByTestId("popup-work-order-archive-button")).not.toBeInTheDocument();
  });

  it("opens a draft planning chat without a Start action", () => {
    renderPopup({ fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER) });

    const dialog = screen.getByRole("dialog");
    expect(screen.queryByRole("tab", { name: "Task" })).not.toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: "Automations" })).not.toBeInTheDocument();
    expect(within(dialog).getByTestId("split-run-plan-panel")).toBeInTheDocument();
    expect(within(dialog).queryByTestId("split-run-intent-chat")).not.toBeInTheDocument();
    expect(within(dialog).getByTestId("split-run-source")).toBeInTheDocument();
    expect(within(dialog).queryByRole("button", { name: "Start" })).not.toBeInTheDocument();
    expect(within(dialog).queryByRole("button", { name: "Open plan" })).not.toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Archive" })).toBeInTheDocument();
  });

  it("hides Refine on a backlog draft", () => {
    renderPopup({ fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER) });

    expect(screen.queryByRole("button", { name: "Refine" })).toBeNull();
  });

  it("shows the console with a Start note on a Planning-off draft", async () => {
    const user = userEvent.setup();
    factoryPlanning.current = { enabled: false, clarity: true, confidence: true };
    renderPopup({ fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER) });
    await user.click(screen.getByRole("button", { name: "Toggle task description" }));

    expect(screen.queryByRole("tablist", { name: "Task views" })).not.toBeInTheDocument();
    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-intent-chat")).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-intent-session")).not.toBeInTheDocument();
    const description = screen.getByTestId("redesign-console-task-description");
    expect(description).toHaveTextContent("emoji reactions");
    expect(within(description).getByTestId("split-run-source")).toHaveTextContent("Leonardo DiCaprio");
    expect(within(description).getByTestId("redesign-console-intake-added-by")).toHaveTextContent("Created manually");
    expect(screen.getByTestId("split-run-description-edit")).toBeInTheDocument();
    const note = within(screen.getByTestId("redesign-console-summary")).getByTestId("split-run-attention-note");
    expect(note).toHaveTextContent("This task is ready to start");
    expect(within(note).getByRole("button", { name: "Start" })).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-intent-status-card")).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-intent-composer")).not.toBeInTheDocument();
    expect(screen.getByTestId("work-order-split-run").className).toContain("w-[min(70rem");
    expect(screen.getByTestId("work-order-split-run").className).not.toContain("w-[min(72rem");
  });

  it.each([
    {
      name: "no plan despite remaining credit",
      billing: { hostedExecutionAllowed: false, remainingCreditCents: "5000", hostedCreditAvailable: true },
      usage: {},
      message: "Agent runs need an active plan.",
    },
    {
      name: "no organization credit",
      billing: { hostedExecutionAllowed: true, remainingCreditCents: "0", hostedCreditAvailable: false },
      usage: {},
      message: "The organization has no SuperPlane hosted credit.",
    },
    {
      name: "an exhausted workspace budget",
      billing: { hostedExecutionAllowed: true, remainingCreditCents: "5000", hostedCreditAvailable: true },
      usage: { hostedSpendBudgetCents: "1000", factoryRemainingCreditCents: "0", factoryHostedBudgetAvailable: false },
      message: "This workspace has no hosted credit budget left.",
    },
    {
      name: "a required payment method",
      billing: { hostedExecutionAllowed: false, requirePaymentMethod: true, hasPaymentMethod: false },
      usage: {},
      message: "Add a payment method in Billing to start this task.",
    },
  ])("disables Start and explains $name before dispatch", async ({ billing, usage, message }) => {
    factoryPlanning.current = { enabled: false, clarity: true, confidence: true };
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    client.setQueryData(organizationBillingQueryKey(FACTORIES_ORGANIZATION_ID), billing);
    client.setQueryData(
      [...factoryQueryKeys.detail(FACTORIES_ORGANIZATION_ID, PRIMARY_FACTORY_ID), "usage", 30],
      usage,
    );
    seedHostedLineModels(client);
    const onDispatch = vi.fn();
    renderPopup(
      {
        organizationId: FACTORIES_ORGANIZATION_ID,
        factoryId: PRIMARY_FACTORY_ID,
        factoryKey: PRIMARY_FACTORY_KEY,
        fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER),
        canDispatch: true,
        onDispatch,
      },
      client,
    );

    const note = screen.getByTestId("split-run-attention-note");
    expect(note).toHaveTextContent(message);
    expect(note).not.toHaveTextContent("This task is ready to start");
    const start = within(note).getByRole("button", { name: "Start" });
    expect(start).toBeDisabled();
    await userEvent.setup().click(start);
    expect(onDispatch).not.toHaveBeenCalled();
    expect(within(note).getByRole("link")).toHaveAttribute(
      "href",
      factorySettingsSectionPath(FACTORIES_ORGANIZATION_ID, PRIMARY_FACTORY_KEY, "organization", "billing"),
    );
  });

  it("keeps Start available when a sub-cent balance rounds down to zero cents", async () => {
    factoryPlanning.current = { enabled: false, clarity: true, confidence: true };
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    client.setQueryData(organizationBillingQueryKey(FACTORIES_ORGANIZATION_ID), {
      hostedExecutionAllowed: true,
      remainingCreditCents: "0",
      hostedCreditAvailable: true,
    });
    client.setQueryData([...factoryQueryKeys.detail(FACTORIES_ORGANIZATION_ID, PRIMARY_FACTORY_ID), "usage", 30], {
      hostedSpendBudgetCents: "1000",
      factoryRemainingCreditCents: "0",
      factoryHostedBudgetAvailable: true,
    });
    seedHostedLineModels(client);
    const onDispatch = vi.fn();
    renderPopup(
      {
        organizationId: FACTORIES_ORGANIZATION_ID,
        factoryId: PRIMARY_FACTORY_ID,
        factoryKey: PRIMARY_FACTORY_KEY,
        fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER),
        canDispatch: true,
        onDispatch,
      },
      client,
    );

    const start = screen.getByRole("button", { name: "Start" });
    expect(start).toBeEnabled();
    await userEvent.setup().click(start);
    expect(onDispatch).toHaveBeenCalledTimes(1);
  });

  it("keeps Start available on a line that runs on the organization's own keys", async () => {
    factoryPlanning.current = { enabled: false, clarity: true, confidence: true };
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    client.setQueryData(organizationBillingQueryKey(FACTORIES_ORGANIZATION_ID), {
      hostedExecutionAllowed: true,
      remainingCreditCents: "0",
      hostedCreditAvailable: false,
    });
    client.setQueryData([...factoryQueryKeys.detail(FACTORIES_ORGANIZATION_ID, PRIMARY_FACTORY_ID), "usage", 30], {
      hostedSpendBudgetCents: "1000",
      factoryRemainingCreditCents: "0",
      factoryHostedBudgetAvailable: false,
    });
    client.setQueryData(
      factoryLineRunnerModelsQueryKey(FACTORIES_ORGANIZATION_ID, PRIMARY_FACTORY_ID, "plan-and-implement"),
      { models: [{ id: "claude-sonnet-4-6", name: "claude-sonnet-4-6" }], usesHostedFunding: false },
    );
    const onDispatch = vi.fn();
    renderPopup(
      {
        organizationId: FACTORIES_ORGANIZATION_ID,
        factoryId: PRIMARY_FACTORY_ID,
        factoryKey: PRIMARY_FACTORY_KEY,
        fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER),
        canDispatch: true,
        onDispatch,
      },
      client,
    );

    const start = screen.getByRole("button", { name: "Start" });
    expect(start).toBeEnabled();
    await userEvent.setup().click(start);
    expect(onDispatch).toHaveBeenCalledTimes(1);
  });

  it("blocks Start on a line that runs on the organization's own keys when no plan is active", async () => {
    factoryPlanning.current = { enabled: false, clarity: true, confidence: true };
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    client.setQueryData(organizationBillingQueryKey(FACTORIES_ORGANIZATION_ID), {
      hostedExecutionAllowed: false,
      remainingCreditCents: "0",
      hostedCreditAvailable: false,
    });
    client.setQueryData(
      factoryLineRunnerModelsQueryKey(FACTORIES_ORGANIZATION_ID, PRIMARY_FACTORY_ID, "plan-and-implement"),
      { models: [{ id: "claude-sonnet-4-6", name: "claude-sonnet-4-6" }], usesHostedFunding: false },
    );
    const onDispatch = vi.fn();
    renderPopup(
      {
        organizationId: FACTORIES_ORGANIZATION_ID,
        factoryId: PRIMARY_FACTORY_ID,
        factoryKey: PRIMARY_FACTORY_KEY,
        fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER),
        canDispatch: true,
        onDispatch,
      },
      client,
    );

    const note = screen.getByTestId("split-run-attention-note");
    expect(note).toHaveTextContent("Agent runs need an active plan.");
    expect(within(note).getByRole("button", { name: "Start" })).toBeDisabled();
    await userEvent.setup().click(within(note).getByRole("button", { name: "Start" }));
    expect(onDispatch).not.toHaveBeenCalled();
  });

  it.each([
    { name: "credit is low but positive", enabled: true, credit: "1", allowed: true, creditAvailable: true },
    { name: "product billing is off", enabled: false, credit: "0", allowed: false, creditAvailable: false },
  ])("keeps Start available when $name", async ({ enabled, credit, allowed, creditAvailable }) => {
    billingProductEnabled.current = enabled;
    factoryPlanning.current = { enabled: false, clarity: true, confidence: true };
    const client = new QueryClient();
    client.setQueryData(organizationBillingQueryKey(FACTORIES_ORGANIZATION_ID), {
      hostedExecutionAllowed: allowed,
      remainingCreditCents: credit,
      hostedCreditAvailable: creditAvailable,
    });
    // Without a workspace cap, a zero workspace remainder does not block runs.
    client.setQueryData([...factoryQueryKeys.detail(FACTORIES_ORGANIZATION_ID, PRIMARY_FACTORY_ID), "usage", 30], {
      factoryRemainingCreditCents: "0",
      factoryHostedBudgetAvailable: true,
    });
    seedHostedLineModels(client);
    const onDispatch = vi.fn();
    renderPopup(
      {
        organizationId: FACTORIES_ORGANIZATION_ID,
        factoryId: PRIMARY_FACTORY_ID,
        fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER),
        canDispatch: true,
        onDispatch,
      },
      client,
    );

    expect(screen.getByRole("button", { name: "Start" })).toBeEnabled();
    await userEvent.setup().click(screen.getByRole("button", { name: "Start" }));
    expect(onDispatch).toHaveBeenCalledTimes(1);
  });

  it("enables Start when the current billing balance is restored", async () => {
    factoryPlanning.current = { enabled: false, clarity: true, confidence: true };
    const client = new QueryClient();
    const billingKey = organizationBillingQueryKey(FACTORIES_ORGANIZATION_ID);
    client.setQueryData(billingKey, {
      hostedExecutionAllowed: true,
      remainingCreditCents: "0",
      hostedCreditAvailable: false,
    });
    seedHostedLineModels(client);
    const onDispatch = vi.fn();
    renderPopup(
      {
        organizationId: FACTORIES_ORGANIZATION_ID,
        factoryId: PRIMARY_FACTORY_ID,
        fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER),
        canDispatch: true,
        onDispatch,
      },
      client,
    );
    expect(screen.getByRole("button", { name: "Start" })).toBeDisabled();

    act(() =>
      client.setQueryData(billingKey, {
        hostedExecutionAllowed: true,
        remainingCreditCents: "5000",
        hostedCreditAvailable: true,
      }),
    );

    await waitFor(() => expect(screen.getByRole("button", { name: "Start" })).toBeEnabled());
    expect(screen.getByTestId("split-run-attention-note")).toHaveTextContent("This task is ready to start");
    await userEvent.setup().click(screen.getByRole("button", { name: "Start" }));
    expect(onDispatch).toHaveBeenCalledTimes(1);
  });

  it("keeps Archive available while a draft is under analysis", () => {
    renderPopup({
      fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, {
        analysisRuns: [
          {
            canvasId: "canvas-backlog",
            workOrderId: DRAFT_WORK_ORDER.id ?? "",
            run: {
              id: "run-analysis",
              canvasId: "canvas-backlog",
              state: "STATE_STARTED",
              createdAt: "2026-08-28T12:00:00Z",
              updatedAt: "2026-08-28T12:00:00Z",
            },
          },
        ],
      }),
    });

    expect(screen.queryByRole("tab", { name: "Task" })).not.toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: "Automations" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-intent-decision-tip")).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-intent-confidence")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Refine" })).not.toBeInTheDocument();
    expect(screen.getByTestId("popup-work-order-archive-button")).toHaveAttribute("aria-label", "Archive");
  });

  it("replaces chat with the console after Start", () => {
    renderPopup({ fixture: splitRunFixtureForWorkOrder(BOARD_IMPLEMENT_NOTIFY_ORDER) });

    expect(screen.queryByRole("tablist", { name: "Task views" })).not.toBeInTheDocument();
    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.getByTestId("redesign-console-summary")).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-intent-chat")).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-intent-request")).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-intent-confidence")).not.toBeInTheDocument();
  });

  it("shows the console after reopen when the started card has a score", () => {
    renderPopup({
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      orderId: OPEN_WORK_ORDER.id,
      fixture: splitRunFixtureForWorkOrder(OPEN_WORK_ORDER, { checks: OPEN_WORK_ORDER_CHECKS }),
    });

    expect(screen.queryByRole("tablist", { name: "Task views" })).not.toBeInTheDocument();
    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-intent-request")).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-overview-checks")).not.toBeInTheDocument();
  });

  it("hides source, artifacts, and pull requests on the description tab", async () => {
    renderPopup({
      fixture: withPublishedSpec(
        splitRunFixtureForWorkOrder(REVIEW_CANDIDATE_WORK_ORDERS[0], { checks: OPEN_WORK_ORDER_CHECKS }),
      ),
    });

    const tab = screen.getByTestId("split-run-work-order-tab");
    expect(within(tab).queryByTestId("split-run-intent-session")).not.toBeInTheDocument();
    expect(within(tab).getByTestId("split-run-description")).toHaveTextContent(
      "Webhook delivery stops after a transient provider error",
    );
    expect(within(tab).queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
    expect(within(tab).queryByTestId("split-run-overview-sidebar")).not.toBeInTheDocument();
    expect(within(tab).queryByRole("heading", { name: "Source" })).not.toBeInTheDocument();
    expect(within(tab).queryByRole("heading", { name: "Artifacts" })).not.toBeInTheDocument();
    expect(within(tab).queryByRole("heading", { name: "Pull requests" })).not.toBeInTheDocument();
    expect(within(tab).getByTestId("split-run-intent-document")).toBeInTheDocument();
    expect(within(tab).queryByTestId("split-run-intent-confidence")).not.toBeInTheDocument();
    expect(within(tab).getByTestId("split-run-intent-plan-updated")).toBeInTheDocument();
    expect(within(tab).queryByTestId("split-run-check-comment-wo-review-pay-842-confidence")).not.toBeInTheDocument();
    expect(
      within(screen.getByTestId("split-run-draft-action-group")).getByRole("button", { name: "Start" }),
    ).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-attention-note")).not.toBeInTheDocument();
    expect(screen.getByTestId("split-run-intent-document").hasAttribute("data-refine-chat-solo")).toBe(true);
    await userEvent.click(screen.getByRole("button", { name: "Open plan" }));
    expect(screen.getByTestId("split-run-intent-document").hasAttribute("data-refine-chat-solo")).toBe(false);
    expect(screen.getByTestId("split-run-intent-document").hasAttribute("data-refine-plan-open")).toBe(true);
    expect(within(tab).getByTestId("split-run-check-comment-check-risk-review")).not.toHaveAttribute("open");
    expect(within(tab).getByTestId("split-run-check-comment-check-code-coverage")).not.toHaveAttribute("open");
    expect(within(tab).getByText(/Moderate risk: retry policy/)).toBeInTheDocument();
    expect(within(tab).getByText(/The change replaces the retry policy/)).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-checks")).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-header-actions")).not.toBeInTheDocument();
  });

  it("keeps the verdict and both score slots on the matrix while a review draft is analyzed", () => {
    const order = REVIEW_CANDIDATE_WORK_ORDERS[0];
    renderPopup({
      analysisRuns: [
        {
          canvasId: "canvas-plan",
          workOrderId: order.id ?? "",
          run: {
            id: "run-review",
            state: "STATE_STARTED",
            createdAt: "2026-09-30T14:37:29Z",
          },
        },
      ],
      fixture: splitRunFixtureForWorkOrder(order, { isAnalyzing: true }),
    });

    const tab = screen.getByTestId("split-run-work-order-tab");
    expect(within(tab).queryByTestId("split-run-intent-confidence")).not.toBeInTheDocument();
    expect(within(tab).getByTestId("split-run-intent-plan-updated")).toBeInTheDocument();
    const verdict = within(tab).getByTestId("split-run-intent-verdict");
    expect(verdict).toHaveAttribute("data-tone", "analyzing");
    expect(within(verdict).getByTestId("split-run-intent-verdict-analyzing").querySelector(".t-matrix")).not.toBeNull();
    const chips = within(tab).getByTestId("split-run-intent-composer-chips");
    expect(within(chips).getByTestId("split-run-intent-composer-score-analyzing")).toBeInTheDocument();
    expect(within(chips).getByTestId("split-run-intent-composer-confidence-analyzing")).toBeInTheDocument();
    expect(within(chips).queryByTestId("split-run-intent-composer-confidence")).not.toBeInTheDocument();
    expect(within(tab).getByTestId("split-run-intent-status-card")).toHaveAttribute("data-slot", "frame");
    expect(within(tab).getByTestId("split-run-intent-document")).toBeInTheDocument();
    expect(within(tab).getByRole("button", { name: "Start" })).toBeInTheDocument();
    expect(within(tab).getByTestId("split-run-draft-model")).toBeDisabled();
  });

  it("opens and closes a check with details and summary", async () => {
    const user = userEvent.setup();
    renderPopup({
      fixture: withPublishedSpec(
        splitRunFixtureForWorkOrder(REVIEW_CANDIDATE_WORK_ORDERS[0], { checks: OPEN_WORK_ORDER_CHECKS }),
      ),
    });

    await user.click(screen.getByRole("button", { name: "Open plan" }));
    const risk = screen.getByTestId("split-run-check-comment-check-risk-review");
    const coverage = screen.getByTestId("split-run-check-comment-check-code-coverage");
    expect(risk).not.toHaveAttribute("open");
    expect(coverage).not.toHaveAttribute("open");

    await user.click(screen.getByTestId("split-run-check-comment-toggle-check-code-coverage"));
    expect(coverage).toHaveAttribute("open");
  });

  it("shows the full check summary without a one-line clamp", async () => {
    renderPopup({
      fixture: withPublishedSpec(
        splitRunFixtureForWorkOrder(REVIEW_CANDIDATE_WORK_ORDERS[0], { checks: OPEN_WORK_ORDER_CHECKS }),
      ),
    });

    await userEvent.click(screen.getByRole("button", { name: "Open plan" }));
    const risk = screen.getByTestId("split-run-check-comment-check-risk-review");
    const summary = within(risk).getByText(/Moderate risk: retry policy changes affect every refund path/);
    expect(summary.tagName).toBe("P");
    expect(summary).not.toHaveClass("truncate");
    expect(summary).toHaveClass("break-words");
  });

  it("keeps description check comments off the console when the task is not a draft", () => {
    renderPopup({
      fixture: splitRunFixtureForWorkOrder(
        {
          ...OPEN_WORK_ORDER,
          title: "Add refund reason enum to schema",
          lineDispatches: [
            {
              id: "dispatch-verify",
              line: { id: "line-1", name: "plan-and-implement" },
              state: "STATE_ACTIVE",
              stepExecutions: [
                {
                  id: "e-verify",
                  step: "Verify",
                  stepIndex: 2,
                  state: "STATE_STARTED",
                  result: "RESULT_UNKNOWN",
                },
              ],
            },
          ],
        },
        { checks: OPEN_WORK_ORDER_CHECKS },
      ),
    });

    expect(screen.queryByRole("tablist", { name: "Task views" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-check-comment-check-risk-review")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
  });

  it("hides confidence on a downstream task and keeps other checks", () => {
    renderPopup({
      fixture: splitRunFixtureForWorkOrder(LINE_BOARD_VERIFY_ENUM_ORDER, { checks: VERIFY_STEP_CHECKS }),
    });

    expect(screen.queryByTestId("split-run-intent-confidence")).not.toBeInTheDocument();
    expect(screen.queryByText(/fit for an agent on this factory line/)).toBeNull();
    const summary = screen.getByTestId("redesign-console-summary");
    const header = within(summary).getByRole("button", { name: "Merge confidence" });
    fireEvent.click(header);
    expect(within(summary).getByText("Blast radius")).toBeInTheDocument();
    fireEvent.click(header);
    expect(within(summary).queryByText("Blast radius")).not.toBeInTheDocument();
  });

  it("shows the console when a GitHub automation created the draft", () => {
    factoryPlanning.current = { enabled: false, clarity: true, confidence: true };
    renderPopup({
      factoryId: PRIMARY_FACTORY_ID,
      orderId: INGEST_DRAFT_WORK_ORDER.id,
      fixture: splitRunFixtureForWorkOrder(INGEST_DRAFT_WORK_ORDER),
    });

    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-phase-backlog")).not.toBeInTheDocument();
    expect(screen.queryByTestId("run-overlay-compact-canvas")).not.toBeInTheDocument();
  });

  it("shows a successful result in the summary panel", () => {
    renderPopup({ fixture: splitRunFixtureForWorkOrder(LINE_BOARD_DONE_RECEIPTS_ORDER) });

    const panel = screen.getByTestId("redesign-console-summary");
    const note = within(panel).getByTestId("split-run-attention-note");
    expect(screen.queryByTestId("split-run-header-actions")).not.toBeInTheDocument();
    expect(within(note).getByRole("heading", { name: "This task succeeded" })).toBeInTheDocument();
    expect(within(note).getByText("The work is done. The result met the goal.")).toBeInTheDocument();
    expect(within(note).queryByRole("button", { name: "Reopen" })).not.toBeInTheDocument();
    expect(screen.queryByRole("tablist", { name: "Task views" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-intent-request")).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-intent-confidence")).not.toBeInTheDocument();

    // The result reads top-down: pull request, then artifacts, then details.
    const pullRequestSection = within(panel).getByTestId("redesign-console-pull-requests");
    expect(within(pullRequestSection).getByRole("link", { name: /#510/ })).toBeInTheDocument();
    const artifactsSection = within(panel).getByTestId("redesign-console-artifacts");
    expect(
      pullRequestSection.compareDocumentPosition(artifactsSection) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    // The pull request supersedes its branch, so the branch is not listed again.
    expect(within(panel).queryByRole("link", { name: /feature\// })).not.toBeInTheDocument();
    expect(within(panel).getByText("Duration")).toBeInTheDocument();
  });

  it("shows the author on a manual source when the task has no owner", () => {
    renderPopup({
      fixture: splitRunFixtureForWorkOrder({
        ...LINE_BOARD_DONE_RECEIPTS_ORDER,
        origin: undefined,
        createdBy: { user: { id: "user-owner-1", name: "Igor Šarčević" } },
        assignees: [],
      }),
    });

    const panel = screen.getByTestId("redesign-console-summary");
    expect(within(panel).getByTestId("empty-owner-mark")).toBeInTheDocument();
    expect(within(panel).queryByText("Source")).not.toBeInTheDocument();
    expect(within(panel).queryByText("Created manually")).not.toBeInTheDocument();
    expect(within(panel).queryByText("Igor Šarčević")).not.toBeInTheDocument();
    const intake = screen.getByTestId("redesign-console-task-description");
    expect(within(intake).getByTestId("split-run-source")).toHaveTextContent("Igor Šarčević");
    expect(within(intake).getByTestId("redesign-console-intake-added-by")).toHaveTextContent("Created manually");
  });

  it("shows a manual author on Intake when that person owns the task", () => {
    renderPopup({
      fixture: splitRunFixtureForWorkOrder({
        ...LINE_BOARD_DONE_RECEIPTS_ORDER,
        origin: undefined,
        createdBy: { user: { id: "user-owner-1", name: "Igor Šarčević" } },
        assignees: [{ id: "user-owner-1", name: "Igor Šarčević" }],
      }),
    });

    const panel = screen.getByTestId("redesign-console-summary");
    expect(within(panel).queryByText("Source")).not.toBeInTheDocument();
    expect(within(panel).queryByText("Created manually")).not.toBeInTheDocument();
    expect(within(panel).getAllByText("Igor Šarčević", { ignore: "script, style, title" })).toHaveLength(1);
    const intake = screen.getByTestId("redesign-console-task-description");
    expect(within(intake).getByTestId("split-run-source")).toHaveTextContent("Igor Šarčević");
    expect(within(intake).getByTestId("redesign-console-intake-added-by")).toHaveTextContent("Created manually");
  });

  it("shows an unsuccessful result in the summary panel", () => {
    renderPopup({ fixture: splitRunFixtureForWorkOrder(BOARD_DONE_REJECTED_ORDER) });

    const panel = screen.getByTestId("redesign-console-summary");
    const note = within(panel).getByTestId("split-run-attention-note");
    expect(within(note).getByRole("heading", { name: "This task did not succeed" })).toBeInTheDocument();
    expect(within(note).getByText("The work is done. The result did not meet the goal.")).toBeInTheDocument();
    expect(within(note).getByRole("button", { name: "Send to backlog" })).toBeInTheDocument();
    expect(within(note).getByRole("button", { name: "Reopen" })).toBeInTheDocument();
  });

  it("hides invented files and ledger pull requests on a live task", () => {
    renderPopup({
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      orderId: LINE_BOARD_DONE_RECEIPTS_ORDER.id,
      fixture: splitRunFixtureForWorkOrder(LINE_BOARD_DONE_RECEIPTS_ORDER, { demoArtifacts: false }),
    });

    expect(screen.getByTestId("redesign-console-summary")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /#510/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "closure.md" })).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /merge-screenshot/ })).not.toBeInTheDocument();
  });

  it("shows a failed implement stream with Reject and Rerun on the note", () => {
    renderPopup({ fixture: splitRunFixtureForWorkOrder(FAILED_WORK_ORDER) });

    const note = screen.getByTestId("split-run-attention-note");
    expect(screen.queryByTestId("split-run-header-actions")).not.toBeInTheDocument();
    expect(within(note).getByRole("button", { name: "Reject" })).toBeInTheDocument();
    expect(within(note).getByRole("button", { name: "Rerun" })).toBeInTheDocument();
    expect(within(note).queryByRole("button", { name: "Approve" })).not.toBeInTheDocument();
    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-stream-implement-0")).not.toBeInTheDocument();
  });

  it("expands the new implement run after a rerun of the same step", () => {
    const fixture = splitRunFixtureForWorkOrder(
      {
        id: "wo-2",
        title: "Test task 2",
        state: "STATE_OPEN",
        lineDispatches: [
          {
            id: "d-1",
            line: { id: "line-1", name: "Software delivery" },
            state: "STATE_ACTIVE",
            stepExecutions: [
              {
                id: "e-plan",
                step: "Planning",
                state: "STATE_FINISHED",
                result: "RESULT_PASSED",
                run: { id: "run-plan" },
              },
              {
                id: "e-impl-old",
                step: "Implementation",
                stepIndex: 1,
                state: "STATE_FINISHED",
                result: "RESULT_FAILED",
                run: { id: "run-old" },
              },
              {
                id: "e-impl-new",
                step: "Implementation",
                stepIndex: 1,
                state: "STATE_STARTED",
                result: "RESULT_UNKNOWN",
                run: { id: "run-new" },
              },
            ],
          },
        ],
      },
      { lineId: "line-1" },
    );
    const implementPhases = fixture.phases.filter((phase) => phase.name === "Implement");

    renderPopup({ fixture });

    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.queryByTestId(`split-run-phase-${implementPhases[1].id}`)).not.toBeInTheDocument();
  });

  it("opens the selected step log when a log row is clicked", () => {
    renderSplitRun();

    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-phase-backlog")).not.toBeInTheDocument();
    expect(screen.queryByTestId("run-overlay-compact-canvas")).not.toBeInTheDocument();
  });

  it("does not show Edit automation on the console", () => {
    renderPopup({
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryKey: PRIMARY_FACTORY_KEY,
      orderNumber: BOARD_IMPLEMENT_NOTIFY_ORDER.number,
      fixture: splitRunFixtureForWorkOrder(BOARD_IMPLEMENT_NOTIFY_ORDER),
    });

    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-phase-pr-creation-2")).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Edit automation" })).not.toBeInTheDocument();
  });

  it("opens a mapped implement-running task on the implement log", () => {
    renderPopup({
      fixture: splitRunFixtureForWorkOrder({
        ...OPEN_WORK_ORDER,
        title: "Implement job",
        lineDispatches: [
          {
            id: "dispatch-1",
            line: { id: "line-1", name: "plan-and-implement" },
            state: "STATE_ACTIVE",
            stepExecutions: [
              { id: "e-impl", step: "Implement", stepIndex: 0, state: "STATE_STARTED", result: "RESULT_UNKNOWN" },
            ],
          },
        ],
      }),
    });

    expect(screen.getByRole("heading", { name: "RF-101 Implement job" })).toBeInTheDocument();
    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-phase-ingest")).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-stream-implement-0")).not.toBeInTheDocument();
    expect(screen.queryByTestId("run-overlay-compact-canvas")).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-header-actions")).not.toBeInTheDocument();
  });

  it("highlights the PR Closure log for the selected canvas component", () => {
    renderPopup({
      fixture: {
        ...SPLIT_RUN_RUNNING,
        title: "Send refund receipts after provider confirm",
        lineStatus: "passed",
        footer: buildSplitRunFooter({ kind: "done" }),
        footerTone: "done",
        currentPhaseId: "done",
        phases: [
          ...SPLIT_RUN_RUNNING.phases.map((phase) => ({ ...phase, status: "passed" as const })),
          {
            id: "done",
            name: "Done",
            status: "passed",
            duration: "1m 12s",
            componentName: "PR Closure",
            artifacts: [],
            stream: [],
            canvasSteps: [],
          },
        ],
      },
    });

    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-phase-done")).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-stream-done")).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-canvas-node-find-pull-request")).not.toBeInTheDocument();
  });

  it("lets you rename the title on a draft", async () => {
    const user = userEvent.setup();
    renderPopup({ fixture: splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER) });

    const heading = screen.getByRole("heading", { name: "RF-105 Draft: rework refund telemetry" });
    expect(within(heading).getByTestId("popup-work-order-key")).toHaveTextContent("RF-105");
    expect(screen.queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
    await user.click(screen.getByTestId("popup-work-order-title"));
    const titleInput = await screen.findByTestId("popup-work-order-title-input");
    expect(titleInput).toHaveValue("Draft: rework refund telemetry");
    expect(within(heading).getByTestId("popup-work-order-key")).toHaveTextContent("RF-105");
    await user.clear(titleInput);
    await user.type(titleInput, "Renamed draft");
    await user.keyboard("{Enter}");
    expect(screen.getByTestId("popup-work-order-title")).toHaveTextContent("Renamed draft");
    expect(screen.getByTestId("popup-work-order-title")).not.toHaveTextContent("RF-105");
    expect(screen.getByRole("heading", { name: "RF-105 Renamed draft" })).toBeInTheDocument();
    expect(screen.getByTestId("popup-work-order-key")).toHaveTextContent("RF-105");
  });

  it("shows the title alone when the task has no key and no number", () => {
    renderPopup({
      fixture: splitRunFixtureForWorkOrder({ ...DRAFT_WORK_ORDER, key: "", number: "" }),
    });

    expect(screen.getByRole("heading", { name: "Draft: rework refund telemetry" })).toBeInTheDocument();
    expect(screen.queryByTestId("popup-work-order-key")).not.toBeInTheDocument();
  });

  it("builds the heading key from the workspace key and task number", () => {
    renderPopup({
      fixture: splitRunFixtureForWorkOrder({ ...OPEN_WORK_ORDER, key: "" }),
      factoryKey: "RF",
      orderNumber: "101",
    });

    expect(screen.getByTestId("popup-work-order-key")).toHaveTextContent("RF-101");
    expect(screen.getByRole("heading", { name: "RF-101 Reconcile duplicate refunds in ledger" })).toBeInTheDocument();
  });

  it("does not let you edit a completed task", () => {
    renderPopup({
      organizationId: FACTORIES_ORGANIZATION_ID,
      factoryId: PRIMARY_FACTORY_ID,
      orderId: "wo-done",
      fixture: {
        ...SPLIT_RUN_RUNNING,
        footer: buildSplitRunFooter({ kind: "done" }),
        footerTone: "done",
      },
    });

    expect(screen.queryByTestId("popup-work-order-title")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("popup-edit-owner")).not.toBeInTheDocument();
    expect(screen.queryByTestId("task-edit-owner")).not.toBeInTheDocument();
    expect(screen.getByTestId("redesign-console-summary")).toHaveTextContent(SPLIT_RUN_RUNNING.owner.name);
  });
});
