import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "bun:test";
import { VelocityPanels } from "./VelocityPanels";

it("compares completion rates for tasks created in each period and counts overlapping labels only once in the total", async () => {
  const user = userEvent.setup();
  const createdTasks = { total: 6, completed: 2, open: 1, draft: 1, prClosed: 1, archived: 1, overlappingLabels: true };
  const totals = { completed: 4, createdTasks };
  const current = {
    hasTaskActivity: true,
    totals,
    days: [{ date: new Date().toISOString().slice(0, 10), totals }],
    sources: [
      { id: "older", name: "Older tasks", totals: { completed: 2 } },
      { id: "api", name: "API", totals: { createdTasks } },
    ],
    labels: [
      { id: "ci", name: "CI", totals: { createdTasks: { total: 1, completed: 1 } } },
      { id: "security", name: "Security", totals: { createdTasks } },
    ],
  };
  const previous = { totals: { createdTasks: { total: 4, completed: 1 } } };
  const { rerender } = render(<VelocityPanels current={current} previous={previous} labelsEnabled />);
  expect(screen.getByRole("article", { name: "Tasks opened" })).toHaveTextContent("6");
  expect(screen.getByRole("article", { name: "Tasks completed" })).toHaveTextContent("4");
  const rate = screen.getByRole("article", { name: "Completion rate" });
  expect(rate).toHaveTextContent("33.3%");
  expect(rate).toHaveTextContent("up 8.3 pp");
  expect(screen.getByRole("article", { name: "Median time to complete" })).toHaveTextContent("—");
  expect(screen.getByRole("row", { name: /API/ })).toHaveTextContent("33.3%");
  expect(screen.queryByRole("row", { name: /Older tasks/ })).toBeNull();
  await user.click(screen.getByRole("button", { name: "Labels" }));
  const table = within(screen.getByRole("table", { name: "Velocity by label" }));
  expect(table.getByRole("row", { name: /CI/ })).toHaveTextContent("100%");
  expect(table.getByRole("row", { name: /Total/ })).toHaveTextContent("33.3%");
  expect(screen.getByText(/multiple labels/)).toBeVisible();
  rerender(<VelocityPanels current={current} labelsEnabled={false} />);
  expect(screen.queryByRole("button", { name: "Labels" })).toBeNull();
  expect(screen.getByRole("table", { name: "Velocity by source" })).toBeVisible();
});

it("groups drafts under Open and unmerged PR closures under Rejected in each row and the total", () => {
  const totals = { createdTasks: { total: 10, completed: 2, open: 1, draft: 4, prClosed: 2, rejected: 1 } };
  const current = { hasTaskActivity: true, totals, sources: [{ id: "api", name: "API", totals }] };
  render(<VelocityPanels current={current} labelsEnabled={false} />);
  const table = within(screen.getByRole("table", { name: "Velocity by source" }));
  expect(table.getByRole("columnheader", { name: "Open" })).toBeVisible();
  expect(table.getByRole("columnheader", { name: "Rejected" })).toBeVisible();
  for (const name of [/API/, /Total/]) {
    const row = within(table.getByRole("row", { name }));
    expect(row.getByRole("cell", { name: "5" })).toBeVisible();
    expect(row.getByRole("cell", { name: "3" })).toBeVisible();
  }
  expect(table.queryByRole("columnheader", { name: "Draft" })).toBeNull();
  expect(table.queryByRole("columnheader", { name: "PR closed" })).toBeNull();
});

it("shows failed tasks and unassigned owners in the people breakdown", async () => {
  const user = userEvent.setup();
  const current = {
    hasTaskActivity: true,
    totals: { createdTasks: { total: 3, completed: 1, rejected: 1, failed: 1 } },
    people: [
      { id: "alex", name: "Alex", totals: { createdTasks: { total: 2, completed: 1, rejected: 1 } } },
      { id: "unassigned", name: "No Owner", totals: { createdTasks: { total: 1, failed: 1 } } },
    ],
  };
  render(<VelocityPanels current={current} labelsEnabled={false} />);
  await user.click(screen.getByRole("button", { name: "People" }));
  const table = within(screen.getByRole("table", { name: "Velocity by person" }));
  expect(table.getByRole("columnheader", { name: "Failed" })).toBeVisible();
  expect(table.getByRole("row", { name: /Alex/ })).toHaveTextContent("50%");
  expect(table.getByRole("row", { name: /No Owner/ })).toHaveTextContent("0%");
});

