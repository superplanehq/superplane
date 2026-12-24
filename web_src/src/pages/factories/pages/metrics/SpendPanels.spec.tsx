import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "bun:test";
import { SpendPanels } from "./SpendPanels";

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
