import { expect, it } from "bun:test";
import { buildTaskFlow, focusFor, headingFor } from "./taskFlow";

const taskColumns = [
  { key: "backlog", name: "Backlog" },
  { key: "custom", name: "Check changes" },
  { key: "verify", name: "Review" },
];

it("counts arrivals but averages only departures, including tasks that skip columns", () => {
  const totals = {
    createdTasks: { total: 5, completed: 2, archived: 1, draft: 1, open: 1 },
    taskFlow: {
      timedClosures: 2,
      totalCloseSeconds: 600,
      visits: [
        { columnKey: "backlog", tasks: 4, draft: 1, timedTasks: 3, totalSeconds: 360 },
        { columnKey: "custom", tasks: 2 },
        { columnKey: "verify", tasks: 3, open: 1, timedTasks: 2, totalSeconds: 360 },
      ],
      transitions: [
        { toColumn: "verify", tasks: 1 },
        { toColumn: "backlog", tasks: 4 },
        { fromColumn: "backlog", outcome: "draft", tasks: 1 },
        { fromColumn: "backlog", outcome: "archived", tasks: 1, timedTasks: 1, totalSeconds: 240 },
        { fromColumn: "backlog", toColumn: "custom", tasks: 2, timedTasks: 2, totalSeconds: 120 },
        { fromColumn: "custom", toColumn: "verify", tasks: 2 },
        { fromColumn: "verify", outcome: "open", tasks: 1 },
        { fromColumn: "verify", outcome: "completed", tasks: 2, timedTasks: 2, totalSeconds: 360 },
      ],
    },
  };
  const graph = buildTaskFlow({ taskColumns, totals }, "Total")!;
  const headers = graph.nodes.map((node) => headingFor(node)).filter(Boolean);
  expect(headers).toContainEqual(expect.objectContaining({ title: "Backlog", count: 4, draft: 1, value: "2m" }));
  expect(headers).toContainEqual(expect.objectContaining({ title: "Check changes", count: 2, value: "—" }));
  expect(headers).toContainEqual(expect.objectContaining({ title: "Review", count: 3, open: 1, value: "3m" }));
  expect(headers).toContainEqual(expect.objectContaining({ title: "Done", count: 2, value: "5m" }));
  expect(
    graph.nodes
      .filter((n) => n.kind === "outcome")
      .map((n) => n.name)
      .sort(),
  ).toEqual(["Archived", "Completed"]);
});

it("traces only the selected source through shared columns and skipped stages", () => {
  const sources = [
    {
      name: "Alerts",
      totals: {
        createdTasks: { total: 4, archived: 1, open: 1, completed: 2 },
        taskFlow: {
          visits: [
            { columnKey: "backlog", tasks: 4 },
            { columnKey: "verify", tasks: 3, open: 1 },
          ],
          transitions: [
            { toColumn: "backlog", tasks: 4 },
            { fromColumn: "backlog", outcome: "archived", tasks: 1 },
            { fromColumn: "backlog", toColumn: "verify", tasks: 3 },
            { fromColumn: "verify", outcome: "open", tasks: 1 },
            { fromColumn: "verify", outcome: "completed", tasks: 2 },
          ],
        },
      },
    },
    {
      name: "Issues",
      totals: {
        createdTasks: { total: 1, prClosed: 1 },
        taskFlow: {
          visits: [
            { columnKey: "custom", tasks: 1 },
            { columnKey: "verify", tasks: 1 },
          ],
          transitions: [
            { toColumn: "custom", tasks: 1 },
            { fromColumn: "custom", toColumn: "verify", tasks: 1 },
            { fromColumn: "verify", outcome: "rejected", tasks: 1 },
          ],
        },
      },
    },
  ];
  const graph = buildTaskFlow({ taskColumns, sources, totals: { createdTasks: { total: 5 } } }, "Sources")!;
  const alerts = graph.nodes.find((n) => n.name === "Alerts")!.entry!;
  const focus = focusFor(graph, alerts);
  const counts = Object.fromEntries(
    graph.nodes.map((n, i) => [n.name, focus.nodes[i]]).filter((_, i) => graph.nodes[i].kind !== "bridge"),
  );
  expect(counts).toMatchObject({
    Alerts: 4,
    Issues: 0,
    Backlog: 4,
    "Check changes": 0,
    Review: 3,
    Completed: 2,
    Rejected: 0,
    Archived: 1,
  });
  expect(headingFor(graph.nodes.find((n) => n.kind === "column" && n.name === "Review")!, alerts)?.open).toBe(1);
});

