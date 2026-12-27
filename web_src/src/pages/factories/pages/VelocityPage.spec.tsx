import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "bun:test";

import type { FactoryVelocityParams } from "@/hooks/useFactoryVelocity";

import { REFUND_FACTORY } from "../__fixtures__/factoryPageResponses";
import { PEOPLE_FIRST_PAGE_SIZE, PEOPLE_LOAD_MORE_SIZE } from "../lib/velocityPeopleSort";
import { VELOCITY_TIME_COLORS } from "../lib/velocitySeriesColors";
import {
  FACTORY_WITH_SETUP_REPO,
  factoryVelocityHookResult,
  factoryWorkOrdersHookResult,
  manyPeople,
  metricCell,
  metricColorDot,
  populatedResponse,
  renderShell,
  resetState,
  startSync,
  syncFactoryVelocityHookResult,
  syncHookState,
  velocityHookCalls,
  velocityHookState,
  workOrdersHookState,
} from "./velocityPageTestSupport";

vi.mock("@/hooks/useFactoryVelocity", () => ({
  useFactoryVelocity: (_organizationId: string, _factoryId: string, params: FactoryVelocityParams) =>
    factoryVelocityHookResult(params),
  useSyncFactoryVelocity: () => syncFactoryVelocityHookResult(),
}));

vi.mock("@/hooks/useFactoryData", () => ({
  useFactoryWorkOrders: () => factoryWorkOrdersHookResult(),
}));

