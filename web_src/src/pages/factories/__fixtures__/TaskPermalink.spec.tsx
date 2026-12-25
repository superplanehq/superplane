import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "bun:test";
import { MemoryRouter, Outlet, Route, Routes, useLocation } from "react-router";

import { client } from "@/api-client/client.gen";
import { AccountProvider } from "@/contexts/AccountProvider";
import { PermissionsProvider } from "@/contexts/PermissionsProvider";
import { ThemeProvider } from "@/contexts/ThemeProvider";
import { factoryQueryKeys } from "@/hooks/useFactoryData";
import { setupApiInterceptor } from "@/lib/api-interceptor";
import { createOrgWorkspaceFixtureFetch } from "@/pages/__fixtures__/createOrgWorkspaceFixtureFetch";
import { buildStorybookMeUser } from "@/pages/home/__fixtures__/handlers";
import { defaultHomePageFixture } from "@/pages/home/__fixtures__/homePageResponses";
import { TooltipProvider } from "@/ui/tooltip";

import { FactoryWorkspaceLayoutSwitch } from "../mobile/MobileShellSwitch";
import { FactoryBoardIndex } from "../pages/FactoryBoardIndex";
import {
  defaultFactoriesFixture,
  FACTORIES_ORGANIZATION_ID,
  PRIMARY_FACTORY_ID,
  PRIMARY_FACTORY_ROUTE_SEGMENT,
  REFUND_LINE_HOTFIX_ID,
  REFUND_LINE_PLAN_ID,
} from "./factoryPageResponses";

const workspacePath = `/${FACTORIES_ORGANIZATION_ID}/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`;
const ordersPath = `/api/v1/factories/${PRIMARY_FACTORY_ID}/orders`;
const originalFetch = globalThis.fetch;
const originalConfig = client.getConfig();
const originalWidth = window.innerWidth;

afterEach(() => {
  globalThis.fetch = originalFetch;
  client.setConfig(originalConfig);
  Object.defineProperty(window, "innerWidth", { configurable: true, writable: true, value: originalWidth });
});

function LocationProbe() {
  const { pathname, search } = useLocation();
  return <output aria-label="Workspace destination">{pathname + search}</output>;
}

function renderTaskPermalink({
  width,
  hasLine = true,
  taskReference,
  describeTask,
  omitBoardTasks = false,
  canReadTasks = true,
  publicBoard = false,
  state,
  archived = false,
}: {
  width: number;
  hasLine?: boolean;
  taskReference: string;
  describeTask: (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>;
  omitBoardTasks?: boolean;
  canReadTasks?: boolean;
  publicBoard?: boolean;
  state?: unknown;
  archived?: boolean;
}) {
  Object.defineProperty(window, "innerWidth", { configurable: true, writable: true, value: width });
  const orderNumber = taskReference.split("?")[0];
  const fixtureFetch = createOrgWorkspaceFixtureFetch(originalFetch, {
    homeFixture: { ...defaultHomePageFixture, organizationId: FACTORIES_ORGANIZATION_ID },
    factoriesFixture: {
      ...defaultFactoriesFixture,
      factories: defaultFactoriesFixture.factories.map((factory) => ({
        ...factory,
        public: publicBoard,
        lines: hasLine ? factory.lines : [],
      })),
    },
  });
  globalThis.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, "http://localhost");
    if (!canReadTasks && url.pathname === "/api/v1/me") {
      const user = buildStorybookMeUser(FACTORIES_ORGANIZATION_ID);
      return Response.json({ user: { ...user, permissions: [{ resource: "factories", action: "read" }] } });
    }
    if (url.pathname === `${ordersPath}/${orderNumber}`) return describeTask(input, init);
    if (omitBoardTasks && url.pathname === ordersPath) return Response.json({ orders: [] });
    return fixtureFetch(input, init);
  };
  setupApiInterceptor();
  client.setConfig({ baseUrl: "http://localhost" });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: 1, retryDelay: 0 } } });
  if (archived) {
    queryClient.setQueryData(
      factoryQueryKeys.workOrderDetail(FACTORIES_ORGANIZATION_ID, PRIMARY_FACTORY_ID, orderNumber),
      null,
    );
  }

  render(
    <QueryClientProvider client={queryClient}>
      <ThemeProvider>
        <TooltipProvider>
          <MemoryRouter
            initialEntries={[
              {
                pathname: `${workspacePath}/task/${orderNumber}`,
                search: taskReference.slice(orderNumber.length),
                state,
              },
            ]}
          >
            <AccountProvider>
              <Routes>
                <Route
                  path=":organizationId"
                  element={
                    <PermissionsProvider>
                      <Outlet />
                    </PermissionsProvider>
                  }
                >
                  <Route path="workspaces/:factoryKey" element={<FactoryWorkspaceLayoutSwitch />}>
                    <Route index element={<LocationProbe />} />
                    <Route path="overview" element={<LocationProbe />} />
                    <Route path="lines/:lineId" element={<LocationProbe />} />
                    <Route path="task/:orderNumber" element={<FactoryBoardIndex taskDetail />} />
                  </Route>
                </Route>
              </Routes>
            </AccountProvider>
          </MemoryRouter>
        </TooltipProvider>
      </ThemeProvider>
    </QueryClientProvider>,
  );
  return fixtureFetch;
}

