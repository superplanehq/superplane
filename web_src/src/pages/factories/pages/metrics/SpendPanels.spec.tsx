import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "bun:test";
import { SpendPanels } from "./SpendPanels";
import { spendPeriod } from "./spendPeriod";

it("includes standalone runs in the chart but keeps task rankings and averages limited to tasks", async () => {
  const user = userEvent.setup();
  const standalone = { id: "standalone", name: "Standalone runs", spendMicros: "1255000", dailyMicros: ["1255000"] };
  const day = { date: new Date().toISOString().slice(0, 10), modelMicros: standalone.spendMicros };
  const period = {
    ...day,
    days: [day],
    people: [standalone],
    automations: [{ ...standalone, id: "scan", name: "Scan" }],
  };
  const { rerender } = render(<SpendPanels current={period} labelsEnabled={false} />);

  expect(screen.getByRole("article", { name: "Average per task" })).toHaveTextContent("—");
  await user.click(screen.getByRole("button", { name: "Group spend by automation" }));
  await user.click(await screen.findByRole("menuitemradio", { name: "People" }));
  expect(await screen.findByRole("list", { name: "Spend by people" })).toHaveTextContent("$1.26");
  expect(screen.queryByRole("list", { name: "People ranked by spend" })).toBeNull();

  const owner = { id: "alex", name: "Alex", taskCount: 1 };
  rerender(<SpendPanels current={{ ...period, people: [standalone, owner], taskCount: 1 }} labelsEnabled={false} />);
  expect(screen.getByRole("article", { name: "Average per task" })).toHaveTextContent("$0.00");
  const people = screen.getByRole("list", { name: "People ranked by spend" });
  expect(people).toHaveTextContent(owner.name);
  expect(people).not.toHaveTextContent(standalone.name);
});

it("keeps daily and total spend in the same groups and compares each model with its prior spend", () => {
  const current = {
    modelMicros: "2000000",
    computeMicros: "100000",
    days: [
      { date: "2026-11-29", modelMicros: "200000", computeMicros: "100000" },
      { date: "2026-11-30", modelMicros: "1800000" },
    ],
    models: [
      { id: "a", name: "Model A", spendMicros: "500000" },
      { id: "b", name: "Model B", spendMicros: "1500000" },
    ],
    automations: [1, 2, 3, 4, 5, 6].map((index) => {
      const spendMicros = String(index * 100_000);
      return { id: String(index), spendMicros, dailyMicros: index <= 2 ? [spendMicros, "0"] : ["0", spendMicros] };
    }),
  };
  const previous = { models: [{ id: "a", name: "Model A", spendMicros: "400000" }] };
  const { breakdown, rankings } = spendPeriod(current, previous, "Automation");
  const other = breakdown.segments.find((row) => row.name === "Other")!;
  expect(other.spend).toBe(30);
  expect(breakdown.days.map((day) => day[other.key])).toEqual([30, 0]);
  expect(breakdown.days.map((day) => breakdown.segments.reduce((sum, row) => sum + Number(day[row.key]), 0))).toEqual([
    30, 180,
  ]);
  expect(rankings.Models[1]).toMatchObject({ id: "a", spend: 50, share: 25, previous: 40 });
});

it("keeps the spend chart grouped by source while viewing the complete label rankings", async () => {
  const user = userEvent.setup();
  const labels = ["Security", "Dependencies", "Tests", "CI", "Bug fix", "Maintenance"].map((name) => ({
    id: name,
    name,
    taskCount: 1,
    spendMicros: "800000",
  }));
  const current = {
    labels,
    modelMicros: "1542500000",
    sources: [{ id: "sentry", name: "Sentry", spendMicros: "1542500000" }],
    automations: [{ id: "scan", name: "Scan", finishedRuns: 1234, spendMicros: "1542500000" }],
  };
  const { rerender } = render(<SpendPanels current={current} labelsEnabled={false} />);
  expect(screen.queryByRole("button", { name: "Labels" })).toBeNull();
  expect(screen.getByRole("region", { name: "Automations" })).toHaveTextContent("1,234");
  rerender(<SpendPanels current={current} labelsEnabled />);
  await user.click(screen.getByRole("button", { name: "Group spend by automation" }));
  await user.click(await screen.findByRole("menuitemradio", { name: "Source" }));
  expect(await screen.findByRole("list", { name: "Spend by source" })).toHaveTextContent(/Sentry\s*\$1,542\.50/);
  await user.click(screen.getByRole("button", { name: "Labels" }));
  expect(screen.getByRole("heading", { name: "Daily spend by source" })).toBeVisible();
  const list = screen.getByRole("list", { name: "Labels ranked by spend" });
  expect(list).not.toHaveTextContent("Maintenance");
  await user.click(screen.getByRole("button", { name: "View all 6 labels" }));
  expect(await screen.findByRole("dialog", { name: "Spend by labels" })).toHaveTextContent("Maintenance");
});
