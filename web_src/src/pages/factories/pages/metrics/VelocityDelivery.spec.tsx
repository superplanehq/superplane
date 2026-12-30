import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "bun:test";
import { VelocityDelivery } from "./VelocityDelivery";

it("filters PR statuses and the seven-day median while keeping both groups in PR delivery", async () => {
  const user = userEvent.setup();
  const workspace = { open: 1, merged: 2, closed: 1 };
  const imported = { open: 1, merged: 1 };
  const current = {
    hasTaskActivity: true,
    repositories: ["acme/app"],
    repositoryMergesIncomplete: true,
    days: [
      {
        date: new Date().toISOString().slice(0, 10),
        workspace,
        imported,
        createdMerges: 5,
        importedMerges: 1,
        otherMerges: 3,
        createdMedianMergeMinutes: 120,
        importedMedianMergeMinutes: 15,
        combinedMedianMergeMinutes: 45,
      },
    ],
    workspace: { status: workspace, merged: 5, timedMerges: 2, medianMergeMinutes: 90 },
    imported: { status: imported, merged: 1 },
  };
  const { unmount } = render(<VelocityDelivery current={current} />);
  const checkbox = (name: string) => screen.getByRole("checkbox", { name });
  const chart = () => screen.getByRole("region", { name: "PR activity" });
  try {
    expect(chart()).toHaveTextContent(/7 PRs/);
    expect(chart()).toHaveTextContent(/Open\s*1.*Merged\s*2.*Closed\s*1/);
    expect(chart()).toHaveTextContent(/7-day median time to merge\s*2h/);
    expect(screen.getByRole("status")).toHaveTextContent(/GitHub/);
    await user.click(checkbox("Imported"));
    expect(chart()).toHaveTextContent(/9 PRs/);
    expect(chart()).toHaveTextContent(/Open\s*2.*Merged\s*3.*Closed\s*1/);
    expect(chart()).toHaveTextContent(/7-day median time to merge\s*45m/);
    await user.click(checkbox("GitHub only"));
    expect(chart()).toHaveTextContent(/6 PRs/);
    expect(screen.queryByRole("status")).toBeNull();
    await user.click(checkbox("Created"));
    expect(chart()).toHaveTextContent(/2 PRs/);
    expect(chart()).toHaveTextContent(/7-day median time to merge\s*15m/);
    await user.click(checkbox("GitHub only"));
    await user.click(checkbox("Imported"));
    expect(chart()).toHaveTextContent(/3 PRs/);
    expect(chart()).not.toHaveTextContent(/time to merge/i);
    const table = within(screen.getByRole("table", { name: "PR delivery" }));
    expect(table.getByRole("row", { name: /Total PRs 4 2/ })).toBeVisible();
    expect(table.getByRole("row", { name: /Merge rate 50% 50%/ })).toBeVisible();
    expect(table.getByRole("row", { name: /Median time to merge 1h 30m —/ })).toBeVisible();
    await user.click(checkbox("Imported"));
    unmount();
    render(<VelocityDelivery current={{ ...current, repositories: [] }} />);
    expect(screen.queryByRole("checkbox", { name: "GitHub only" })).toBeNull();
    expect(checkbox("Imported")).toBeChecked();
    expect(checkbox("Created")).not.toBeChecked();
    await user.click(checkbox("Imported"));
    expect(chart()).toHaveTextContent(/Select a source/);
  } finally {
    window.localStorage.removeItem("sp:metrics:velocity:pr-sources");
  }
});