it("handles null creation counts from the gateway when only older tasks completed", () => {
  const current = JSON.parse(`{
    "hasTaskActivity": true,
    "totals": {"completed": 2, "timedTasks": 2, "medianCycleMinutes": 90, "createdTasks": null},
    "days": [{"totals": {"createdTasks": null}}]
  }`);
  render(<VelocityPanels current={current} labelsEnabled={false} />);
  expect(screen.getByRole("article", { name: "Completion rate" })).toHaveTextContent("—");
  expect(screen.getByRole("article", { name: "Median time to complete" })).toHaveTextContent("1h 30m");
  expect(screen.queryByRole("table", { name: "Velocity by source" })).toBeNull();
});

it("shows run activity for workspaces without tasks", () => {
  render(<VelocityPanels current={{ totals: { finishedRuns: 1234, failedRuns: 2 } }} labelsEnabled={false} />);
  expect(screen.getByRole("article", { name: "Finished runs" })).toHaveTextContent("1,234");
  expect(screen.getByRole("heading", { name: "Run activity" })).toBeVisible();
  expect(screen.queryByRole("article", { name: "Tasks completed" })).toBeNull();
});

it("shows the task flow on Velocity and keeps label grouping behind the label flag", async () => {
  const user = userEvent.setup();
  const totals = {
    createdTasks: { total: 1, draft: 1 },
    taskFlow: {
      visits: [{ columnKey: "backlog", tasks: 1, draft: 1 }],
      transitions: [
        { toColumn: "backlog", tasks: 1 },
        { fromColumn: "backlog", outcome: "draft", tasks: 1 },
      ],
    },
  };
  const current = {
    hasTaskActivity: true,
    taskColumns: [{ key: "backlog", name: "Backlog" }],
    totals,
    sources: [{ name: "Issues", totals }],
    labels: [{ name: "CI", totals }],
  };
  const { rerender } = render(<VelocityPanels current={current} labelsEnabled={false} />);
  const panel = within(screen.getByRole("region", { name: "Task flow" }));
  expect(panel.getByRole("button", { name: "Total", pressed: true })).toBeVisible();
  expect(panel.queryByRole("button", { name: "Labels" })).toBeNull();
  await user.click(panel.getByRole("button", { name: "Sources" }));
  expect(panel.getByText(/Issues to Backlog/)).toBeInTheDocument();
  rerender(<VelocityPanels current={current} labelsEnabled />);
  await user.click(panel.getByRole("button", { name: "Labels" }));
  expect(panel.getByText(/CI to Backlog/)).toBeInTheDocument();
});

it("shows the configured stages even when no tasks were created", () => {
  const taskColumns = [
    { key: "backlog", name: "Backlog" },
    { key: "test", name: "QA review" },
    { key: "done", name: "Done" },
  ];
  render(<VelocityPanels current={{ taskColumns }} labelsEnabled={false} />);
  const panel = within(screen.getByRole("region", { name: "Task flow" }));
  expect(panel.getByText("QA review")).toBeVisible();
  expect(panel.getByText("Done")).toBeVisible();
  expect(panel.queryByRole("img")).toBeNull();
});

it("shows the extent of missing paths and known times when no paths fit the current board", () => {
  const current = {
    hasTaskActivity: true,
    taskColumns: [{ key: "verify", name: "Review" }],
    totals: {
      createdTasks: { total: 2, completed: 2 },
      taskFlow: { visits: [{ columnKey: "verify", tasks: 2, timedTasks: 1, totalSeconds: 300 }] },
    },
  };
  render(<VelocityPanels current={current} labelsEnabled={false} />);
  const panel = within(screen.getByRole("region", { name: "Task flow" }));
  expect(panel.getByText(/0 of 2 tasks/)).toBeVisible();
  expect(panel.getByTitle(/1 task/)).toHaveTextContent("5m");
  expect(panel.queryByRole("img")).toBeNull();
});