describe("VelocityPage shell", () => {
  it("filters enabled repositories and resets people pagination", async () => {
    resetState();
    velocityHookState.data = populatedResponse({ repositories: ["acme/api", "acme/web"] });
    velocityHookState.allPeople = manyPeople(12);
    renderShell(FACTORY_WITH_SETUP_REPO);
    expect(velocityHookCalls.at(-1)?.repository).toBeUndefined();
    await userEvent.click(screen.getByRole("button", { name: /show more/i }));
    await userEvent.click(screen.getByRole("combobox", { name: "Repository" }));
    await userEvent.click(screen.getByRole("option", { name: "acme/web" }));
    expect(velocityHookCalls.at(-1)).toMatchObject({ repository: "acme/web", peopleOffset: 0 });
    expect(screen.getByTestId("velocity-people")).not.toHaveTextContent("Contributor 12");
    await userEvent.click(screen.getByRole("combobox", { name: "Repository" }));
    await userEvent.click(screen.getByRole("option", { name: "All repositories" }));
    expect(velocityHookCalls.at(-1)?.repository).toBeUndefined();
    await userEvent.click(screen.getByRole("combobox", { name: "Repository" }));
    await userEvent.click(screen.getByRole("option", { name: "acme/web" }));
    velocityHookState.data = populatedResponse({ repositories: ["acme/api"] });
    await userEvent.click(screen.getByRole("tab", { name: "14d" }));
    expect(velocityHookCalls.at(-1)?.repository).toBeUndefined();
    expect(screen.getByRole("combobox", { name: "Repository" })).toHaveTextContent("All repositories");
  });

  it("requests all repositories by default", () => {
    resetState();
    renderShell(FACTORY_WITH_SETUP_REPO);
    expect(velocityHookCalls.at(-1)?.repository).toBeUndefined();
  });

  it("uses report repositories until an empty unfiltered response clears the selection", async () => {
    resetState();
    velocityHookState.data = populatedResponse({ repositories: ["acme/web"] });
    velocityHookState.repositoryChoicesQuery = {};
    const user = userEvent.setup();
    renderShell(FACTORY_WITH_SETUP_REPO);

    await user.click(screen.getByRole("combobox", { name: "Repository" }));
    await user.click(screen.getByRole("option", { name: "acme/web" }));
    expect(velocityHookCalls.at(-1)?.repository).toBe("acme/web");

    velocityHookState.repositoryChoicesQuery = { data: { repositories: [] } };
    await user.click(screen.getByRole("tab", { name: "14d" }));

    const picker = screen.getByRole("combobox", { name: "Repository" });
    expect(picker).toHaveTextContent("All repositories");
    expect(velocityHookCalls.at(-1)?.repository).toBeUndefined();
    await user.click(picker);
    expect(screen.getByRole("option", { name: "All repositories" })).toBeInTheDocument();
    expect(screen.queryByRole("option", { name: "acme/web" })).not.toBeInTheDocument();
  });

  it("sets the document title from the page and workspace name", () => {
    resetState();
    renderShell();

    expect(document.title).toBe(`Velocity · ${REFUND_FACTORY.name} · SuperPlane`);
  });

  it("offers 7d, 14d, and 30d, and loads 7 days when 7d is selected", async () => {
    resetState();
    velocityHookState.data = populatedResponse();
    const user = userEvent.setup();

    renderShell();

    expect(screen.getByRole("tab", { name: "7d" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "14d" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "30d" })).toHaveAttribute("aria-selected", "true");
    expect(velocityHookCalls.at(-1)).toMatchObject({ periodDays: 30 });

    await user.click(screen.getByRole("tab", { name: "7d" }));

    expect(screen.getByRole("tab", { name: "7d" })).toHaveAttribute("aria-selected", "true");
    expect(velocityHookCalls.at(-1)).toMatchObject({ periodDays: 7 });
  });

  it("shows the loading state while velocity is loading", () => {
    resetState();
    velocityHookState.isLoading = true;

    renderShell();

    expect(screen.getByTestId("velocity-loading-state")).toBeInTheDocument();
    expect(screen.queryByTestId("velocity-summary")).not.toBeInTheDocument();
  });

  it("shows an error state with retry when velocity fails to load", () => {
    resetState();
    velocityHookState.error = new Error("network");

    renderShell();

    expect(screen.getByTestId("velocity-error-state")).toBeInTheDocument();
    expect(screen.getByTestId("velocity-error-retry")).toBeInTheDocument();
    expect(screen.queryByTestId("velocity-summary")).not.toBeInTheDocument();
  });

  // Merge counts come from a background sync, so a user who just merged
  // something needs a way to ask for a fresh read.
  it("starts a sync when the workspace has a repository", async () => {
    resetState();
    velocityHookState.data = populatedResponse();

    renderShell(FACTORY_WITH_SETUP_REPO);
    await userEvent.click(screen.getByTestId("velocity-overflow-menu"));
    await userEvent.click(screen.getByRole("menuitem", { name: "Refresh data" }));

    expect(startSync).toHaveBeenCalledTimes(1);
  });

  // A sync rebuilds sixty days of history, which takes long enough that the
  // page has to say the work is running.
  it("shows progress while a sync runs, and keeps the report readable", () => {
    resetState();
    velocityHookState.data = populatedResponse();
    syncHookState.isPending = true;

    renderShell(FACTORY_WITH_SETUP_REPO);

    expect(screen.getByTestId("velocity-sync-progress")).toBeInTheDocument();
    expect(screen.getByTestId("velocity-summary")).toBeInTheDocument();
  });

  it("shows no progress bar when no sync is running", () => {
    resetState();
    velocityHookState.data = populatedResponse();

    renderShell(FACTORY_WITH_SETUP_REPO);

    expect(screen.queryByTestId("velocity-sync-progress")).not.toBeInTheDocument();
  });

  it("hides the overflow menu when there is no repository to read", () => {
    resetState();
    velocityHookState.data = populatedResponse();

    renderShell();

    expect(screen.queryByTestId("velocity-overflow-menu")).not.toBeInTheDocument();
  });

  it("keeps the report when a refetch fails and cached data remains", () => {
    resetState();
    velocityHookState.data = populatedResponse();
    velocityHookState.error = new Error("network");

    renderShell();

    expect(screen.getByTestId("velocity-summary")).toBeInTheDocument();
    expect(screen.queryByTestId("velocity-error-state")).not.toBeInTheDocument();
  });

  it("shows the zero state when the window holds no output", () => {
    resetState();
    velocityHookState.data = {
      yesterday: { superplaneMerged: 0, waste: 0 },
      totals: { superplaneMerged: 0, peopleMerged: 0, waste: 0, superplaneSharePct: 0, wastePct: 0 },
      points: [{ day: "1", superplaneMerged: 0, peopleMerged: 0, waste: 0 }],
      hasPeopleCohort: false,
    };

    renderShell();

    expect(screen.getByTestId("velocity-zero-state")).toBeInTheDocument();
    expect(screen.queryByTestId("velocity-summary")).not.toBeInTheDocument();
  });

  it("shows the workspace report description when no repository is selected", () => {
    resetState();
    velocityHookState.data = populatedResponse();

    renderShell(FACTORY_WITH_SETUP_REPO);

    expect(screen.getByTestId("workspace-page-header-subtitle")).toHaveTextContent("What this workspace ships");
  });

  it("leads with the tasks that closed and the share of them that wasted", () => {
    resetState();
    velocityHookState.data = populatedResponse();

    renderShell();

    const summary = screen.getByTestId("velocity-summary");
    expect(summary).toHaveTextContent("Tasks closed");
    expect(summary).toHaveTextContent("16");
    expect(summary).toHaveTextContent("Task waste");
    expect(summary).toHaveTextContent("25%");
    expect(summary).not.toHaveTextContent("4 tasks closed without a merge");
    expect(screen.getByRole("button", { name: "About Tasks closed" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "About Task waste" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "About Median cycle time" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "About Cost per task" })).toBeInTheDocument();
  });

  it("hides the metric explanations behind info tooltips", async () => {
    resetState();
    velocityHookState.data = populatedResponse();
    const user = userEvent.setup();

    renderShell();

    expect(screen.queryByRole("tooltip")).not.toBeInTheDocument();

    await user.hover(screen.getByRole("button", { name: "About Task waste" }));

    expect(await screen.findByRole("tooltip")).toHaveTextContent("4 tasks closed without a merge");
  });

  it("divides ledger spend by the tasks that closed", async () => {
    resetState();
    velocityHookState.data = populatedResponse();
    const user = userEvent.setup();

    renderShell();

    const summary = screen.getByTestId("velocity-summary");
    expect(summary).toHaveTextContent("Cost per task");
    // Ledger total of $42.00 over 16 closed tasks.
    expect(summary).toHaveTextContent("$2.63");

    await user.hover(screen.getByRole("button", { name: "About Cost per task" }));
    expect(await screen.findByRole("tooltip")).toHaveTextContent("Ledger spend per closed task");
  });

  it("compares against the previous window when it holds output", () => {
    resetState();
    velocityHookState.data = populatedResponse({
      hasPreviousWindow: true,
      previousTotals: {
        superplaneMerged: 6,
        peopleMerged: 6,
        waste: 6,
        superplaneSharePct: 50,
        wastePct: 50,
        costCents: "3000",
        tasksClosed: 12,
        tasksWaste: 6,
      },
    });

    renderShell();

    const summary = screen.getByTestId("velocity-summary");
    expect(summary).toHaveTextContent("Compared with the previous 30 days");
    // Waste fell from 50% to 25% of the tasks that closed.
    expect(summary).toHaveTextContent("25 pp");
  });

  it("drops the comparison for a workspace without an earlier period", () => {
    resetState();
    velocityHookState.data = populatedResponse({ hasPreviousWindow: false });

    renderShell();

    const summary = screen.getByTestId("velocity-summary");
    expect(summary).toHaveTextContent("There is no earlier period to compare with yet.");
    expect(summary).not.toHaveTextContent("No change");
  });

  it("lists people with their authored and SuperPlane merges", () => {
    resetState();
    velocityHookState.data = populatedResponse({
      people: [
        {
          id: "user-1",
          name: "Ada Lovelace",
          email: "ada@example.com",
          authoredMerged: 5,
          factoryMerged: 3,
          factoryWaste: 1,
          medianCycleHours: 12,
          costCents: "1500",
        },
      ],
    });

    renderShell();

    const people = screen.getByTestId("velocity-people");
    expect(people).toHaveTextContent("Ada Lovelace");
    expect(people).toHaveTextContent("1 person with activity in this period");
    expect(within(people).getByRole("button", { name: "Task waste" })).toHaveAttribute(
      "title",
      "SuperPlane tasks credited to this person that closed without a merge",
    );
    expect(people).toHaveTextContent("1 (25%)");
  });

  it("shows only the first page of people and the true total, with a Show more control", () => {
    resetState();
    velocityHookState.data = populatedResponse();
    velocityHookState.allPeople = manyPeople(12);

    renderShell();

    const people = screen.getByTestId("velocity-people");
    expect(people).toHaveTextContent("12 people with activity in this period");
    expect(within(people).getAllByRole("row")).toHaveLength(1 + PEOPLE_FIRST_PAGE_SIZE);
    expect(within(people).getByText("Contributor 01", { selector: "p" })).toBeInTheDocument();
    expect(within(people).queryByText("Contributor 06", { selector: "p" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /show more/i })).toBeInTheDocument();
  });

  it("keeps the report and the rows already shown while the next page loads", async () => {
    resetState();
    velocityHookState.data = populatedResponse();
    velocityHookState.allPeople = manyPeople(12);
    const user = userEvent.setup();

    renderShell();

    velocityHookState.holdsPreviousReport = true;
    velocityHookState.isFetching = true;
    await user.click(screen.getByRole("button", { name: /show more/i }));

    const people = screen.getByTestId("velocity-people");
    expect(screen.queryByTestId("velocity-loading-state")).not.toBeInTheDocument();
    expect(within(people).getAllByRole("row")).toHaveLength(1 + PEOPLE_FIRST_PAGE_SIZE);
  });

  it("loads more people, keeping ranks sequential, and hides the control once every row is shown", async () => {
    resetState();
    velocityHookState.data = populatedResponse();
    velocityHookState.allPeople = manyPeople(12);
    const user = userEvent.setup();

    renderShell();
    await user.click(screen.getByRole("button", { name: /show more/i }));

    const people = screen.getByTestId("velocity-people");
    expect(within(people).getByText("Contributor 12", { selector: "p" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /show more/i })).not.toBeInTheDocument();
    expect(velocityHookCalls.at(-1)).toMatchObject({
      peopleOffset: PEOPLE_FIRST_PAGE_SIZE,
      peoplePageSize: PEOPLE_LOAD_MORE_SIZE,
    });

    const ranks = within(people)
      .getAllByRole("row")
      .slice(1)
      .map((row) => within(row).getAllByRole("cell")[0]?.textContent);
    expect(ranks).toEqual(Array.from({ length: 12 }, (_, index) => String(index + 1)));
  });

  it("asks for 20 more people on each Show more click after the first page", async () => {
    resetState();
    velocityHookState.data = populatedResponse();
    velocityHookState.allPeople = manyPeople(50);
    const user = userEvent.setup();

    renderShell();
    await user.click(screen.getByRole("button", { name: /show more/i }));
    expect(velocityHookCalls.at(-1)).toMatchObject({
      peopleOffset: PEOPLE_FIRST_PAGE_SIZE,
      peoplePageSize: PEOPLE_LOAD_MORE_SIZE,
    });

    await user.click(screen.getByRole("button", { name: /show more/i }));
    expect(velocityHookCalls.at(-1)).toMatchObject({
      peopleOffset: PEOPLE_FIRST_PAGE_SIZE + PEOPLE_LOAD_MORE_SIZE,
      peoplePageSize: PEOPLE_LOAD_MORE_SIZE,
    });

    const people = screen.getByTestId("velocity-people");
    expect(within(people).getAllByRole("row")).toHaveLength(1 + PEOPLE_FIRST_PAGE_SIZE + PEOPLE_LOAD_MORE_SIZE * 2);
    expect(screen.getByRole("button", { name: /show more/i })).toBeInTheDocument();
  });

  it("sorts through the backend and resets paging to the first page", async () => {
    resetState();
    velocityHookState.data = populatedResponse();
    velocityHookState.allPeople = manyPeople(12);
    const user = userEvent.setup();

    renderShell();
    await user.click(screen.getByRole("button", { name: /show more/i }));
    expect(screen.getByTestId("velocity-people")).toHaveTextContent("Contributor 12");

    await user.click(screen.getByRole("button", { name: "Costs" }));

    expect(velocityHookCalls.at(-1)).toMatchObject({
      peopleSort: "costUsd",
      peopleSortDirection: "desc",
      peopleOffset: 0,
    });
    // Paging restarted, so the control is back and the second page is gone.
    expect(screen.getByRole("button", { name: /show more/i })).toBeInTheDocument();
    expect(screen.getByTestId("velocity-people")).not.toHaveTextContent("Contributor 12");

    await user.click(screen.getByRole("button", { name: "Costs" }));
    expect(velocityHookCalls.at(-1)).toMatchObject({ peopleSort: "costUsd", peopleSortDirection: "asc" });
  });

  it("hides Show more while a sort reset still holds the previous report", async () => {
    resetState();
    velocityHookState.data = populatedResponse();
    velocityHookState.allPeople = manyPeople(12);
    const user = userEvent.setup();

    renderShell();
    await user.click(screen.getByRole("button", { name: /show more/i }));
    expect(screen.getByTestId("velocity-people")).toHaveTextContent("Contributor 12");

    velocityHookState.holdsPreviousReport = true;
    velocityHookState.isFetching = true;
    await user.click(screen.getByRole("button", { name: "Costs" }));

    expect(screen.queryByRole("button", { name: /show more/i })).not.toBeInTheDocument();
    expect(velocityHookCalls.at(-1)).toMatchObject({ peopleOffset: 0, peopleSort: "costUsd" });
  });

  it("keeps the multi-repository report visible while a new People sort loads", async () => {
    resetState();
    velocityHookState.data = populatedResponse({ repositories: ["acme/api", "acme/web"] });
    velocityHookState.allPeople = manyPeople(12);
    renderShell(FACTORY_WITH_SETUP_REPO);
    velocityHookState.holdsPreviousReport = true;
    velocityHookState.isFetching = true;

    await userEvent.click(screen.getByRole("button", { name: "Costs" }));

    expect(velocityHookCalls.at(-1)).toMatchObject({ peopleOffset: 0, peopleSort: "costUsd" });
    expect(screen.getByTestId("velocity-summary")).toBeVisible();
    expect(screen.queryByTestId("velocity-loading-state")).not.toBeInTheDocument();
  });

  it("explains an empty Manual work column when GitHub is not connected", () => {
    resetState();
    velocityHookState.data = populatedResponse({
      hasPeopleCohort: false,
      people: [{ id: "user-1", name: "Ada Lovelace", factoryMerged: 3 }],
    });

    renderShell();

    expect(screen.getByTestId("velocity-people")).toHaveTextContent(
      "Connect GitHub in workspace setup to count the pull requests people created.",
    );
  });

  it("hides the intake split when no intake source produced a merge", () => {
    resetState();
    velocityHookState.data = populatedResponse({ intakeSources: [] });

    renderShell();

    expect(screen.queryByText("Intake source")).not.toBeInTheDocument();
    expect(screen.getByText("Who created")).toBeInTheDocument();
  });

  it("offers the intake split when the response names its sources", () => {
    resetState();
    velocityHookState.data = populatedResponse({
      intakeSources: [{ key: "github-issues", label: "GitHub issue", merged: 7 }],
    });

    renderShell();

    expect(screen.getByText("Intake source")).toBeInTheDocument();
  });

  it("explains when task time could not be loaded", () => {
    resetState();
    velocityHookState.data = populatedResponse();
    workOrdersHookState.error = new Error("network");

    renderShell();

    const taskTime = screen.getByTestId("velocity-task-time");
    expect(taskTime).toHaveTextContent("We could not load task time.");
  });

  it("shows cycle time, time running, and time in Waiting as equal metrics", () => {
    resetState();
    velocityHookState.data = populatedResponse();
    const now = Date.now();
    const hour = 60 * 60 * 1000;
    const iso = (hoursAgo: number) => new Date(now - hoursAgo * hour).toISOString();
    workOrdersHookState.data = [
      {
        id: "order-1",
        state: "STATE_CLOSED",
        createdAt: iso(16),
        updatedAt: iso(2),
        lineDispatches: [
          {
            id: "dispatch-1",
            stepExecutions: [
              {
                id: "first",
                state: "STATE_FINISHED",
                result: "RESULT_PASSED",
                createdAt: iso(16),
                finishedAt: iso(12),
              },
              { id: "second", state: "STATE_FINISHED", result: "RESULT_PASSED", createdAt: iso(8), finishedAt: iso(4) },
            ],
          },
        ],
      },
    ];

    renderShell();

    const taskTime = screen.getByTestId("velocity-task-time");
    const cycle = metricCell(taskTime, "Cycle time");
    const running = metricCell(taskTime, "Time running");
    const waiting = metricCell(taskTime, "Time in Waiting");

    expect(cycle.parentElement).toHaveClass("lg:grid-cols-3");
    expect(within(cycle).getByText("14h")).toHaveClass("text-[30px]");
    expect(within(running).getByText("8h")).toHaveClass("text-[30px]");
    expect(within(waiting).getByText("6h")).toHaveClass("text-[30px]");
    expect(cycle).toHaveTextContent("From 1 task closed in this period");
    expect(metricColorDot(cycle)).toBeNull();
    expect(metricColorDot(running)).toHaveStyle({ backgroundColor: VELOCITY_TIME_COLORS.running });
    expect(metricColorDot(waiting)).toHaveStyle({ backgroundColor: VELOCITY_TIME_COLORS.waiting });
  });

  it("reports tracked spend split between tokens and compute", async () => {
    resetState();
    velocityHookState.data = populatedResponse();

    renderShell();

    const cost = screen.getByTestId("velocity-cost");
    expect(cost).toHaveTextContent("Total cost");
    expect(cost).toHaveTextContent("$42.00");
    expect(cost).toHaveTextContent("Tokens");
    expect(cost).toHaveTextContent("Compute");
    expect(cost).toHaveTextContent("Spend by the day it occurred, split between tokens and compute.");
    expect(cost).not.toHaveTextContent("tasks that closed");

    const user = userEvent.setup();
    await user.click(within(cost).getByRole("tab", { name: "Cumulative" }));
    expect(cost).toHaveTextContent(
      "Spend by the day it occurred, added up over the period, split between tokens and compute.",
    );
  });
});
