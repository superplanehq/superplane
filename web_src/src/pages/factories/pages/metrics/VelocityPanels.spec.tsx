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

it("applies the saved PR sources to headline cards, comparisons, activity and delivery", async () => {
  const user = userEvent.setup();
  const opened = new Date().toISOString().slice(0, 10);
  const merged = { opened, merged: opened };
  const current = {
    days: [{ date: opened }],
    prActivity: {
      githubAvailable: true,
      created: [{ ...merged, mergeMinutes: 10 }, { ...merged, mergeMinutes: 30 }, { opened }],
      imported: [{ opened, closed: true }],
      github: [{ ...merged, mergeMinutes: 300 }, { opened, closed: true }, { opened }],
    },
  };
  const previous = {
    days: [{ date: opened }],
    prActivity: { githubAvailable: true, created: [{ opened }], github: [{ opened }], imported: [{ opened }] },
  };
  const panels = <VelocityPanels current={current} previous={previous} labelsEnabled={false} />;
  const { unmount } = render(panels);
  const card = (name: string) => screen.getByRole("article", { name });
  const checkbox = (name: string) => screen.getByRole("checkbox", { name });
  const table = () => within(screen.getByRole("table", { name: "PR delivery" }));
  try {
    expect(checkbox("Created")).toBeChecked();
    expect(checkbox("GitHub only")).toBeChecked();
    expect(checkbox("Imported")).not.toBeChecked();
    expect(card("PRs opened")).toHaveTextContent(/6.*up 200%/);
    expect(card("PRs merged")).toHaveTextContent("3");
    expect(card("Median time to merge")).toHaveTextContent("30m");
    const chart = screen.getByRole("region", { name: "PR activity" });
    expect(chart).toHaveTextContent(/GitHub only · Merged\s*1/);
    expect(chart).toHaveTextContent(/Closed\s*0/);
    expect(table().queryByRole("columnheader", { name: "Imported" })).toBeNull();
    expect(table().getByRole("row", { name: /Merge rate 66.7% 33.3%/ })).toBeVisible();

    await user.click(checkbox("Imported"));
    await user.click(checkbox("GitHub only"));
    expect(card("PRs opened")).toHaveTextContent(/4.*up 100%/);
    expect(card("Median time to merge")).toHaveTextContent("20m");
    expect(chart).toHaveTextContent(/Closed\s*1/);
    expect(table().getByRole("row", { name: /Total PRs 3 1/ })).toBeVisible();

    unmount();
    render(panels);
    expect(checkbox("Imported")).toBeChecked();
    expect(checkbox("GitHub only")).not.toBeChecked();
    await user.click(checkbox("Created"));
    await user.click(checkbox("Imported"));
    expect(card("PRs opened")).toHaveTextContent("—");
    expect(screen.queryByRole("table", { name: "PR delivery" })).toBeNull();
    expect(screen.getByRole("region", { name: "PR activity" })).toHaveTextContent(/Select a source/);
  } finally {
    window.localStorage.clear();
  }
});

it("keeps partial totals visible without comparisons while the GitHub sync is incomplete", () => {
  const opened = new Date().toISOString().slice(0, 10);
  const current = {
    days: [{ date: opened }],
    prActivity: { created: [{ opened }, { opened }] },
  };
  const previous = {
    days: [{ date: opened }],
    prActivity: { githubIncomplete: true, created: [{ opened }] },
  };
  const { rerender } = render(<VelocityPanels current={current} previous={previous} labelsEnabled={false} />);
  const card = screen.getByRole("article", { name: "PRs opened" });
  expect(screen.queryByRole("checkbox", { name: "GitHub only" })).toBeNull();
  expect(card).toHaveTextContent(/2.*No comparison/);
  expect(screen.getByRole("status")).toHaveTextContent(/comparison period/);
  const pending = { days: current.days, prActivity: { githubIncomplete: true } };
  rerender(<VelocityPanels current={pending} previous={current} labelsEnabled={false} />);
  expect(card).toHaveTextContent(/—.*No comparison/);
  expect(screen.getByRole("status")).toHaveTextContent(/GitHub/);
});
