import { fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "bun:test";
import { client } from "@/api-client/client.gen";
import { FEATURE_FACTORY_METRICS, FEATURE_FACTORY_TASK_LABELS } from "@/lib/experimentalFeatures";
import { FactoriesHarness } from "../../__fixtures__/FactoriesHarness";
import { PRIMARY_FACTORY_ROUTE_SEGMENT } from "../../__fixtures__/factoryPageIds";
import { MetricsDashboard } from "./MetricsDashboard";
import type { MetricsSnapshot } from "./metricsReport";

function renderDashboard(snapshot: MetricsSnapshot, labelsEnabled = true) {
  client.setConfig({ baseUrl: "http://localhost" });
  render(
    <FactoriesHarness
      mode="app"
      pathSuffix={`workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/metrics`}
      experimentalFeatures={
        labelsEnabled ? [FEATURE_FACTORY_METRICS, FEATURE_FACTORY_TASK_LABELS] : [FEATURE_FACTORY_METRICS]
      }
      pageOverrides={{ metrics: () => <MetricsDashboard snapshot={snapshot} /> }}
    />,
  );
}

it("shows the task outcomes for the selected label and keeps starts separate from creation", async () => {
  const user = userEvent.setup();
  const now = new Date().toISOString();
  const earlier = new Date(Date.parse(now) - 120 * 60_000).toISOString();
  const task = { title: "Patch", source: "GitHub issues", createdAt: earlier, labels: ["Security"] };
  renderDashboard({
    asOf: now.slice(0, 10),
    tasks: [
      { ...task, id: "1", startedAt: earlier, completedAt: now },
      { ...task, id: "2", rejectedAt: now },
      { ...task, id: "3", startedAt: earlier, failedAt: now, labels: ["CI"] },
    ],
    runs: [],
  });
  expect(await screen.findByRole("heading", { name: "Recent results" })).toBeVisible();
  await user.click(screen.getByRole("button", { name: "Velocity" }));
  expect(screen.queryByRole("heading", { name: "Recent results" })).toBeNull();
  expect(screen.getByRole("article", { name: "Tasks started" })).toHaveTextContent("2");
  expect(screen.getByRole("article", { name: "Tasks completed" })).toHaveTextContent("1");
  expect(screen.getByRole("article", { name: "Tasks rejected" })).toHaveTextContent("1");
  expect(screen.getByRole("article", { name: "Median cycle time" })).toHaveTextContent("2h");
  expect(screen.getByRole("list", { name: "Task outcomes" })).toHaveTextContent(/Failed\s*1/);
  await user.click(screen.getByRole("button", { name: "Filter" }));
  await user.click(screen.getByRole("menuitem", { name: "Labels" }));
  fireEvent.click(await screen.findByRole("menuitemcheckbox", { name: "Security" }));
  await user.keyboard("{Escape}");
  await screen.findByRole("button", { name: "Remove filter Label · Security" });
  expect(screen.getByRole("article", { name: "Tasks started" })).toHaveTextContent("1");
  expect(screen.getByRole("list", { name: "Task outcomes" })).toHaveTextContent(/Failed\s*0/);
  await user.click(screen.getByRole("button", { name: "Labels" }));
  await user.click(screen.getByRole("button", { name: "Cycle time" }));
  expect(screen.getByRole("button", { name: "Cycle time" })).toHaveAttribute("aria-pressed", "true");
  expect(screen.getByText(/Period median/)).toHaveTextContent("2h");
  const table = screen.getByRole("table", { name: "Velocity by label" });
  expect(table).toHaveTextContent("Security");
  expect(table).not.toHaveTextContent("CI");
  expect(screen.queryByRole("heading", { name: "Pull request delivery" })).toBeNull();
});

it("groups velocity by task owner and includes unassigned tasks even when labels are disabled", async () => {
  const user = userEvent.setup();
  const now = new Date().toISOString();
  const earlier = new Date(Date.parse(now) - 90 * 60_000).toISOString();
  const task = { title: "Patch", createdAt: earlier, startedAt: earlier, labels: ["Security", "CI"] };
  const owner = { id: "alex", name: "Alex" };
  renderDashboard(
    {
      asOf: now.slice(0, 10),
      tasks: [
        { ...task, id: "1", owner, completedAt: now },
        { ...task, id: "2", owner, rejectedAt: now },
        { ...task, id: "3", failedAt: now },
      ],
      runs: [],
    },
    false,
  );
  await user.click(await screen.findByRole("button", { name: "Velocity" }));
  expect(screen.queryByRole("button", { name: "Labels" })).toBeNull();
  await user.click(screen.getByRole("button", { name: "People" }));
  const table = screen.getByRole("table", { name: "Velocity by person" });
  const alex = within(table).getByRole("row", { name: /Alex/ });
  expect(alex).toHaveTextContent("50%");
  expect(alex).toHaveTextContent("1h 30m");
  expect(within(table).getByRole("row", { name: /No Owner/ })).toHaveTextContent("0%");
});

it("scopes Health to failed automations and keeps the period when showing all automations", async () => {
  const user = userEvent.setup();
  const now = new Date().toISOString();
  const earlier = new Date(Date.parse(now) - 10 * 86_400_000).toISOString();
  const run = { finishedAt: now, modelCents: 30, computeCents: 5, taskId: "1" };
  renderDashboard({
    asOf: now.slice(0, 10),
    tasks: [
      {
        id: "1",
        createdAt: earlier,
        startedAt: earlier,
        completedAt: now,
        runningMinutes: 12,
        labels: [],
        title: "Fix CI",
      },
    ],
    runs: [
      { ...run, id: "first", automation: "Patch", failure: "Build timeout" },
      { ...run, id: "second", automation: "Check" },
      { ...run, id: "old", automation: "Deploy", finishedAt: earlier, failure: "Network error" },
    ],
  });
  await user.click(await screen.findByRole("button", { name: "Health" }));
  await user.click(screen.getByRole("button", { name: "Last 30 days" }));
  await user.click(screen.getByRole("button", { name: "Last 7 days" }));
  expect(screen.getByRole("article", { name: "Run success rate" })).toHaveTextContent("50%");
  expect(screen.getByRole("article", { name: "Spend on failed runs" })).toHaveTextContent("$0.35");
  const table = screen.getByRole("table", { name: "Automation reliability" });
  expect(table).toHaveTextContent("Build timeout");
  expect(table).not.toHaveTextContent("Check");
  await user.click(screen.getByRole("button", { name: "All" }));
  expect(table).toHaveTextContent("Check");
  expect(table).not.toHaveTextContent("Deploy");
  await user.click(screen.getByRole("button", { name: "Running" }));
  expect(screen.getByText(/Median run time/)).toHaveTextContent("12m");
});

it("groups thousands in run counts and dollar amounts while keeping cents", async () => {
  const finishedAt = new Date().toISOString();
  const run = { automation: "Audit", finishedAt, modelCents: 100, computeCents: 25 };
  renderDashboard({
    asOf: finishedAt.slice(0, 10),
    tasks: [],
    runs: Array.from({ length: 1234 }, (_, index) => ({ ...run, id: String(index) })),
  });
  expect(await screen.findByRole("article", { name: /Finished runs/ })).toHaveTextContent("1,234");
  expect(screen.getByRole("article", { name: /Recorded spend/ })).toHaveTextContent("$1,542.50");
});

it("shares the owner and source grouping across charts and keeps standalone spend separate", async () => {
  const user = userEvent.setup();
  const now = new Date().toISOString();
  const run = { automation: "Check", finishedAt: now, modelCents: 70, computeCents: 10 };
  const task = { title: "Update dependency", createdAt: now, labels: [] };
  const owner = { id: "reviewer", name: "Alex" };
  renderDashboard({
    asOf: now.slice(0, 10),
    tasks: [
      { ...task, id: "A", owner, source: "ESLint AutoFix" },
      { ...task, id: "B", owner, source: "Sentry exceptions" },
      { ...task, id: "C", source: "ESLint AutoFix" },
    ],
    runs: [
      { ...run, id: "first", taskId: "A" },
      { ...run, id: "second", taskId: "B" },
      { ...run, id: "unassigned", taskId: "C" },
      { ...run, id: "scan", modelCents: 15 },
    ],
  });
  await user.click(await screen.findByRole("button", { name: "Group spend by automation" }));
  await user.click(await screen.findByRole("menuitemradio", { name: "People" }));
  const legend = await screen.findByRole("list", { name: "Spend by people" });
  expect(legend).toHaveTextContent(/Alex\s*\$1\.60/);
  expect(legend).toHaveTextContent(/No Owner\s*\$0\.80/);
  expect(legend).toHaveTextContent(/Standalone runs\s*\$0\.25/);
  await user.click(screen.getByRole("button", { name: "Spend" }));
  await screen.findByRole("heading", { name: "Daily spend by people" });
  await user.click(screen.getByRole("button", { name: "Group spend by people" }));
  await user.click(await screen.findByRole("menuitemradio", { name: "Source" }));
  await screen.findByRole("heading", { name: "Daily spend by source" });
  const sources = screen.getByRole("list", { name: "Spend by source" });
  expect(sources).toHaveTextContent(/ESLint AutoFix\s*\$1\.60/);
  expect(sources).toHaveTextContent(/Sentry exceptions\s*\$0\.80/);
});

it("opens only the full label list and keeps the chart grouping unchanged", async () => {
  const user = userEvent.setup();
  const now = new Date().toISOString();
  const run = { automation: "Check", finishedAt: now, modelCents: 70, computeCents: 10 };
  renderDashboard({
    asOf: now.slice(0, 10),
    tasks: ["Security", "Dependencies", "Tests", "CI", "Bug fix", "Maintenance"].map((label) => ({
      id: label,
      title: `Check ${label}`,
      createdAt: now,
      labels: [label],
    })),
    runs: [{ ...run, id: "first", taskId: "Security" }],
  });
  await user.click(await screen.findByRole("button", { name: "Spend" }));
  await user.click(screen.getByRole("button", { name: "Labels" }));
  expect(screen.getByRole("heading", { name: "Daily spend by automation" })).toBeVisible();
  const list = screen.getByRole("list", { name: "Labels ranked by spend" });
  expect(list).toHaveTextContent(/Security\s*\$0\.80/);
  expect(list).not.toHaveTextContent("Tests");
  await user.click(within(list).getByText("Security"));
  expect(screen.queryByRole("dialog")).toBeNull();
  await user.click(screen.getByRole("button", { name: "View all 6 labels" }));
  const all = await screen.findByRole("dialog", { name: "Spend by labels" });
  expect(all).toHaveTextContent("Tests");
  await user.click(within(all).getByText("Security"));
  expect(screen.getByRole("dialog")).toBe(all);
});

it("hides label rankings when task labels are disabled", async () => {
  const user = userEvent.setup();
  const now = new Date().toISOString();
  renderDashboard(
    {
      asOf: now.slice(0, 10),
      tasks: [{ id: "A", title: "Patch", source: "GitHub issues", createdAt: now, labels: ["Security"] }],
      runs: [{ id: "run", taskId: "A", automation: "Patch", finishedAt: now, modelCents: 50, computeCents: 10 }],
    },
    false,
  );
  await user.click(await screen.findByRole("button", { name: "Spend" }));
  expect(screen.getByText("GitHub issues")).toBeVisible();
  expect(screen.queryByRole("button", { name: "Labels" })).toBeNull();
});

it("filters read-only spend cards and automation rows by label, owner, and date", async () => {
  const user = userEvent.setup();
  const recent = new Date().toISOString();
  const earlier = new Date(Date.parse(recent) - 10 * 86_400_000).toISOString();
  const run = { automation: "Verify", modelCents: 100, computeCents: 25 };
  const snapshot: MetricsSnapshot = {
    asOf: recent.slice(0, 10),
    tasks: [
      {
        id: "A",
        title: "Patch dependency",
        owner: { id: "user-1", name: "Alex" },
        labels: ["Security"],
        createdAt: earlier,
      },
      { id: "B", title: "Repair test", labels: ["Tests"], createdAt: recent },
    ],
    runs: [
      { ...run, id: "previous-run", taskId: "A", finishedAt: earlier },
      { ...run, id: "current-run", taskId: "A", finishedAt: recent },
      { ...run, id: "other-run", taskId: "B", finishedAt: recent },
    ],
  };
  renderDashboard(snapshot);

  await user.click(await screen.findByRole("button", { name: "Velocity" }));
  expect(screen.queryByRole("article", { name: /Recorded spend|Total spend/ })).toBeNull();
  await user.click(screen.getByRole("button", { name: "Filter" }));
  await user.click(screen.getByRole("menuitem", { name: "Labels" }));
  fireEvent.click(await screen.findByRole("menuitemcheckbox", { name: "Security" }));
  await user.keyboard("{Escape}");
  await screen.findByRole("button", { name: "Remove filter Label · Security" });
  await user.click(screen.getByRole("button", { name: "Last 30 days" }));
  await user.click(screen.getByRole("button", { name: "Last 7 days" }));
  await user.click(screen.getByRole("button", { name: "Spend" }));

  const spend = screen.getByRole("article", { name: /Total spend/ });
  expect(spend).toHaveTextContent("$1.25");
  const average = screen.getByRole("article", { name: /Average per task/ });
  expect(average).toHaveTextContent("$2.50");
  await user.click(spend);
  expect(screen.queryByRole("dialog")).toBeNull();
  const automations = screen.getByRole("region", { name: "Automations" });
  expect(automations).toHaveTextContent("$1.25");
  await user.click(within(automations).getByText("Verify"));
  expect(screen.queryByRole("dialog")).toBeNull();
  await user.click(screen.getByRole("button", { name: "Remove filter Label · Security" }));
  expect(screen.getByRole("article", { name: /Total spend/ })).toHaveTextContent("$2.50");
  await user.click(screen.getByRole("button", { name: "Filter" }));
  await user.click(screen.getByRole("menuitem", { name: "People" }));
  fireEvent.click(await screen.findByRole("menuitemcheckbox", { name: "Alex" }));
  await user.keyboard("{Escape}");
  await screen.findByRole("button", { name: "Remove filter Owner · Alex" });
  expect(screen.getByRole("article", { name: /Total spend/ })).toHaveTextContent("$1.25");
  await user.click(screen.getByRole("button", { name: "Clear" }));
  expect(screen.getByRole("article", { name: /Total spend/ })).toHaveTextContent("$2.50");
  expect(screen.getByRole("button", { name: "Spend" })).toHaveAttribute("aria-pressed", "true");
});
