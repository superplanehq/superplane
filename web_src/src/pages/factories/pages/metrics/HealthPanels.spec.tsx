import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "bun:test";
import { MemoryRouter } from "react-router";
import type { FactoriesFactoryHealthPeriod } from "@/api-client";
import { client } from "@/api-client/client.gen";
import { FactoriesLayoutContext } from "../../layout/factoriesLayoutContext";
import { HealthPanels } from "./HealthPanels";
import { offsetDay } from "./metricsReport";

const today = new Date().toISOString().slice(0, 10);
const query = { from: today, to: today, labels: ["Bug"], automationIds: ["scan"], ownerIds: ["alex"] };

function renderHealth(current: FactoriesFactoryHealthPeriod, previous?: FactoriesFactoryHealthPeriod, filters = query) {
  const workspace = {
    organizationId: "org",
    factoryId: "id",
    factoryKey: "SP",
    routeSegment: "sp-abcd",
    factory: null,
    factories: [],
    openCreateWorkOrder: () => {},
  };
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const panels = (period: FactoriesFactoryHealthPeriod) => (
    <MemoryRouter>
      <FactoriesLayoutContext.Provider value={workspace}>
        <QueryClientProvider client={queryClient}>
          <HealthPanels current={period} previous={previous} query={filters} />
        </QueryClientProvider>
      </FactoriesLayoutContext.Provider>
    </MemoryRouter>
  );
  const { rerender } = render(panels(current));
  return (period: FactoriesFactoryHealthPeriod) => rerender(panels(period));
}

it("keeps the direction of small changes in counts and percentage points", () => {
  const totals = { finishedRuns: 10_000, failedRuns: 600, affectedTasks: 500 };
  renderHealth({ hasTaskActivity: true, totals: { ...totals, failedRuns: 601, affectedTasks: 501 } }, { totals });
  expect(screen.getByRole("article", { name: "Run success rate" })).toHaveTextContent("down <0.1 pp");
  expect(screen.getByRole("article", { name: "Tasks with failed runs" })).toHaveTextContent("up <1%");
  expect(screen.getByRole("article", { name: "Tasks with repeated failures" })).toHaveTextContent("No change");
});

it("keeps Health aggregates without offering run details to task-only readers", () => {
  renderHealth({
    totals: { finishedRuns: 4, failedRuns: 1 },
    days: [{ date: today }],
    automations: [{ id: "scan", name: "Scan", finishedRuns: 4, failedRuns: 1, dailyFinished: [4], dailyFailed: [1] }],
    runDetailsHidden: true,
  });
  expect(screen.getByRole("article", { name: "Run success rate" })).toHaveTextContent("75%");
  const row = screen.getByRole("row", { name: /Scan/ });
  expect(row).toBeVisible();
  expect(within(row).queryByRole("button")).toBeNull();
  expect(screen.queryByRole("heading", { name: "Recurring failures" })).toBeNull();
  expect(screen.queryByRole("button", { name: "View all failed runs" })).toBeNull();
});

it("links each recurring failure to its available tasks and the matching successful run", async () => {
  const user = userEvent.setup();
  const now = new Date().toISOString();
  renderHealth({
    hasTaskActivity: true,
    totals: { finishedRuns: 5, failedRuns: 4, repeatedFailureTasks: 1 },
    days: [{ date: now.slice(0, 10) }],
    automations: [
      {
        id: "scan",
        name: "Scan",
        finishedRuns: 4,
        failedRuns: 3,
        latestSuccessRunId: "passed",
        latestSuccessAt: now,
        ongoingStreak: { count: 3, firstFailureAt: now, lastFailureAt: now },
      },
      { id: "other", name: "Scan", finishedRuns: 1, failedRuns: 1 },
    ],
    recurringFailures: [
      {
        automationId: "scan",
        reason: "Build timeout",
        count: 3,
        firstFailureAt: now,
        lastFailureAt: now,
        tasks: [
          { taskKey: "SP-12", count: 2 },
          { taskKey: "SP-13", count: 1 },
        ],
      },
    ],
    tasks: [
      { key: "SP-12", title: "Fix timeout", state: "STATE_OPEN", finishedRuns: 3, failedRuns: 2 },
      {
        key: "SP-13",
        title: "Fix tests",
        state: "STATE_CLOSED",
        result: "RESULT_PR_CLOSED",
        archived: true,
        finishedRuns: 2,
        failedRuns: 2,
      },
    ],
  });
  expect(screen.getByRole("article", { name: "Tasks with repeated failures" })).toHaveTextContent("1");
  expect(screen.getByRole("link", { name: "Last successful run" })).toHaveAttribute(
    "href",
    "/org/workspaces/sp-abcd/automations/scan?run=passed",
  );
  expect(screen.getByRole("table", { name: "Automation reliability" })).toHaveTextContent("3 consecutive failures");
  await user.click(screen.getByRole("button", { name: "Build timeout" }));
  const tasks = within(await screen.findByRole("dialog", { name: "Build timeout" }));
  expect(tasks.getAllByRole("link")).toHaveLength(1);
  expect(tasks.getByRole("link", { name: /Fix timeout/ })).toHaveAttribute("href", "/org/workspaces/sp-abcd/task/12");
  expect(tasks.getByText("Fix tests")).toBeVisible();
  expect(tasks.getByText(/SP-13.*Rejected/)).toBeVisible();
  expect(tasks.getByText("2 failures")).toBeVisible();
});