it("keeps a draft in its column and traces each label separately when a task has two labels", () => {
  const totals = {
    createdTasks: { total: 1, draft: 1, overlappingLabels: true },
    taskFlow: {
      visits: [{ columnKey: "backlog", tasks: 1, draft: 1 }],
      transitions: [
        { toColumn: "backlog", tasks: 1 },
        { fromColumn: "backlog", outcome: "draft", tasks: 1 },
      ],
    },
  };
  const period = {
    taskColumns,
    totals,
    labels: [
      { name: "bug", totals },
      { name: "security", totals },
    ],
  };
  const graph = buildTaskFlow(period, "Labels")!;
  expect(graph.summary.draft).toBe(2);
  expect(graph.links.every((link) => link.to === "Backlog")).toBe(true);
  expect(headingFor(graph.nodes[0])?.value).toBe("2 assignments");
  expect(focusFor(graph, graph.nodes[0].entry!).entry.summary.draft).toBe(1);
  expect(buildTaskFlow(period, "Total")?.summary.draft).toBe(1);
});

it("keeps direct arrivals from other sources out of a highlighted path", () => {
  const sources = ["Issues", "Pull requests", "Review requests"].map((name, i) => {
    const key = i === 0 ? "backlog" : "verify";
    const tasks = i + 1;
    return {
      name,
      totals: {
        createdTasks: { total: tasks, open: tasks },
        taskFlow: {
          visits: [{ columnKey: key, tasks, open: tasks }],
          transitions: [
            { toColumn: key, tasks },
            { fromColumn: key, outcome: "open", tasks },
          ],
        },
      },
    };
  });
  const graph = buildTaskFlow({ taskColumns, sources, totals: { createdTasks: { total: 6 } } }, "Sources")!;
  const selected = graph.nodes.find((n) => n.name === "Pull requests")!.entry!;
  const counts = focusFor(graph, selected).nodes;
  const columns = graph.nodes.flatMap((n, i) => (n.kind === "column" ? [[n.name, counts[i]]] : []));
  expect(columns).toEqual([
    ["Backlog", 0],
    ["Review", 2],
  ]);
});

it("keeps the board order and zero counts when all five tasks stop in Backlog", () => {
  const board = [...taskColumns, { key: "done", name: "Delivered" }];
  const totals = {
    createdTasks: { total: 5, draft: 5 },
    taskFlow: {
      visits: [{ columnKey: "backlog", tasks: 5, draft: 5 }],
      transitions: [
        { toColumn: "backlog", tasks: 5 },
        { fromColumn: "backlog", outcome: "draft", tasks: 5 },
      ],
    },
  };
  const graph = buildTaskFlow({ taskColumns: board, totals }, "Total")!;
  expect(
    graph.headers.slice(1).map((node) => {
      const header = headingFor(node)!;
      return [header.title, header.count, header.value];
    }),
  ).toEqual([
    ["Backlog", 5, "—"],
    ["Check changes", 0, "—"],
    ["Review", 0, "—"],
    ["Delivered", 0, "—"],
  ]);
  expect(graph.links.map((link) => [link.to, link.value])).toEqual([["Backlog", 5]]);
});

it("keeps visits and timing samples when a return or a board reorder hides a path", () => {
  const sources = [
    {
      name: "Issues",
      totals: {
        createdTasks: { total: 1, draft: 1 },
        taskFlow: {
          visits: [
            { columnKey: "backlog", tasks: 1, draft: 1, timedTasks: 1, totalSeconds: 60 },
            { columnKey: "custom", tasks: 1, timedTasks: 1, totalSeconds: 600 },
          ],
          transitions: [
            { toColumn: "backlog", tasks: 1 },
            { fromColumn: "backlog", outcome: "draft", tasks: 1 },
          ],
        },
      },
    },
    {
      name: "Alerts",
      totals: {
        createdTasks: { total: 2, completed: 2 },
        taskFlow: {
          visits: [
            { columnKey: "verify", tasks: 2 },
            { columnKey: "custom", tasks: 2, timedTasks: 1, totalSeconds: 120 },
          ],
        },
      },
    },
  ];
  const graph = buildTaskFlow({ taskColumns, sources }, "Sources")!;
  const issues = graph.nodes.find((node) => node.name === "Issues")!.entry!;
  const custom = graph.headers.find((node) => node.id === "custom")!;
  expect(headingFor(custom)).toMatchObject({ count: 3, timedTasks: 2, value: "6m" });
  expect(headingFor(custom, issues)).toMatchObject({ count: 1, timedTasks: 1, value: "10m" });
  expect(headingFor(graph.headers[1])).toMatchObject({ count: 1, draft: 1, value: "1m" });
  expect(graph.summary).toMatchObject({ total: 3, completed: 2, paths: 1 });
  expect(graph.nodes.map((node) => node.name)).toEqual(["Issues", "Backlog"]);
});
