import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, mock } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, useLocation } from "react-router";
import { client as apiClient } from "@/api-client/client.gen";
import { factoryStageRunsKey } from "@/hooks/useFactoryStageRuns";
import { columnAutomationRowsSubheader } from "../columnAutomationRowsSubheader";
import { StageRunSections } from "./StageRunSections";
import { StageRunDialogs } from "./StageRunDialogs";
import { StageRunResults } from "./StageRunSummary";
import { StageRunsProvider } from "./StageRunsProvider";
import { StageRunsContext, type StageRunsContextValue } from "./stageRunsContext";

function LocationProbe() {
  return <output data-testid="location">{useLocation().search}</output>;
}

function context(): StageRunsContextValue {
  return {
    organizationId: "org",
    factoryId: "factory",
    factoryKey: "workspace",
    stages: [{ key: "backlog", name: "Backlog" }],
    summaries: [],
    loading: false,
    error: false,
    retry: mock(),
    now: Date.now(),
    activeOpen: {},
    setActiveOpen: mock(),
    openHistory: mock(),
    openRun: mock(),
    openTask: mock(),
    newTasks: {},
  };
}

describe("stage execution navigation", () => {
  it.each([
    ["stageRunExact", "Child automation", true],
    ["stageRunExact", "Child automation", false],
    ["stageRun", "Parent automation", true],
  ])("opens the %s link for %s (live automation: %s)", async (param, automationName, live) => {
    const config = apiClient.getConfig();
    apiClient.setConfig({
      baseUrl: "http://localhost",
      fetch: async (request) => {
        const url = new URL(request instanceof Request ? request.url : request);
        if (url.pathname === "/api/v1/canvases/automation") {
          if (!live) return Response.json({ message: "Not found" }, { status: 404 });
          return Response.json({ canvas: { metadata: { id: "automation", factoryId: "factory" } } });
        }
        const exact = url.searchParams.get("exactRun") === "true";
        return Response.json({
          run: {
            automationName: exact ? "Child automation" : "Parent automation",
            run: { id: "child", canvasId: "automation", state: "STATE_FINISHED" },
          },
        });
      },
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    try {
      render(
        <QueryClientProvider client={client}>
          <MemoryRouter initialEntries={[`/?${param}=child`]}>
            <StageRunsContext.Provider value={context()}>
              <StageRunDialogs />
            </StageRunsContext.Provider>
          </MemoryRouter>
        </QueryClientProvider>,
      );
      expect(await screen.findByRole("heading", { name: automationName })).toBeVisible();
      if (live) {
        expect(await screen.findByRole("link", { name: "View logs and outputs" })).toBeVisible();
      } else {
        expect(await screen.findByText("Logs and outputs are unavailable.")).toBeVisible();
        expect(screen.queryByRole("link", { name: "View logs and outputs" })).not.toBeInTheDocument();
      }
    } finally {
      apiClient.setConfig(config);
      client.clear();
    }
  });

  it("keeps run, created-task, and full-history actions separate", () => {
    const board = context();
    const task = { id: "task", title: "Fix imports", number: "42" };
    board.summaries = [
      {
        stageKey: "backlog",
        activeCount: 5,
        runs: [
          {
            run: { id: "run", createdAt: new Date().toISOString() },
            automationName: "ESLint",
            status: "running",
            createdTasks: [task],
          },
        ],
      },
    ];
    const view = render(
      <StageRunsContext.Provider value={board}>
        <StageRunSections title="Backlog" stageKey="backlog" count={1}>
          {null}
        </StageRunSections>
      </StageRunsContext.Provider>,
    );
    fireEvent.click(screen.getByRole("button", { name: /^Open ESLint run/ }));
    expect(board.openRun).toHaveBeenCalledWith("run");
    fireEvent.click(screen.getByRole("button", { name: "Open task · Fix imports" }));
    expect(board.openTask).toHaveBeenCalledWith(task);
    expect(board.openRun).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole("button", { name: "View all 5 runs →" }));
    expect(board.openHistory).toHaveBeenCalledWith("backlog", true);

    view.rerender(
      <StageRunsContext.Provider value={{ ...board, activeOpen: { backlog: false } }}>
        <StageRunSections title="Backlog" stageKey="backlog" count={1}>
          {null}
        </StageRunSections>
      </StageRunsContext.Provider>,
    );
    expect(screen.getByRole("button", { name: "Active runs 5" })).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByRole("button", { name: /^Open ESLint run/ })).not.toBeInTheDocument();
  });

  it("retains every created task when the execution subsequently fails", () => {
    const board = context();
    render(
      <StageRunResults
        context={board}
        run={{
          status: "failed",
          run: { state: "STATE_FINISHED", errors: ["Checkout timed out"] },
          createdTasks: [
            { id: "one", title: "First task" },
            { id: "two", title: "Second task" },
          ],
        }}
      />,
    );
    expect(screen.getByRole("alert")).toHaveTextContent("Checkout timed out");
    const links = screen.getAllByRole("button", { name: "Open task →" });
    expect(links).toHaveLength(2);
    fireEvent.click(links[1]);
    expect(board.openTask).toHaveBeenCalledWith(expect.objectContaining({ id: "two" }));
  });

  it("does not present an unknown terminal outcome as no task created", () => {
    render(
      <StageRunResults
        context={context()}
        run={{ status: "completed", taskOutcome: "unknown", run: { state: "STATE_FINISHED" } }}
      />,
    );
    expect(screen.queryByText("No task created")).not.toBeInTheDocument();
    expect(screen.getByText("Task outcome unavailable")).toBeVisible();
  });

  it("keeps an empty stage's automations open without offering collapse", () => {
    render(
      <StageRunsContext.Provider value={context()}>
        {columnAutomationRowsSubheader({
          title: "Backlog",
          stageKey: "backlog",
          automations: [],
          rowCount: 1,
          disclosure: { open: false, setOpen: mock(), contentId: "automations" },
          testId: "rows",
        })}
      </StageRunsContext.Provider>,
    );
    const toggle = screen.getByRole("button", { name: "Collapse automations for Backlog" });
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(toggle).toBeDisabled();
  });

  it("shows active runs and opens stage history by default", () => {
    const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    client.setQueryData([...factoryStageRunsKey("org", "factory"), "summary", undefined], {
      stages: [{ stageKey: "backlog", activeCount: 1, runs: [{ run: { id: "run" }, automationName: "ESLint" }] }],
    });
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <StageRunsProvider
            organizationId="org"
            factoryId="factory"
            factoryKey="workspace"
            stages={[]}
            onOpenWorkOrder={mock()}
          >
            <StageRunSections title="Backlog" stageKey="backlog" count={1}>
              <p>Automation rows</p>
            </StageRunSections>
          </StageRunsProvider>
          <LocationProbe />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    expect(screen.getByText("Automation rows")).toBeVisible();
    expect(screen.getByRole("button", { name: /^Open ESLint run/ })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "Backlog run history" }));
    expect(new URLSearchParams(screen.getByTestId("location").textContent ?? "").get("stageHistory")).toBe("backlog");
  });
});
