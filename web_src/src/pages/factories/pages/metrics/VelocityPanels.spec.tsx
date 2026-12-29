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

it("keeps run metrics visible without tasks and adds PR delivery only when there are PRs", () => {
  const opened = new Date().toISOString().slice(0, 10);
  const current = {
    days: [{ date: opened }],
    totals: { finishedRuns: 1234, failedRuns: 2 },
    prActivity: { githubAvailable: true },
  };
  const { rerender } = render(<VelocityPanels current={current} labelsEnabled={false} />);
  expect(screen.getByRole("article", { name: "Finished runs" })).toHaveTextContent("1,234");
  expect(screen.getByRole("heading", { name: "Run activity" })).toBeVisible();
  expect(screen.queryByRole("article", { name: "Tasks completed" })).toBeNull();
  expect(screen.queryByRole("region", { name: "PR activity" })).toBeNull();
  const prActivity = { githubAvailable: true, github: [{ opened, merged: opened }] };
  rerender(<VelocityPanels current={{ ...current, prActivity }} labelsEnabled={false} />);
  expect(screen.getByRole("article", { name: "Failed runs" })).toHaveTextContent("2");
  expect(screen.getByRole("heading", { name: "Run activity" })).toBeVisible();
  expect(screen.getByRole("table", { name: "PR delivery" })).toBeVisible();
});

it("applies saved PR sources to activity and delivery without changing task metrics", async () => {
  const user = userEvent.setup();
  const opened = new Date().toISOString().slice(0, 10);
  const merged = { opened, merged: opened };
  const current = {
    hasTaskActivity: true,
    totals: { createdTasks: { total: 8, completed: 2 }, completed: 7, timedTasks: 7, medianCycleMinutes: 90 },
    days: [{ date: opened }],
    prActivity: {
      githubAvailable: true,
      created: [{ ...merged, mergeMinutes: 10 }, { ...merged, mergeMinutes: 30 }, { opened }],
      imported: [{ opened, closed: true }],
      github: [{ ...merged, mergeMinutes: 300 }, { opened, closed: true }, { opened }],
    },
  };
  const previous = { totals: { createdTasks: { total: 4, completed: 2 } } };
  const panels = <VelocityPanels current={current} previous={previous} labelsEnabled={false} />;
  const { unmount } = render(panels);
  const card = (name: string) => screen.getByRole("article", { name });
  const checkbox = (name: string) => screen.getByRole("checkbox", { name });
  const table = () => within(screen.getByRole("table", { name: "PR delivery" }));
  try {
    expect(checkbox("Created")).toBeChecked();
    expect(checkbox("GitHub only")).toBeChecked();
    expect(checkbox("Imported")).not.toBeChecked();
    expect(screen.getAllByRole("article")).toHaveLength(4);
    expect(card("Tasks opened")).toHaveTextContent(/8.*up 100%/);
    expect(card("Tasks completed")).toHaveTextContent("7");
    expect(card("Completion rate")).toHaveTextContent("25%");
    expect(card("Median time to complete")).toHaveTextContent("1h 30m");
    const chart = screen.getByRole("region", { name: "PR activity" });
    expect(chart).toHaveTextContent(/GitHub only · Merged\s*1/);
    expect(chart).toHaveTextContent(/Closed\s*0/);
    expect(table().queryByRole("columnheader", { name: "Imported" })).toBeNull();
    expect(table().getByRole("row", { name: /Merge rate 66.7% 33.3%/ })).toBeVisible();

    await user.click(checkbox("Imported"));
    await user.click(checkbox("GitHub only"));
    expect(card("Tasks opened")).toHaveTextContent(/8.*up 100%/);
    expect(chart).toHaveTextContent(/Closed\s*1/);
    expect(table().getByRole("row", { name: /Total PRs 3 1/ })).toBeVisible();

    unmount();
    render(panels);
    expect(checkbox("Imported")).toBeChecked();
    expect(checkbox("GitHub only")).not.toBeChecked();
    await user.click(checkbox("Created"));
    await user.click(checkbox("Imported"));
    expect(card("Tasks completed")).toHaveTextContent("7");
    expect(screen.queryByRole("table", { name: "PR delivery" })).toBeNull();
    expect(screen.getByRole("region", { name: "PR activity" })).toHaveTextContent(/Select a source/);
  } finally {
    window.localStorage.clear();
  }
});