it("opens the failed runs and task links for one automation day with the active task filters", async () => {
  const user = userEvent.setup();
  const yesterday = offsetDay(today, -1);
  const original = client.getConfig();
  const requests: URL[] = [];
  client.setConfig({
    baseUrl: "http://localhost",
    fetch: async (input) => {
      requests.push(new URL(new Request(input).url));
      return Response.json({
        failures: [{ id: "run-1", automationId: "scan", automationName: "Scan", taskKey: "SP-12", reason: "Timeout" }],
      });
    },
  });
  try {
    renderHealth(
      {
        totals: { finishedRuns: 4, failedRuns: 1 },
        days: [{ date: yesterday }, { date: today }],
        automations: [
          { id: "scan", name: "Scan", finishedRuns: 4, failedRuns: 1, dailyFinished: [3, 1], dailyFailed: [1, 0] },
        ],
        tasks: [{ key: "SP-12", title: "Fix timeout", finishedRuns: 3, failedRuns: 1 }],
      },
      undefined,
      { ...query, from: yesterday, automationIds: ["scan", "build"] },
    );
    const row = within(screen.getByRole("row", { name: /Scan/ }));
    expect(requests).toHaveLength(0);
    const day = row.getByRole("button");
    day.focus();
    await user.keyboard("{Enter}");
    const dialog = within(await screen.findByRole("dialog", { name: "Failed runs" }));
    expect(await dialog.findByRole("link", { name: /Fix timeout/ })).toHaveAttribute(
      "href",
      "/org/workspaces/sp-abcd/task/12",
    );
    expect(dialog.getByRole("link", { name: /Run run-1/ })).toHaveAttribute(
      "href",
      "/org/workspaces/sp-abcd/automations/scan?run=run-1",
    );
    expect(dialog.getByText("Timeout")).toBeVisible();
    const params = requests[0].searchParams;
    expect(params.getAll("automationIds")).toEqual(["scan"]);
    expect(Object.fromEntries(params)).toMatchObject({
      from: yesterday,
      to: today,
      finishedOn: yesterday,
      labels: "Bug",
      ownerIds: "alex",
    });
    await user.keyboard("{Escape}");
    await waitFor(() => expect(document.activeElement === day).toBe(true));
  } finally {
    client.setConfig(original);
  }
});

it("returns focus to the reliability table if a refresh removes the selected day", async () => {
  const user = userEvent.setup();
  const original = client.getConfig();
  client.setConfig({ baseUrl: "http://localhost", fetch: async () => Response.json({ failures: [] }) });
  try {
    const scan = { id: "scan", name: "Scan", finishedRuns: 2, dailyFinished: [2] };
    const refresh = renderHealth({
      totals: { finishedRuns: 2, failedRuns: 1 },
      days: [{ date: today }],
      automations: [{ ...scan, failedRuns: 1, dailyFailed: [1] }],
    });
    await user.click(within(screen.getByRole("row", { name: /Scan/ })).getByRole("button"));
    await screen.findByRole("dialog");
    refresh({
      totals: { finishedRuns: 1 },
      days: [{ date: today }],
      automations: [{ ...scan, finishedRuns: 1, dailyFinished: [1] }],
    });
    await user.keyboard("{Escape}");
    const heading = await screen.findByRole("heading", { name: "Automation reliability" });
    await waitFor(() => expect(document.activeElement === heading).toBe(true));
  } finally {
    client.setConfig(original);
  }
});

