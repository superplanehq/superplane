import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";

import { ThemeProvider } from "@/contexts/ThemeProvider";
import { PermissionsContext } from "@/contexts/permissionsContextState";
import { usePermissions } from "@/contexts/usePermissions";
import type * as ApiClient from "@/api-client";
import type { FactoriesFactoryStageRun } from "@/api-client";
import type * as FactoryData from "@/hooks/useFactoryData";
import { useDispatchWorkOrder } from "@/hooks/useFactoryData";
import { unmockedSrc } from "@/test/unmockedModule";
import { TooltipProvider } from "@/ui/tooltip";
import { canvasKeys } from "@/hooks/useCanvasData";

import { APPROVAL_WORK_ORDER, DRAFT_WORK_ORDER, REFUND_FACTORY_LINES } from "../../__fixtures__/factoryPageResponses";
import { INTENT_DOCUMENT_TITLE } from "../../lib/intentDocument";
import { WorkOrderSplitRunPopup, type WorkOrderSplitRunPopupProps } from "./WorkOrderSplitRunPopup";
import { splitRunFixtureForWorkOrder } from "./splitRunMocks";
import { WORK_ORDER_FULL_PAGE_STORAGE_KEY } from "./workOrderFullPagePreference";

const lookupState = vi.hoisted(() => ({
  factoryPending: false,
  factoryHasData: true,
  factoryError: null as Error | null,
  planning: { enabled: true, clarity: true, confidence: true },
  sessionLoading: false,
  queryError: null as Error | null,
  artifactsLoading: false,
  artifactsError: null as Error | null,
  ready: false,
  codexSubscription: false,
  supportsFastMode: false,
  claudeThinkingLevels: undefined as string[] | undefined,
}));

vi.mock("@/hooks/useFactoryData", () => {
  const actual = unmockedSrc<typeof FactoryData>("hooks/useFactoryData");
  return {
    ...actual,
    useFactory: () => ({
      data: lookupState.factoryHasData
        ? {
            id: "factory-1",
            planning: lookupState.planning,
            lines: REFUND_FACTORY_LINES,
            onboarding: { codexSubscription: lookupState.codexSubscription },
          }
        : undefined,
      isPending: lookupState.factoryPending,
      isSuccess: !lookupState.factoryPending && !lookupState.factoryError,
      isError: lookupState.factoryError !== null,
      error: lookupState.factoryError,
    }),
  };
});

vi.mock("@monaco-editor/react", () => ({
  default: ({ value }: { value?: string }) => <pre data-testid="monaco-stub">{value}</pre>,
}));

vi.mock("@/hooks/useFactoryLineRunnerModels", () => ({
  useFactoryLineRunnerModels: () => ({
    data: {
      models: [
        { id: "openai/gpt-6.1-sol", supportsFastMode: lookupState.supportsFastMode },
        { id: "task-model", name: "Task model" },
        { id: "opus", name: "Claude Opus" },
        { id: "sonnet", name: "Claude Sonnet" },
      ],
      ...(lookupState.claudeThinkingLevels && {
        defaultThinking: { supportedEffortLevels: lookupState.claudeThinkingLevels },
        thinkingByModel: {
          opus: { supportedEffortLevels: ["high", "max"] },
          sonnet: { supportedEffortLevels: ["low", "medium", "high"] },
        },
      }),
    },
    isLoading: false,
  }),
}));

const listTaskRuns = vi.fn<() => Promise<{ data: { runs: FactoriesFactoryStageRun[] } }>>();
vi.mock("@/api-client", () => ({
  ...unmockedSrc<typeof ApiClient>("api-client"),
  factoriesListFactoryStageRuns: () => listTaskRuns(),
}));

vi.mock("./useAnalysisPlanningSession", () => ({
  useAnalysisPlanningSession: () => ({
    organizationId: "organization-1",
    factoryId: "factory-1",
    session: null,
    isLoading: lookupState.sessionLoading,
    queryError: lookupState.queryError,
    view: { machineStatus: "waiting", messages: [], executionId: "", canvasId: "" },
    composer: "",
    canSend: false,
    onComposerChange: () => undefined,
    onSend: async () => false,
    onSubmitSurvey: () => undefined,
  }),
}));

