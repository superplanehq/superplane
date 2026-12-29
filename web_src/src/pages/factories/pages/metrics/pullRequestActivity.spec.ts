import { expect, it } from "bun:test";
import { offsetDay } from "./metricsReport";
import { pullRequestActivity } from "./pullRequestActivity";

it("keeps the PR opening cohort separate from the trailing seven days of merges", () => {
  const date = new Date().toISOString().slice(0, 10);
  const tomorrow = offsetDay(date, 1);
  const previous = offsetDay(date, -10);
  const period = {
    days: [{ date }, { date: tomorrow }],
    prActivity: {
      created: [{ opened: date, merged: tomorrow, mergeMinutes: 30 }],
      github: [
        { opened: previous, merged: offsetDay(date, -7), mergeMinutes: 800 },
        { opened: previous, merged: offsetDay(date, -6), mergeMinutes: 90 },
        { opened: date, merged: date, mergeMinutes: 10 },
        { opened: date },
        { opened: date, closed: true },
      ],
    },
  };
  const activity = pullRequestActivity(period, ["created", "github"]);
  expect(activity.totals).toMatchObject({ total: 4, open: 1, merged: 2, closed: 1, duration: 20 });
  expect(activity.days[0].bar).toEqual({ open: 0, merged: 1, closed: 0, github: 1 });
  expect(activity.days[0]).toMatchObject({ mergeTime: 50, merges: 2 });
  expect(activity.days[1]).toMatchObject({ total: 0, mergeTime: 20, merges: 2 });
});