it("requests filtered failures on demand and keeps the first page when the next page needs a retry", async () => {
  const user = userEvent.setup();
  const original = client.getConfig();
  const requests: URL[] = [];
  const run = { automationId: "scan", automationName: "Scan", taskKey: "SP-12", costMicros: "1255000" };
  client.setConfig({
    baseUrl: "http://localhost",
    fetch: async (input) => {
      const url = new URL(new Request(input).url);
      requests.push(url);
      if (requests.length === 2) return Response.json({}, { status: 500 });
      if (url.searchParams.get("cursor") === "next") {
        return Response.json({ failures: [{ ...run, id: "run-2", taskKey: "SP-13" }] });
      }
      return Response.json({ failures: [{ ...run, id: "run-1" }], nextCursor: "next" });
    },
  });
  try {
    renderHealth({
      totals: { finishedRuns: 3, failedRuns: 2 },
      automations: [{ id: "scan", name: "Scan", failedRuns: 2 }],
      tasks: [
        { key: "SP-12", finishedRuns: 2 },
        { key: "SP-13", finishedRuns: 1, archived: true },
      ],
    });
    expect(requests).toHaveLength(0);
    const viewAll = screen.getByRole("button", { name: "View all failed runs" });
    await user.click(viewAll);
    const failures = within(await screen.findByRole("dialog", { name: "Failed runs" }));
    expect(await failures.findByRole("link", { name: "Scan" })).toHaveAttribute(
      "href",
      "/org/workspaces/sp-abcd/automations/scan?run=run-1",
    );
    expect(failures.getByText("$1.26")).toBeVisible();
    expect(failures.getByRole("link", { name: "SP-12" })).toHaveAttribute("href", "/org/workspaces/sp-abcd/task/12");
    expect(requests[0].pathname).toBe("/api/v1/factories/id/metrics/health/failures");
    await user.click(failures.getByRole("button", { name: "Load more" }));
    expect(await failures.findByRole("alert")).toBeVisible();
    expect(failures.getByText("Run run-1")).toBeVisible();
    await user.click(failures.getByRole("button", { name: "Try again" }));
    expect(await failures.findByText("Run run-2")).toBeVisible();
    expect(failures.getByText("SP-13")).toBeVisible();
    expect(failures.queryByRole("link", { name: "SP-13" })).toBeNull();
    expect(failures.getAllByRole("link", { name: "Scan" })).toHaveLength(2);
    expect(failures.queryByRole("button", { name: "Load more" })).toBeNull();
    expect(requests.map((url) => url.searchParams.get("cursor") || "")).toEqual(["", "next", "next"]);
    for (const url of requests) {
      expect(Object.fromEntries(url.searchParams)).toMatchObject({
        from: today,
        to: today,
        labels: "Bug",
        ownerIds: "alex",
        automationIds: "scan",
      });
    }
    await user.keyboard("{Escape}");
    await waitFor(() => expect(document.activeElement === viewAll).toBe(true));
  } finally {
    client.setConfig(original);
  }
});

it("renders reliability when the gateway sends null for missing streaks", () => {
  const current = JSON.parse(`{
    "totals": {"finishedRuns": 1},
    "automations": [
      {"id": "scan", "name": "Scan", "finishedRuns": 1, "ongoingStreak": null, "longestRecoveredStreak": null}
    ]
  }`);
  renderHealth(current);
  expect(screen.getByRole("table", { name: "Automation reliability" })).toHaveTextContent("Scan");
  expect(screen.queryByText(/consecutive failures/)).toBeNull();
});

it("does not offer a run inspector link without a pass in scope or for a deleted automation", () => {
  const now = new Date().toISOString();
  const automations = [
    { id: "dead", name: "Build (deleted)", latestSuccessRunId: "past" },
    { id: "live", name: "Test" },
  ];
  renderHealth({
    totals: { finishedRuns: 5, failedRuns: 4 },
    automations,
    recurringFailures: automations.map(({ id }) => ({
      automationId: id,
      reason: "Runner failed",
      count: 2,
      firstFailureAt: now,
      lastFailureAt: now,
    })),
  });
  expect(screen.getAllByText("Runner failed")).toHaveLength(2);
  expect(screen.queryByRole("link", { name: "Last successful run" })).toBeNull();
});

it("flags only the anomalous values and keeps the baseline when closed tasks are hidden", async () => {
  const user = userEvent.setup();
  const tasks = Array.from({ length: 10 }, (_, i) => ({
    key: "SP-" + (i + 1),
    title: "Task " + (i + 1),
    state: i === 1 ? ("STATE_CLOSED" as const) : ("STATE_OPEN" as const),
    archived: i === 1,
    finishedRuns: i === 0 ? 24 : 3,
    failedRuns: i === 0 ? 2 : 0,
    costMicros: i === 1 ? "10000000" : "1000000",
  }));
  renderHealth({ hasTaskActivity: true, totals: { finishedRuns: 51, failedRuns: 2 }, tasks });
  expect(screen.getByRole("link", { name: /Task 1\b/ })).toHaveAttribute("href", "/org/workspaces/sp-abcd/task/1");
  expect(screen.getByText(/Runs outlier/)).toHaveTextContent("4.7×");
  expect(screen.queryByText(/Failures outlier/)).toBeNull();
  const openOnly = screen.getByRole("checkbox", { name: "Open only" });
  expect(openOnly).not.toBeChecked();
  expect(screen.getByText(/Spend outlier/)).toHaveTextContent("5.3×");
  expect(screen.getByText("Task 2")).toBeVisible();
  expect(screen.queryByRole("link", { name: /Task 2\b/ })).toBeNull();
  await user.click(openOnly);
  expect(screen.queryByText("Task 2")).toBeNull();
  expect(screen.queryByText(/Spend outlier/)).toBeNull();
  expect(screen.getByText(/Runs outlier/)).toHaveTextContent("4.7×");
});