vi.mock("./useSplitRunPopupData", () => ({
  useSplitRunPopupData: () => ({
    artifacts: lookupState.ready
      ? [
          {
            id: "plan",
            type: "TYPE_MARKDOWN",
            data: { name: "plan.md", body: "# Plan\n\nImplement the change." },
          },
        ]
      : [],
    pullRequests: [],
    sourceDescription: "",
    useLive: true,
    artifactsLoading: lookupState.artifactsLoading,
    artifactsError: lookupState.artifactsError,
    pullRequestsLoading: false,
    pullRequestsError: null,
  }),
}));

function TaskReaderPermissions({ canReadCanvases, children }: { canReadCanvases: boolean; children: ReactNode }) {
  const permissions = usePermissions();
  const canAct = (resource: string, action: string) =>
    action === "read" &&
    (resource === "factories" || resource === "work_orders" || (canReadCanvases && resource === "canvases"));
  return (
    <PermissionsContext.Provider value={{ ...permissions, canAct, hasPermission: canAct }}>
      {children}
    </PermissionsContext.Provider>
  );
}

function DispatchPopup(props: WorkOrderSplitRunPopupProps) {
  const dispatch = useDispatchWorkOrder("organization-1", "factory-1");
  return (
    <WorkOrderSplitRunPopup
      {...props}
      onDispatch={async (model, thinkingLevel) => {
        await dispatch.mutateAsync({
          orderId: "work-order-1",
          lineName: props.fixture.lineName!,
          model,
          thinkingLevel,
        });
      }}
    />
  );
}

function renderPopup(
  onClose?: () => void,
  fixture = splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER),
  onDispatch?: (model?: string, thinking?: string) => Promise<void>,
  canReadCanvases = true,
) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const Popup = lookupState.claudeThinkingLevels ? DispatchPopup : WorkOrderSplitRunPopup;
  client.setQueryData(canvasKeys.detail("organization-1", "app-refund-implementer"), {
    spec: {
      nodes: [
        {
          id: "implementation-agent-no-issue",
          ...(lookupState.claudeThinkingLevels
            ? { component: "runnerClaudeCode", configuration: { model: "opus", thinkingLevel: "max" } }
            : { component: "runnerOpenRouter", configuration: { model: "openai/gpt-6.1-sol", thinkingLevel: "high" } }),
        },
      ],
    },
  });
  let open = true;
  const popup = () => (
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <ThemeProvider>
          <TooltipProvider>
            {open && (
              <TaskReaderPermissions canReadCanvases={canReadCanvases}>
                <Popup
                  organizationId="organization-1"
                  factoryId="factory-1"
                  orderId="work-order-1"
                  lineId={REFUND_FACTORY_LINES[0].id}
                  canDispatch
                  onDispatch={onDispatch}
                  fixture={fixture}
                  onClose={onClose}
                />
              </TaskReaderPermissions>
            )}
          </TooltipProvider>
        </ThemeProvider>
      </MemoryRouter>
    </QueryClientProvider>
  );
  const view = render(popup());
  return Object.assign(client, {
    refreshPopup: () => view.rerender(popup()),
    dismissPopup: () => {
      open = false;
      view.rerender(popup());
    },
  });
}

function recordDispatchRequests() {
  const requests: unknown[] = [];
  const fetch = globalThis.fetch.bind(globalThis);
  vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
    const request = input instanceof Request ? input : new Request(input, init);
    if (request.method === "PATCH" && new URL(request.url).pathname.endsWith("/orders/work-order-1/dispatch")) {
      requests.push(await request.json());
      return Response.json({ order: { id: "work-order-1" } });
    }
    return fetch(input, init);
  });
  return requests;
}

async function startTask(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByRole("button", { name: "Start" }));
  await user.click(screen.getByRole("button", { name: "Start anyway" }));
}

async function expectSelectedThinking(user: ReturnType<typeof userEvent.setup>, name: string) {
  await user.hover(screen.getByTestId("split-run-draft-thinking"));
  expect((await screen.findByRole("menuitem", { name })).querySelector("svg.lucide-check")).not.toBeNull();
}