describe("task permalink recovery", () => {
  it.each([
    { surface: "desktop", width: 1200, hasLine: true, search: "", destination: workspacePath },
    {
      surface: "desktop with a selected line",
      width: 1200,
      hasLine: true,
      search: `?lineId=${REFUND_LINE_HOTFIX_ID}`,
      destination: `${workspacePath}?lineId=${REFUND_LINE_HOTFIX_ID}`,
    },
    {
      surface: "desktop without a line",
      width: 1200,
      hasLine: false,
      search: "",
      destination: `${workspacePath}/overview`,
    },
    { surface: "mobile", width: 390, hasLine: true, search: "", destination: workspacePath },
    {
      surface: "mobile with a selected line and saved column",
      width: 390,
      hasLine: true,
      search: `?lineId=${REFUND_LINE_HOTFIX_ID}`,
      state: { column: "verify" },
      destination: `${workspacePath}?lineId=${REFUND_LINE_HOTFIX_ID}&column=verify`,
    },
    {
      surface: "mobile with a line saved in navigation state",
      width: 390,
      hasLine: true,
      search: "",
      state: { lineId: REFUND_LINE_HOTFIX_ID, column: "verify" },
      destination: `${workspacePath}?lineId=${REFUND_LINE_HOTFIX_ID}&column=verify`,
    },
    {
      surface: "mobile without a line",
      width: 390,
      hasLine: false,
      search: "",
      destination: `${workspacePath}/overview`,
    },
  ])("recovers from a single HTTP 404 on $surface", async ({ width, hasLine, search, destination, state }) => {
    let respond!: (response: Response) => void;
    const response = new Promise<Response>((resolve) => {
      respond = resolve;
    });
    const describeTask = vi.fn(() => response);
    renderTaskPermalink({ width, hasLine, taskReference: `999${search}`, describeTask, state });

    await waitFor(() => expect(describeTask).toHaveBeenCalledTimes(1));
    expect(screen.queryByText("This task could not be opened.")).not.toBeInTheDocument();
    respond(Response.json({ message: "work order not found" }, { status: 404 }));

    expect(await screen.findByText("This task could not be opened.")).toBeVisible();
    expect(screen.queryByText("Loading task…")).not.toBeInTheDocument();
    const back = screen.getByRole(width < 768 ? "button" : "link", {
      name: hasLine ? "Back to board" : "Back to workspace",
    });
    await userEvent.setup().click(back);
    expect(screen.getByLabelText("Workspace destination").textContent).toBe(destination);
    expect(describeTask).toHaveBeenCalledTimes(1);
  });

  it.each([
    { surface: "desktop", width: 1200, publicBoard: false },
    { surface: "mobile", width: 390, publicBoard: false },
    { surface: "desktop", width: 1200, publicBoard: true },
    { surface: "mobile", width: 390, publicBoard: true },
  ])("links to an accessible page on $surface (public board: $publicBoard)", async ({ width, publicBoard }) => {
    renderTaskPermalink({
      width,
      publicBoard,
      canReadTasks: false,
      taskReference: `999?lineId=${REFUND_LINE_HOTFIX_ID}`,
      describeTask: async () => Response.json({ message: "work order not found" }, { status: 404 }),
    });

    expect(await screen.findByText("This task could not be opened.")).toBeVisible();
    await userEvent.setup().click(
      screen.getByRole(width < 768 ? "button" : "link", {
        name: publicBoard ? "Back to board" : "Back to workspace",
      }),
    );
    expect(screen.getByLabelText("Workspace destination").textContent).toBe(
      publicBoard ? `${workspacePath}/lines/${REFUND_LINE_HOTFIX_ID}` : `${workspacePath}/overview`,
    );
  });

  it.each([false, true])("recovers despite a stale task snapshot (cached archive: %s)", async (archived) => {
    const describeTask = vi.fn(async () => Response.json({ message: "work order not found" }, { status: 404 }));
    renderTaskPermalink({
      width: 1200,
      taskReference: "101",
      describeTask,
      omitBoardTasks: true,
      archived,
      state: {
        lineId: REFUND_LINE_PLAN_ID,
        peekOrder: { id: "stale-task", number: "101", title: "Stale task", state: "STATE_DRAFT" },
      },
    });

    expect(await screen.findByRole("link", { name: "Back to board" })).toBeVisible();
    expect(screen.queryByTestId("work-order-split-run")).not.toBeInTheDocument();
    expect(describeTask).toHaveBeenCalledTimes(archived ? 0 : 1);
  });

  it("keeps the archived task view supplied by PR import", async () => {
    renderTaskPermalink({
      width: 1200,
      taskReference: "101",
      describeTask: async () => Response.json({ message: "work order not found" }, { status: 404 }),
      omitBoardTasks: true,
      archived: true,
      state: {
        lineId: REFUND_LINE_PLAN_ID,
        peekOrder: {
          id: "archived-task",
          number: "101",
          title: "Imported task",
          state: "STATE_CLOSED",
          result: "RESULT_ARCHIVED",
        },
      },
    });

    const popup = await screen.findByTestId("work-order-split-run");
    expect(await within(popup).findByRole("heading", { name: /Imported task/ })).toBeVisible();
  });

  it("retries a transient describe failure and opens a task absent from the board results", async () => {
    const describeTask = vi.fn<typeof fetch>();
    const fixtureFetch = renderTaskPermalink({
      width: 1200,
      taskReference: `101?lineId=${REFUND_LINE_PLAN_ID}`,
      describeTask,
      omitBoardTasks: true,
    });
    describeTask.mockResolvedValueOnce(Response.json({ message: "Unavailable" }, { status: 503 }));
    describeTask.mockImplementation(fixtureFetch);

    expect(await screen.findByRole("heading", { name: "RF-101 Reconcile duplicate refunds in ledger" })).toBeVisible();
    expect(describeTask).toHaveBeenCalledTimes(2);
  });
});
