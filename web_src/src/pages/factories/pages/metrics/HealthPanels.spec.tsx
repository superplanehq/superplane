import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "bun:test";
import { MemoryRouter } from "react-router";
import type { FactoriesFactoryHealthPeriod } from "@/api-client";
import { FactoriesLayoutContext } from "../../layout/factoriesLayoutContext";
import { HealthPanels } from "./HealthPanels";

function renderHealth(current: FactoriesFactoryHealthPeriod, previous?: FactoriesFactoryHealthPeriod) {
  const workspace = {
    organizationId: "org",
    factoryId: "id",
    factoryKey: "SP",
    routeSegment: "sp-abcd",
    factory: null,
    factories: [],
    openCreateWorkOrder: () => {},
  };
  render(
    <MemoryRouter>
      <FactoriesLayoutContext.Provider value={workspace}>
        <HealthPanels current={current} previous={previous} />
      </FactoriesLayoutContext.Provider>
    </MemoryRouter>,
  );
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
    automations: [{ id: "scan", name: "Scan", finishedRuns: 4, failedRuns: 1 }],
    runDetailsHidden: true,
  });
  expect(screen.getByRole("article", { name: "Run success rate" })).toHaveTextContent("75%");
  expect(screen.getByRole("row", { name: /Scan/ })).toBeVisible();
  expect(screen.queryByRole("button", { name: "View all failed runs" })).toBeNull();
});

it("keeps identical errors from different automations separate and links the matching successful run and tasks", async () => {
  const user = userEvent.setup();
  const now = new Date().toISOString();
  const failure = {
    automationId: "scan",
    automationName: "Scan",
    taskKey: "SP-12",
    finishedAt: now,
    reason: "Build timeout",
  };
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
    failures: [
      { ...failure, id: "run-1", costMicros: "1255000" },
      { ...failure, id: "run-2" },
      { ...failure, id: "run-3", taskKey: "SP-13" },
      { ...failure, id: "run-4", automationId: "other", taskKey: "SP-13" },
    ],
    tasks: [
      { key: "SP-12", title: "Fix timeout", state: "STATE_OPEN", finishedRuns: 3, failedRuns: 2 },
      { key: "SP-13", title: "Fix tests", state: "STATE_OPEN", archived: true, finishedRuns: 2, failedRuns: 2 },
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
  expect(tasks.getByText("2 failures")).toBeVisible();
  await user.keyboard("{Escape}");
  await user.click(screen.getByRole("button", { name: "View all failed runs" }));
  const failures = within(await screen.findByRole("dialog", { name: "Failed runs" }));
  expect(failures.getAllByRole("link", { name: /Scan/ })[0]).toHaveAttribute(
    "href",
    "/org/workspaces/sp-abcd/automations/scan?run=run-1",
  );
  expect(failures.getByText("$1.26")).toBeVisible();
  expect(failures.getAllByRole("link", { name: "SP-12" })[0]).toHaveAttribute(
    "href",
    "/org/workspaces/sp-abcd/task/12",
  );
  expect(failures.getAllByText("SP-13")).toHaveLength(2);
  expect(failures.queryByRole("link", { name: "SP-13" })).toBeNull();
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
    failures: automations.flatMap(({ id, name }) =>
      [1, 2].map((n) => ({
        id: id + n,
        automationId: id,
        automationName: name,
        reason: "Runner failed",
        finishedAt: now,
      })),
    ),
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
  expect(screen.queryByText(/Spend outlier/)).toBeNull();
  await user.click(screen.getByRole("checkbox", { name: "Open only" }));
  expect(screen.getByText(/Spend outlier/)).toHaveTextContent("5.3×");
  expect(screen.getByText("Task 2")).toBeVisible();
  expect(screen.queryByRole("link", { name: /Task 2\b/ })).toBeNull();
  expect(screen.getByText(/Runs outlier/)).toHaveTextContent("4.7×");
});