describe("WorkOrderSplitRunPopup loading mode", () => {
  const refineWidth = "has-[[data-refine-chat-solo]]:w-[min(48rem,calc(100vw-5rem))]";
  const consoleWidth = "w-[min(72rem,calc(100vw-5rem))]";
  const sourceWidth = "w-[min(70rem,calc(100vw-5rem))]";

  beforeEach(() => {
    listTaskRuns.mockReset();
    listTaskRuns.mockResolvedValue({ data: { runs: [] } });
    lookupState.factoryPending = false;
    lookupState.factoryHasData = true;
    lookupState.factoryError = null;
    lookupState.planning = { enabled: true, clarity: true, confidence: true };
    lookupState.sessionLoading = false;
    lookupState.queryError = null;
    lookupState.artifactsLoading = false;
    lookupState.artifactsError = null;
    lookupState.ready = false;
    lookupState.codexSubscription = false;
    lookupState.supportsFastMode = false;
    lookupState.claudeThinkingLevels = undefined;
    window.localStorage.removeItem(WORK_ORDER_FULL_PAGE_STORAGE_KEY);
  });
  afterEach(() => vi.unstubAllGlobals());

  it("shows a task automation run without an experimental feature setting", async () => {
    listTaskRuns.mockResolvedValueOnce({
      data: {
        runs: [
          {
            stageKey: "verify",
            automationName: "Preview deployment",
            workOrderId: "work-order-1",
            status: "completed",
            run: { id: "preview-run", createdAt: new Date().toISOString() },
          },
        ],
      },
    });
    renderPopup(undefined, splitRunFixtureForWorkOrder(APPROVAL_WORK_ORDER));

    expect(await screen.findByRole("button", { name: /Preview deployment/ })).toBeVisible();
  });

  it("opens tasks without requesting automation runs when canvas read access is missing", () => {
    listTaskRuns.mockRejectedValue(new Error("Forbidden"));
    renderPopup(undefined, splitRunFixtureForWorkOrder(APPROVAL_WORK_ORDER), undefined, false);

    expect(screen.getByRole("dialog")).toBeVisible();
    expect(listTaskRuns).not.toHaveBeenCalled();
    expect(screen.queryByRole("group", { name: "Automation runs" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
  });

  it.each([false, true])("keeps one connected dialog through delayed data (full screen: %s)", (fullPage) => {
    window.localStorage.setItem(WORK_ORDER_FULL_PAGE_STORAGE_KEY, fullPage ? "1" : "0");
    lookupState.sessionLoading = true;
    lookupState.artifactsLoading = true;
    const client = renderPopup();
    const dialog = screen.getByRole("dialog");
    const frameClass = dialog.className;
    expect(screen.getByRole("status")).toBeVisible();
    if (fullPage) expect(dialog).toHaveClass("h-full", "w-full");

    lookupState.sessionLoading = false;
    client.refreshPopup();
    expect(dialog.isConnected).toBe(true);
    lookupState.artifactsLoading = false;
    lookupState.ready = true;
    client.refreshPopup();

    expect(dialog.isConnected).toBe(true);
    expect(screen.getAllByRole("dialog")).toEqual([dialog]);
    expect(dialog.className).toBe(frameClass);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it.each(["close", "escape", "backdrop"])("stays closed after %s dismissal while data loads", (dismissal) => {
    lookupState.sessionLoading = true;
    const onClose = vi.fn(() => client.dismissPopup());
    const client = renderPopup(onClose);
    if (dismissal === "close") fireEvent.click(screen.getByRole("button", { name: "Close" }));
    if (dismissal === "escape") fireEvent.keyDown(document, { key: "Escape" });
    if (dismissal === "backdrop") fireEvent.click(screen.getByRole("dialog").parentElement!);
    expect(onClose).toHaveBeenCalledTimes(1);
    lookupState.sessionLoading = false;
    lookupState.ready = true;
    client.refreshPopup();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("starts an untouched task without overriding saved High thinking", async () => {
    const onDispatch = vi.fn(async () => {});
    lookupState.ready = true;
    renderPopup(undefined, splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER), onDispatch);
    expect(screen.getByTestId("split-run-draft-model")).toHaveAccessibleName(/openai\/gpt-6.1-sol.*High.*Default/);
    await userEvent.setup().click(screen.getByTestId("split-run-draft-model"));
    await userEvent.setup().keyboard("{Escape}");
    await userEvent.setup().click(screen.getByRole("button", { name: "Start" }));
    await userEvent.setup().click(screen.getByRole("button", { name: "Start anyway" }));
    expect(onDispatch).toHaveBeenCalledWith(undefined, undefined);
  });

  it.each([false, true])("keeps the right Claude effort after a model round trip (explicit High: %s)", async (high) => {
    lookupState.ready = true;
    lookupState.claudeThinkingLevels = ["high", "max"];
    const requests = recordDispatchRequests();
    const user = userEvent.setup();
    renderPopup();

    const trigger = screen.getByTestId("split-run-draft-model");
    await user.click(trigger);
    if (high) {
      await user.hover(screen.getByTestId("split-run-draft-thinking"));
      fireEvent.click(await screen.findByRole("menuitem", { name: "High" }));
    }
    await user.hover(screen.getByTestId("split-run-draft-model-list"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Claude Sonnet" }));
    await expectSelectedThinking(user, high ? "High" : "Default");
    await user.hover(screen.getByTestId("split-run-draft-model-list"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Default (Claude Opus)" }));
    await expectSelectedThinking(user, high ? "High" : "Default (Max)");
    await user.keyboard("{Escape}");

    await startTask(user);
    await waitFor(() =>
      expect(requests).toEqual([{ lineName: "plan-and-implement", ...(high && { thinkingLevel: "high" }) }]),
    );
  });

  it("sends model-default thinking from untouched Start when the inherited model rejects Max", async () => {
    lookupState.ready = true;
    lookupState.claudeThinkingLevels = ["low", "medium", "high"];
    const requests = recordDispatchRequests();
    const user = userEvent.setup();
    renderPopup();

    const trigger = screen.getByTestId("split-run-draft-model");
    await startTask(user);
    await waitFor(() => expect(requests).toEqual([{ lineName: "plan-and-implement", thinkingLevel: "default" }]));

    expect(trigger).toHaveAccessibleName(/Thinking: Default$/);
    await user.click(trigger);
    await expectSelectedThinking(user, "Default");
  });

  it.each(["model", "thinking"])(
    "dispatches only an explicit %s override while saved defaults refresh",
    async (field) => {
      lookupState.ready = true;
      const user = userEvent.setup();
      const onDispatch = vi.fn(async () => {});
      const client = renderPopup(undefined, splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER), onDispatch);
      const trigger = screen.getByTestId("split-run-draft-model");
      await user.click(trigger);
      await user.hover(
        screen.getByTestId(field === "model" ? "split-run-draft-model-list" : "split-run-draft-thinking"),
      );
      fireEvent.click(await screen.findByRole("menuitem", { name: field === "model" ? "Task model" : "High" }));
      await user.keyboard("{Escape}");
      client.setQueryData(canvasKeys.detail("organization-1", "app-refund-implementer"), {
        spec: {
          nodes: [{ component: "runnerOpenRouter", configuration: { model: "new-default", thinkingLevel: "low" } }],
        },
      });
      await waitFor(() =>
        expect(trigger).toHaveAccessibleName(
          field === "model" ? /Task model.*Low \(Default\)/ : /new-default.*Default.*High$/,
        ),
      );
      await user.click(screen.getByRole("button", { name: "Start" }));
      await user.click(screen.getByRole("button", { name: "Start anyway" }));
      expect(onDispatch).toHaveBeenLastCalledWith(
        field === "model" ? "task-model" : undefined,
        field === "thinking" ? "high" : undefined,
      );
      await user.click(trigger);
      await user.click(screen.getByRole("menuitem", { name: "Use defaults" }));
      await user.click(screen.getByRole("button", { name: "Start" }));
      await user.click(screen.getByRole("button", { name: "Start anyway" }));
      expect(onDispatch).toHaveBeenLastCalledWith(undefined, undefined);
    },
  );

  it("shows a dismissible loading popup while Planning settings load", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    lookupState.factoryPending = true;
    lookupState.factoryHasData = false;

    renderPopup(onClose);

    expect(screen.getByTestId("work-order-split-run-loading")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "RF-105 Draft: rework refund telemetry" })).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("Loading task");
    expect(screen.getByRole("dialog")).toBeVisible();

    await user.click(screen.getByRole("button", { name: "Close" }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("shows a loading popup while the refinement session loads", () => {
    lookupState.sessionLoading = true;

    renderPopup();

    expect(screen.getByTestId("work-order-split-run-loading")).toBeInTheDocument();
    expect(screen.getByRole("dialog")).toBeVisible();
  });

  it("shows a loading popup while draft artifacts load", () => {
    lookupState.artifactsLoading = true;

    renderPopup();

    expect(screen.getByTestId("work-order-split-run-loading")).toBeInTheDocument();
    expect(screen.getByRole("dialog")).toBeVisible();
  });

  it("keeps a started task on the analysis popup while artifacts load", () => {
    lookupState.artifactsLoading = true;
    const fixture = splitRunFixtureForWorkOrder(APPROVAL_WORK_ORDER);
    expect(fixture.footer.kind).not.toBe("draft");

    renderPopup(undefined, fixture);

    expect(screen.queryByTestId("work-order-split-run-loading")).not.toBeInTheDocument();
    expect(screen.getByTestId("work-order-split-run")).toBeInTheDocument();
    expect(screen.getByTestId("redesign-console-variant")).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: INTENT_DOCUMENT_TITLE })).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-intent-summary")).not.toBeInTheDocument();
  });

  it.each([
    ["draft", true, DRAFT_WORK_ORDER, [refineWidth, refineWidth], false],
    ["draft", false, DRAFT_WORK_ORDER, [refineWidth, sourceWidth], true],
    ["started task", true, APPROVAL_WORK_ORDER, [consoleWidth, consoleWidth], true],
    ["started task", false, APPROVAL_WORK_ORDER, [consoleWidth, consoleWidth], true],
  ] as const)(
    "uses the expected frame for a %s as the factory query settles (Planning enabled: %s)",
    (_task, planningEnabled, workOrder, [pendingWidth, settledWidth], showsConsole) => {
      // Supply Planning data while pending to verify that disabled Planning cannot select the source frame early.
      lookupState.factoryPending = true;
      lookupState.planning.enabled = planningEnabled;
      const client = renderPopup(undefined, splitRunFixtureForWorkOrder(workOrder));
      const dialog = screen.getByRole("dialog");
      const loading = screen.getByRole("status");
      expect(loading).toBeVisible();
      expect(loading.hasAttribute("data-refine-chat-solo")).toBe(pendingWidth === refineWidth);
      expect(dialog).toHaveClass(pendingWidth);

      lookupState.factoryPending = false;
      client.refreshPopup();

      expect(screen.getByRole("dialog")).toBe(dialog);
      expect(loading).not.toBeInTheDocument();
      expect(dialog).toHaveClass(settledWidth);
      expect(Boolean(screen.queryByTestId("redesign-console-variant"))).toBe(showsConsole);
    },
  );

  it.each([
    [false, refineWidth, false],
    [true, sourceWidth, true],
  ] as const)(
    "preserves the draft frame after a factory query error (cached Planning off: %s)",
    (cached, width, showsConsole) => {
      lookupState.factoryError = new Error("factory unavailable");
      lookupState.factoryHasData = cached;
      lookupState.planning.enabled = false;

      renderPopup();

      expect(screen.queryByTestId("work-order-split-run-loading")).not.toBeInTheDocument();
      expect(screen.getByRole("dialog")).toHaveClass(width);
      expect(Boolean(screen.queryByTestId("redesign-console-variant"))).toBe(showsConsole);
    },
  );

  it.each([true, false])("uses model support for Fast mode when Planning is off (%s)", async (supportsFastMode) => {
    lookupState.planning.enabled = false;
    lookupState.codexSubscription = true;
    lookupState.supportsFastMode = supportsFastMode;

    renderPopup(undefined, undefined, async () => {});

    const menu = screen.queryByRole("button", { name: "Fast mode" });
    if (!supportsFastMode) {
      expect(menu).not.toBeInTheDocument();
      return;
    }
    await userEvent.click(await screen.findByRole("button", { name: "Fast mode" }));
    expect(screen.getByRole("menuitemcheckbox", { name: /Fast mode/ })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Thinking" })).not.toBeInTheDocument();
  });

  it("keeps a draft on the analysis popup when artifact lookup fails", () => {
    lookupState.artifactsError = new Error("artifacts unavailable");

    renderPopup();

    expect(screen.queryByTestId("work-order-split-run-loading")).not.toBeInTheDocument();
    expect(screen.getByTestId("work-order-split-run")).toBeInTheDocument();
  });

  it("shows a recovery alert when the refinement session lookup fails", () => {
    lookupState.queryError = new Error("session unavailable");

    renderPopup();

    expect(screen.getByTestId("work-order-split-run")).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent(
      "The refinement session did not load. Refresh the page to try again.",
    );
  });
});
