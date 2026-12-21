import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";

import {
  meDescribeCodexConnection,
  factoriesListFactoryOwnerEligibility,
  type FactoriesFactory,
  type FactoriesFactoryCodexConnection,
  type FactoriesFactoryIntake,
  type FactoriesWorkOrder,
  type FactoryAutomation,
} from "@/api-client";
import type * as canvasData from "@/hooks/useCanvasData";
import { showErrorToast } from "@/lib/toast";
import { unmockedSrc } from "@/test/unmockedModule";
import { SubscriptionActionProvider } from "../subscriptions/SubscriptionActionProvider";
import { factoryCodexConnectionKey } from "./onboarding/useFactoryCodexConnection";

vi.mock("@/api-client", () => ({
  ...unmockedSrc<Record<string, unknown>>("api-client/index.ts"),
  meDescribeCodexConnection: vi.fn(),
  factoriesListFactoryOwnerEligibility: vi.fn(),
}));

vi.mock("@/lib/toast", () => ({
  ...unmockedSrc<Record<string, unknown>>("lib/toast"),
  showErrorToast: vi.fn(),
}));

vi.mock("@monaco-editor/react", () => {
  function MockMonacoEditor({ value, onChange }: { value?: string; onChange?: (value: string | undefined) => void }) {
    return <textarea value={value ?? ""} onChange={(event) => onChange?.(event.target.value)} />;
  }
  return { default: MockMonacoEditor, Editor: MockMonacoEditor };
});
import {
  ACME_ONBOARDING_FACTORY,
  ACME_ONBOARDING_FACTORY_ROUTE_SEGMENT,
  DRAFT_WORK_ORDER,
  GITHUB_ISSUES_INTAKE,
  GITHUB_ISSUES_INTAKE_ID,
  PRIMARY_FACTORY_ROUTE_SEGMENT,
  REFUND_FACTORY,
} from "../__fixtures__/factoryPageResponses";
import { LinesBoardSpecHarness } from "./linesPageSpecRender";
import { REVIEW_CANDIDATE_WORK_ORDERS } from "./onboarding/first-run/reviewCandidates";

function renderLinesBoard(
  path = `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`,
  openCreateWorkOrder = vi.fn(),
  factory: FactoriesFactory = REFUND_FACTORY,
) {
  return render(<LinesBoardSpecHarness path={path} openCreateWorkOrder={openCreateWorkOrder} factory={factory} />);
}

const idleBoardPage = () => ({ hasNextPage: false, isFetchingNextPage: false, fetchNextPage: vi.fn() });
const useFactoryWorkOrders = vi.fn(() => ({ data: [] as FactoriesWorkOrder[] }));
const useFactoryBoardWorkOrders = vi.fn(() => ({
  workOrders: useFactoryWorkOrders().data ?? [],
  isLoading: false,
  backlog: idleBoardPage(),
  open: idleBoardPage(),
  done: idleBoardPage(),
}));
const useFactoryAutomations = vi.fn(() => ({ data: [] as FactoryAutomation[] }));
const useFactoryIntakes = vi.fn(() => ({ data: [] as FactoriesFactoryIntake[] }));
const searchFactoryIntakeItems = vi.fn(() => ({
  data: [] as { id: string; key: string; title: string; body: string; url: string }[],
  isLoading: false,
  isError: false,
}));
const importFactoryIntakeItem = vi.fn();
const enabledExperimentalFeatures = new Set<string>();
let codexConnection: FactoriesFactoryCodexConnection;

function renderSubscriptionBoard(subscriptionProvider = "codex") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const openCreateWorkOrder = vi.fn();
  render(
    <QueryClientProvider client={client}>
      <SubscriptionActionProvider>
        <LinesBoardSpecHarness
          openCreateWorkOrder={openCreateWorkOrder}
          factory={{
            ...REFUND_FACTORY,
            onboarding: { ...REFUND_FACTORY.onboarding, codexSubscription: true, subscriptionProvider },
          }}
        />
      </SubscriptionActionProvider>
    </QueryClientProvider>,
  );
  return { client, openCreateWorkOrder };
}

