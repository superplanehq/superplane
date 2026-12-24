import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "bun:test";
import { VelocityPanels } from "./VelocityPanels";

it("distinguishes archives from delivery and keeps missing cycle times empty across breakdowns", async () => {
  const user = userEvent.setup();
  const totals = { started: 3, completed: 1, rejected: 1, archived: 2 };
  const current = {
    hasTaskActivity: true,
    totals,
    days: [{ date: new Date().toISOString().slice(0, 10), totals }],
    sources: [{ id: "api", name: "API", totals }],
    people: [{ id: "alex", name: "Alex", totals: { archived: 2 } }],
    labels: [{ id: "ci", name: "CI", totals: { completed: 1 } }],
  };
  const { rerender } = render(<VelocityPanels current={current} labelsEnabled />);
  expect(screen.getByRole("list", { name: "Task outcomes" })).toHaveTextContent(/Archived\s*2/);
  expect(screen.getByRole("row", { name: /API/ })).toHaveTextContent("50%");
  await user.click(screen.getByRole("button", { name: "Cycle time" }));
  expect(screen.getByText(/Period median/)).toHaveTextContent("—");
  await user.click(screen.getByRole("button", { name: "People" }));
  expect(screen.getByRole("row", { name: /Alex/ })).not.toHaveTextContent("%");
  await user.click(screen.getByRole("button", { name: "Labels" }));
  expect(screen.getByRole("row", { name: /CI/ })).toHaveTextContent("100%");
  rerender(<VelocityPanels current={current} labelsEnabled={false} />);
  expect(screen.queryByRole("button", { name: "Labels" })).toBeNull();
  expect(screen.getByRole("table", { name: "Velocity by source" })).toBeVisible();
});

it("separates linked and merged pull requests by origin without inferring reviews", () => {
  const current = {
    hasTaskActivity: true,
    workspace: { linked: 1, merged: 4 },
    imported: { linked: 5, merged: 2 },
  };
  render(<VelocityPanels current={current} labelsEnabled={false} />);
  const table = within(screen.getByRole("table", { name: "Pull request delivery" }));
  expect(table.getByRole("row", { name: /Linked\s+1\s+5/ })).toBeVisible();
  expect(table.getByRole("row", { name: /Merged\s+4\s+2/ })).toBeVisible();
  expect(table.queryByRole("row", { name: /review/i })).toBeNull();
});
