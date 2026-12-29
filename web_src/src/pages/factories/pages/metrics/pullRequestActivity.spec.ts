import { expect, it } from "bun:test";
import { offsetDay } from "./metricsReport";
import { pullRequestActivity } from "./pullRequestActivity";

it("counts PRs merged before import but excludes them from both merge time medians", () => {
  const date = new Date().toISOString().slice(0, 10);
  const tomorrow = offsetDay(date, 1);
  const previous = offsetDay(date, -10);
  const period = {
    days: [{ date }, { date: tomorrow }],
    prActivity: {
      created: [{ opened: date, merged: tomorrow, mergeMinutes: 30 }],
      imported: [
        { opened: date, merged: date },
        { opened: date, merged: tomorrow, mergeMinutes: 0 },
      ],
      github: [
        { opened: previous, merged: offsetDay(date, -7), mergeMinutes: 800 },
        { opened: previous, merged: offsetDay(date, -6), mergeMinutes: 90 },
        { opened: date, merged: date, mergeMinutes: 10 },
        { opened: date },
        { opened: date, closed: true },
      ],
    },
  };
  const activity = pullRequestActivity(period, ["created", "imported", "github"]);
  expect(activity.bySource.github).toMatchObject({ total: 3, open: 1, merged: 1, closed: 1, duration: 10 });
  expect(activity.bySource.imported).toMatchObject({ total: 2, merged: 2, duration: 0 });
  expect(activity.days[0].bar).toEqual({ open: 0, merged: 3, closed: 0, github: 1 });
  expect(activity.days[0]).toMatchObject({ mergeTime: 50, merges: 2 });
  expect(activity.days[1]).toMatchObject({ mergeTime: 10, merges: 3 });
});