vi.mock("./planningSessionClient", () => ({
  findPlanningSessionByWorkOrder: vi.fn(async () => null),
  sendPlanningSessionMessage: vi.fn(),
  answerPlanningSessionSurvey: vi.fn(),
}));

vi.mock("@/hooks/useExperimentalFeature", () => ({
  useExperimentalFeature: () => ({
    has: (featureId: string) => enabledExperimentalFeatures.has(featureId),
    organizationReady: true,
    enabledExperimentalFeatures: [...enabledExperimentalFeatures],
    isLoading: false,
  }),
}));

const REFUND_INTAKE_SEARCH = {
  data: [
    {
      id: "12",
      key: "#12",
      title: "Handle duplicate refunds",
      body: "Retrying a refund posts twice.",
      url: "https://github.com/acme/payments/issues/12",
    },
  ],
  isLoading: false,
  isError: false,
};

async function importRefundIssue(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByTestId("lines-backlog-create"));
  await user.click(screen.getByTestId("lines-backlog-create-item-12"));
}

vi.mock("@/hooks/useFactoryData", () => ({
  useFactory: () => ({
    data: { id: "factory-1", planning: { enabled: true, clarity: true, confidence: true } },
    isPending: false,
    isError: false,
    refetch: vi.fn(),
  }),
  useFactoryWorkOrders: () => useFactoryWorkOrders(),
  useFactoryBoardWorkOrders: () => useFactoryBoardWorkOrders(),
  useFactoryAutomations: () => useFactoryAutomations(),
  useCreateFactoryLine: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useUpdateFactoryLine: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useWorkOrder: () => ({ data: undefined }),
  useWorkOrderEvents: () => ({ data: { pages: [] } }),
  useWorkOrderArtifacts: () => ({ data: [] }),
  useCreateFactoryAutomation: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useDeleteFactoryAutomation: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useCloseWorkOrder: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useDispatchWorkOrder: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useUpdateWorkOrder: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useUpdateWorkOrderAssignees: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useUpdateWorkOrderStatus: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useSendWorkOrderToBacklog: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useFactoryWorkOrdersPage: () => ({
    orders: [],
    isLoading: false,
    isPlaceholderData: false,
    hasNextPage: false,
    fetchNextPage: vi.fn(),
    isFetchingNextPage: false,
  }),
  useCreateWorkOrder: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

vi.mock("@/hooks/useFactoryIntakeData", () => ({
  useFactoryIntakes: () => useFactoryIntakes(),
  useFactoryIntakeRuns: () => ({ data: [], isLoading: false, isError: false, refetch: vi.fn() }),
  useCreateFactoryIntake: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useUpdateFactoryIntake: () => ({ mutateAsync: vi.fn(), isPending: false, error: null }),
  useDeleteFactoryIntake: () => ({ mutateAsync: vi.fn(), isPending: false, error: null }),
  useSearchFactoryIntakeItems: () => searchFactoryIntakeItems(),
  useImportFactoryIntakeItem: () => ({ mutateAsync: importFactoryIntakeItem, isPending: false }),
  useRefreshBacklog: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

vi.mock("@/hooks/useWorkOrderCardActions", () => ({
  useWorkOrderCardActions: () => ({
    dispatchingOrderIds: new Set<string>(),
    isAssigneesSaving: false,
    onDispatch: vi.fn(),
    onAssigneesSave: vi.fn(),
  }),
}));

vi.mock("@/pages/home/useInstallFactory", () => ({
  useInstallFactory: () => ({ installFactory: vi.fn(), isInstalling: false }),
}));

vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({ canAct: () => true, currentUserId: "storybook-user", isLoading: false }),
}));

vi.mock("@/hooks/usePageTitle", () => ({
  usePageTitle: () => undefined,
}));

vi.mock("@/hooks/useMe", () => ({
  useMe: () => ({ data: { id: "storybook-user" } }),
}));

vi.mock("@/hooks/useFactoryPRFeedbackData", () => ({
  useFactoryPRFeedbackHandlers: () => ({ data: [] }),
  useCreateFactoryPRFeedbackHandler: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

vi.mock("@/hooks/useCanvasData", () => {
  const actual = unmockedSrc<typeof canvasData>("hooks/useCanvasData");
  return {
    ...actual,
    useCanvas: () => ({ data: { spec: { nodes: [] } }, isPending: false, isError: false }),
    useUpdateCanvasVersion: () => ({ mutateAsync: vi.fn(), isPending: false }),
    useCommitCanvasStaging: () => ({ mutateAsync: vi.fn(), isPending: false }),
  };
});

describe("LinesPage backlog create", () => {
  beforeEach(() => {
    window.localStorage.clear();
    useFactoryWorkOrders.mockReturnValue({ data: [] });
    useFactoryAutomations.mockReturnValue({ data: [] });
    useFactoryIntakes.mockReturnValue({ data: [] });
    searchFactoryIntakeItems.mockReturnValue({ data: [], isLoading: false, isError: false });
    importFactoryIntakeItem.mockReset();
    enabledExperimentalFeatures.clear();
    codexConnection = { status: "disconnected", eligible: true };
    vi.mocked(meDescribeCodexConnection)
      .mockReset()
      .mockImplementation(async () => ({ data: { connection: codexConnection } }) as never);
    vi.mocked(factoriesListFactoryOwnerEligibility)
      .mockReset()
      .mockResolvedValue({
        data: {
          subscription: true,
          members: [{ userId: "storybook-user", eligible: false }],
        },
      } as never);
    vi.mocked(showErrorToast).mockClear();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("keeps a create ghost card at the bottom of the backlog", async () => {
    Element.prototype.scrollIntoView = vi.fn();
    useFactoryWorkOrders.mockReturnValue({ data: REVIEW_CANDIDATE_WORK_ORDERS });
    useFactoryIntakes.mockReturnValue({ data: [GITHUB_ISSUES_INTAKE] });
    const user = userEvent.setup();
    renderLinesBoard();

    const list = screen.getByTestId("lines-backlog-column-scroll");
    const items = within(list).getAllByRole("listitem");
    expect(items.at(-1)).toHaveAttribute("data-testid", "lines-backlog-create-ghost-item");
    expect(within(items.at(-1)!).getByRole("button", { name: "Create task" })).toBeInTheDocument();
    expect(screen.queryByText("No tasks in the backlog.")).not.toBeInTheDocument();

    await user.click(screen.getByTestId("lines-backlog-create-ghost"));
    expect(screen.getByTestId("lines-backlog-create-menu")).toBeInTheDocument();
  });

  it("shows the create ghost card when the backlog is empty", () => {
    renderLinesBoard();

    expect(screen.getByTestId("lines-backlog-create-ghost")).toBeInTheDocument();
    expect(screen.queryByText("No tasks in the backlog.")).not.toBeInTheDocument();
  });

  it("hides the create ghost card when the backlog is at capacity", async () => {
    useFactoryWorkOrders.mockReturnValue({ data: REVIEW_CANDIDATE_WORK_ORDERS });
    const user = userEvent.setup();
    renderLinesBoard();

    expect(screen.getByTestId("lines-backlog-create-ghost")).toBeInTheDocument();

    await user.click(screen.getByTestId("lines-backlog-menu"));
    await user.click(screen.getByTestId("lines-backlog-menu-edit"));
    await user.type(screen.getByLabelText("Size"), "1");
    await user.click(screen.getByTestId("lines-backlog-settings-save"));

    expect(screen.queryByTestId("lines-backlog-create-ghost")).not.toBeInTheDocument();
    expect(screen.getByTestId("lines-backlog-create")).toBeDisabled();
  });

  it("creates tasks from the backlog header plus", async () => {
    Element.prototype.scrollIntoView = vi.fn();
    const openCreateWorkOrder = vi.fn();
    const user = userEvent.setup();
    renderLinesBoard(`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`, openCreateWorkOrder);

    const backlog = screen.getByTestId("lines-backlog-column");
    expect(within(backlog).queryByRole("button", { name: "Add task" })).not.toBeInTheDocument();

    await user.click(within(backlog).getByTestId("lines-backlog-create"));
    expect(screen.getByTestId("lines-backlog-create-menu")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Create task manually" }));
    expect(openCreateWorkOrder).toHaveBeenCalledTimes(1);
  });

  it.each(["lines-backlog-create", "lines-backlog-create-ghost"])(
    "requests a connection before opening %s and resumes after sign-in",
    async (trigger) => {
      Element.prototype.scrollIntoView = vi.fn();
      const { client, openCreateWorkOrder } = renderSubscriptionBoard();
      const user = userEvent.setup();

      await user.click(screen.getByTestId(trigger));
      await screen.findByRole("heading", { name: "Connect Codex to continue" });
      expect(screen.queryByTestId("lines-backlog-create-menu")).not.toBeInTheDocument();
      expect(openCreateWorkOrder).not.toHaveBeenCalled();

      await user.click(screen.getByRole("button", { name: "Cancel" }));
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      expect(screen.queryByTestId("lines-backlog-create-menu")).not.toBeInTheDocument();

      await user.click(screen.getByTestId(trigger));
      await user.click(await screen.findByRole("button", { name: "Connect Codex" }));
      codexConnection = { status: "ready", eligible: true, availableModels: ["gpt-5.4"] };
      await act(async () => {
        client.setQueryData(factoryCodexConnectionKey("org-1", REFUND_FACTORY.id!, "storybook-user"), codexConnection);
      });

      expect(await screen.findByTestId("lines-backlog-create-menu")).toBeInTheDocument();
      expect(screen.queryByRole("heading", { name: "Connect Codex" })).not.toBeInTheDocument();
      await user.click(screen.getByRole("button", { name: "Create task manually" }));
      expect(openCreateWorkOrder).toHaveBeenCalledTimes(1);
      expect(importFactoryIntakeItem).not.toHaveBeenCalled();
    },
  );

  it("offers Claude sign-in when a new task requires a Claude owner", async () => {
    enabledExperimentalFeatures.add("claude_code_byos");
    renderSubscriptionBoard("claude");
    await userEvent.setup().click(screen.getByTestId("lines-backlog-create"));
    expect(await screen.findByRole("button", { name: "Connect Claude" })).toBeInTheDocument();
  });

  it("opens the menu directly when the current member has a subscription connected", async () => {
    Element.prototype.scrollIntoView = vi.fn();
    vi.mocked(factoriesListFactoryOwnerEligibility).mockResolvedValue({
      data: { subscription: true, members: [{ userId: "storybook-user", eligible: true }] },
    } as never);
    renderSubscriptionBoard();

    await userEvent.setup().click(screen.getByTestId("lines-backlog-create"));

    expect(await screen.findByTestId("lines-backlog-create-menu")).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Connect Codex to continue" })).not.toBeInTheDocument();
  });

  it("keeps creation closed when the connection check fails", async () => {
    vi.mocked(factoriesListFactoryOwnerEligibility).mockRejectedValue(new Error("Connection unavailable"));
    renderSubscriptionBoard();

    await userEvent.setup().click(screen.getByTestId("lines-backlog-create"));

    await waitFor(() => expect(showErrorToast).toHaveBeenCalled());
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.queryByTestId("lines-backlog-create-menu")).not.toBeInTheDocument();
  });

  it("does not refine a backlog draft from the task popup", async () => {
    useFactoryWorkOrders.mockReturnValue({ data: [DRAFT_WORK_ORDER] });
    const user = userEvent.setup();
    renderLinesBoard(`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`, vi.fn(), {
      ...REFUND_FACTORY,
      onboarding: { ...REFUND_FACTORY.onboarding, appRepository: "acme/payments" },
    });

    await user.click(screen.getByRole("button", { name: "Open Draft: rework refund telemetry" }));

    const dialog = await screen.findByTestId("work-order-split-run");
    expect(within(dialog).queryByRole("button", { name: "Refine" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("create-with-agent-dialog")).not.toBeInTheDocument();
  });

  it("imports an intake item and opens the task popup", async () => {
    Element.prototype.scrollIntoView = vi.fn();
    useFactoryIntakes.mockReturnValue({ data: [GITHUB_ISSUES_INTAKE] });
    searchFactoryIntakeItems.mockReturnValue(REFUND_INTAKE_SEARCH);
    importFactoryIntakeItem.mockResolvedValue({
      id: "wo-imported-12",
      title: "Handle duplicate refunds",
      state: "STATE_DRAFT",
    });
    const user = userEvent.setup();
    renderLinesBoard();

    await importRefundIssue(user);

    expect(importFactoryIntakeItem).toHaveBeenCalledWith({
      intakeId: GITHUB_ISSUES_INTAKE_ID,
      itemId: "12",
    });
    await waitFor(() => {
      expect(screen.getByTestId("work-order-split-run")).toBeInTheDocument();
    });
    expect(screen.getByTestId("split-run-work-order-tab")).toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: "Automations" })).not.toBeInTheDocument();
  });

  it("opens the popup from a just-imported order that already has a number", async () => {
    Element.prototype.scrollIntoView = vi.fn();
    useFactoryIntakes.mockReturnValue({ data: [GITHUB_ISSUES_INTAKE] });
    searchFactoryIntakeItems.mockReturnValue(REFUND_INTAKE_SEARCH);
    importFactoryIntakeItem.mockResolvedValue({
      id: "wo-imported-12",
      number: "12",
      title: "Handle duplicate refunds",
      state: "STATE_DRAFT",
    });
    const user = userEvent.setup();
    renderLinesBoard();

    await importRefundIssue(user);

    await waitFor(() => {
      expect(screen.getByTestId("work-order-split-run")).toBeInTheDocument();
    });
  });

  it("shows a backlog onboarding card on Acme when the backlog is empty", () => {
    renderLinesBoard(`/org-1/workspaces/${ACME_ONBOARDING_FACTORY_ROUTE_SEGMENT}`, vi.fn(), ACME_ONBOARDING_FACTORY);

    expect(screen.getByTestId("backlog-onboarding-card")).toBeInTheDocument();
    expect(screen.queryByTestId("lines-backlog-create-ghost")).not.toBeInTheDocument();
    expect(screen.queryByText("No tasks in the backlog.")).not.toBeInTheDocument();
  });

  it.each([
    ["done", true, false],
    ["open", true, false],
    ["open", false, false],
    ["open", false, true],
  ] as const)(
    "paginates an empty %s lane with cursor recovery=%s and active refresh=%s",
    async (column, canRetryFromStart, isFetching) => {
      const retry = { ...idleBoardPage(), canRetryFromStart, hasNextPage: !canRetryFromStart, isFetching };
      useFactoryBoardWorkOrders.mockReturnValue({
        workOrders: [],
        isLoading: false,
        backlog: idleBoardPage(),
        open: column === "open" ? retry : idleBoardPage(),
        done: column === "done" ? retry : idleBoardPage(),
      });
      renderLinesBoard(undefined, vi.fn(), {
        ...REFUND_FACTORY,
        lines: [
          {
            ...REFUND_FACTORY.lines![0],
            steps: [],
            stages: [
              { id: "backlog", key: "backlog", name: "Backlog", kind: "STAGE_KIND_BACKLOG" },
              { id: "docs", key: "custom-docs", name: "Update docs", kind: "STAGE_KIND_PHASE" },
              { id: "done", key: "done", name: "Done", kind: "STAGE_KIND_DONE" },
            ],
          },
        ],
      });

      const lane = within(
        screen.getByTestId(column === "done" ? "lines-done-column" : "lines-custom-stage-custom-docs"),
      );
      if (column === "done") fireEvent.scroll(lane.getByTestId("lines-done-column-scroll"));
      expect(retry.fetchNextPage).not.toHaveBeenCalled();
      if (isFetching) {
        expect(lane.queryByRole("button", { name: "Load more tasks" })).not.toBeInTheDocument();
        return;
      }
      await userEvent.click(lane.getByRole("button", { name: "Load more tasks" }));
      expect(retry.fetchNextPage).toHaveBeenCalledTimes(1);
    },
  );
});