it("groups task-linked PRs when GitHub cannot identify the author", async () => {
  const user = userEvent.setup();
  const opened = new Date().toISOString().slice(0, 10);
  const current = {
    hasTaskActivity: true,
    days: [{ date: opened, workspace: { merged: 2 } }],
    workspace: { status: { merged: 2 } },
  };
  const partial = {
    githubAvailable: true,
    githubIncomplete: true,
    linked: {
      prs: [
        { opened, merged: opened },
        { opened, merged: opened },
      ],
    },
  };
  const { rerender } = render(<VelocityPanels current={{ ...current, prActivity: partial }} labelsEnabled={false} />);
  try {
    expect(screen.getByRole("columnheader", { name: "Task-linked" })).toBeVisible();
    expect(screen.getByRole("row", { name: "Merged 2" })).toBeVisible();
    const synced = {
      githubAvailable: true,
      linked: { prs: [{ opened }, { opened, merged: opened }] },
      github: [{ opened, merged: opened }],
    };
    rerender(<VelocityPanels current={{ ...current, prActivity: synced }} labelsEnabled={false} />);
    const linked = screen.getByRole("checkbox", { name: "Task-linked" });
    expect(linked).toBeChecked();
    expect(screen.queryByRole("checkbox", { name: /Created|Imported/ })).toBeNull();
    expect(screen.getByRole("row", { name: "Total PRs 2 1" })).toBeVisible();
    expect(screen.getByRole("region", { name: "PR activity" })).toHaveTextContent(/Open\s*1/);
    await user.click(linked);
    expect(screen.getByRole("row", { name: "Total PRs 1" })).toBeVisible();
    expect(screen.queryByRole("columnheader", { name: "Task-linked" })).toBeNull();
  } finally {
    window.localStorage.clear();
  }
});

it("shows tracked PRs alongside partial GitHub data without counting missing GitHub totals as zero", () => {
  const opened = new Date().toISOString().slice(0, 10);
  const merged = { opened, merged: opened, mergeMinutes: 5 };
  const current = {
    hasTaskActivity: true,
    days: [{ date: opened, workspace: { merged: 2 } }],
    workspace: { linked: 2, status: { merged: 2 } },
  };
  const pending = {
    repositories: ["acme/app", "acme/docs"],
    githubAvailable: true,
    githubIncomplete: true,
    githubPending: true,
    created: [merged, merged],
  };
  const { rerender } = render(<VelocityPanels current={{ ...current, prActivity: pending }} labelsEnabled={false} />);
  expect(screen.getByRole("region", { name: "PR activity" })).toHaveTextContent(/Merged\s*2/);
  expect(screen.queryByRole("columnheader", { name: "GitHub only" })).toBeNull();
  expect(screen.getByRole("status")).toHaveTextContent(/GitHub/);

  const failed = { ...pending, githubPending: false, githubFailed: true };
  rerender(<VelocityPanels current={{ ...current, prActivity: failed }} labelsEnabled={false} />);
  expect(screen.getByRole("row", { name: "Total PRs 2" })).toBeVisible();

  const partial = { ...pending, github: [merged] };
  rerender(<VelocityPanels current={{ ...current, prActivity: partial }} labelsEnabled={false} />);
  expect(screen.getByRole("row", { name: "Total PRs 2 1" })).toBeVisible();
  expect(screen.getByRole("region", { name: "PR activity" })).toHaveTextContent(/GitHub only · Merged\s*1/);

  const synced = { githubAvailable: true, created: pending.created, github: [] };
  rerender(<VelocityPanels current={{ ...current, prActivity: synced }} labelsEnabled={false} />);
  expect(screen.getByRole("checkbox", { name: "Imported" })).not.toBeChecked();
  expect(screen.getByRole("row", { name: "Total PRs 2 0" })).toBeVisible();
});

it("shows partial PR counts with a notice only when the current period is incomplete", () => {
  const opened = new Date().toISOString().slice(0, 10);
  const current = {
    days: [{ date: opened }],
    prActivity: { created: [{ opened }, { opened }] },
  };
  const previous = {
    days: [{ date: opened }],
    prActivity: { githubAvailable: true, githubIncomplete: true, created: [{ opened }] },
  };
  const { rerender } = render(<VelocityPanels current={current} previous={previous} labelsEnabled={false} />);
  expect(screen.queryByRole("checkbox", { name: "GitHub only" })).toBeNull();
  expect(screen.queryByRole("status")).toBeNull();
  rerender(<VelocityPanels current={previous} previous={current} labelsEnabled={false} />);
  expect(screen.getByRole("row", { name: "Total PRs 1" })).toBeVisible();
  expect(screen.getByRole("status")).toHaveTextContent(/GitHub/);
});
