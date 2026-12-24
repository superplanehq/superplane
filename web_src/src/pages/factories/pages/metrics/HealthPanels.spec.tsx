import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "bun:test";
import { MemoryRouter } from "react-router";
import { FactoriesLayoutContext } from "../../layout/factoriesLayoutContext";
import { HealthPanels } from "./HealthPanels";

it("links to the failed run and the open task and hides labels when disabled", async () => {
  const user = userEvent.setup();
  const now = new Date().toISOString();
  const current = {
    hasTaskActivity: true,
    totals: { finishedRuns: 3, failedRuns: 1, failedCostMicros: "1255000", affectedTasks: 1 },
    days: [{ date: now.slice(0, 10) }],
    automations: [{ id: "scan", name: "Scan", finishedRuns: 3, failedRuns: 1 }],
    failures: [
      {
        id: "run-1",
        automationId: "scan",
        automationName: "Scan",
        taskKey: "SP-12",
        costMicros: "1255000",
        finishedAt: now,
        reason: "Build timeout",
      },
    ],
    openTasks: [{ id: "task-id", key: "SP-12", title: "Fix timeout", ageMinutes: 90, labels: ["Security"] }],
  };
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
        <HealthPanels current={current} labelsEnabled={false} />
      </FactoriesLayoutContext.Provider>
    </MemoryRouter>,
  );
  expect(screen.getByRole("article", { name: "Median wait time" })).toHaveTextContent("—");
  await user.click(screen.getByRole("button", { name: "View all failed runs" }));
  const failures = within(await screen.findByRole("dialog", { name: "Failed runs" }));
  expect(failures.getByRole("link", { name: /Scan/ })).toHaveAttribute(
    "href",
    "/org/workspaces/sp-abcd/automations/scan?run=run-1",
  );
  expect(failures.getByText("Build timeout")).toBeVisible();
  expect(failures.getByText("$1.26")).toBeVisible();
  await user.keyboard("{Escape}");
  await user.click(screen.getByRole("button", { name: "View all 1" }));
  const open = within(await screen.findByRole("dialog", { name: "Open tasks" }));
  expect(open.getByRole("link", { name: /Fix timeout/ })).toHaveAttribute("href", "/org/workspaces/sp-abcd/task/12");
  expect(open.getByText("1h 30m")).toBeVisible();
  expect(open.queryByText("Security")).toBeNull();
});
