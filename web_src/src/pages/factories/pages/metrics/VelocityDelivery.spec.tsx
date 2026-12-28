import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "bun:test";
import { VelocityDelivery } from "./VelocityDelivery";

it("filters the chart by PR source and keeps both sources in the delivery table", async () => {
  const user = userEvent.setup();
  const workspace = { open: 1, merged: 2, closed: 1 };
  const imported = { open: 1, merged: 1 };
  const current = {
    days: [{ date: new Date().toISOString().slice(0, 10), workspace, imported }],
    workspace: { status: workspace, merged: 5, timedMerges: 2, medianMergeMinutes: 90 },
    imported: { status: imported, merged: 1 },
  };
  render(<VelocityDelivery current={current} />);
  const chart = screen.getByRole("region", { name: "PRs by status" });
  expect(chart).toHaveTextContent(/6 PRs.*Merged\s*3/);
  const created = within(chart).getByRole("checkbox", { name: "Created" });
  const importedSource = within(chart).getByRole("checkbox", { name: "Imported" });
  await user.click(importedSource);
  expect(chart).toHaveTextContent(/4 PRs.*Merged\s*2/);
  const table = within(screen.getByRole("table", { name: "PR delivery" }));
  expect(table.getByRole("row", { name: /Total PRs 4 2/ })).toBeVisible();
  expect(table.getByRole("row", { name: /Merge rate 50% 50%/ })).toBeVisible();
  expect(table.getByRole("row", { name: /Median time to merge 1h 30m —/ })).toBeVisible();
  await user.click(created);
  expect(chart).toHaveTextContent(/Select a source/);
  await user.click(importedSource);
  expect(chart).toHaveTextContent(/2 PRs.*Merged\s*1/);
});
