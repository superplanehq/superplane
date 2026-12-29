import { act, render, renderHook, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterAll, beforeAll, describe, expect, it, spyOn } from "bun:test";
import { MemoryRouter } from "react-router";
import type { MeMeResponse } from "@/api-client";
import { client } from "@/api-client/client.gen";
import { FactoriesHarness } from "../__fixtures__/FactoriesHarness";
import { PRIMARY_FACTORY_ID, PRIMARY_FACTORY_KEY, defaultFactoriesFixture } from "../__fixtures__/factoryPageResponses";
import { useMetricsParams } from "./metrics/useMetricsNavigation";

describe("Workspace Metrics", () => {
  const original = client.getConfig();
  beforeAll(() => {
    client.setConfig({ baseUrl: "http://localhost" });
  });
  afterAll(() => {
    client.setConfig(original);
  });

  it("opens Metrics from the link after Velocity when the organization enables it", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        mode="app"
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/overview`}
        experimentalFeatures={["factory_metrics"]}
      />,
    );

    const metrics = await screen.findByRole("link", { name: "Metrics" });
    const links = within(screen.getByTestId("factories-sidebar-nav")).getAllByRole("link");
    expect(links[links.indexOf(screen.getByRole("link", { name: "Velocity" })) + 1]).toBe(metrics);
    await user.click(metrics);
    expect(await screen.findByRole("heading", { name: "Metrics" })).toBeVisible();
    expect(metrics).toHaveAttribute("aria-current", "page");
    expect(screen.getByRole("button", { name: "Velocity", pressed: true })).toBeVisible();
    expect(await screen.findByRole("heading", { name: "No activity in this period" })).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Last 30 days" }));
    await user.click(screen.getByRole("button", { name: "Last 7 days" }));
    expect(await screen.findByRole("button", { name: "Last 7 days" })).toBeVisible();
  });

  it("shows repository activity before the first workspace task or run", async () => {
    const user = userEvent.setup();
    const opened = new Date().toISOString().slice(0, 10);
    const current = {
      days: [{ date: opened }],
      prActivity: {
        repositories: ["acme/app", "acme/docs"],
        githubAvailable: true,
        github: [{ opened, merged: opened, mergeMinutes: 0 }],
      },
    };
    render(
      <FactoriesHarness
        mode="app"
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/metrics`}
        experimentalFeatures={["factory_metrics"]}
        factoriesFixture={{
          ...defaultFactoriesFixture,
          metricVelocityByFactoryId: { [PRIMARY_FACTORY_ID]: { current } },
        }}
      />,
    );
    expect(await screen.findByRole("region", { name: "PR activity" })).toHaveTextContent(/GitHub only · Merged\s*1/);
    const delivery = within(screen.getByRole("table", { name: "PR delivery" }));
    expect(delivery.getByRole("row", { name: /Median time to merge/ })).toHaveTextContent("<1m");
    expect(screen.queryByRole("article")).toBeNull();
    await user.hover(screen.getByRole("button", { name: "2 repos" }));
    expect(await screen.findByText("acme/app")).toBeVisible();
    expect(screen.getByText("acme/docs")).toBeVisible();
  });

  it("starts the first GitHub sync once and refreshes PRs when the worker finishes", async () => {
    const user = userEvent.setup();
    const opened = new Date().toISOString().slice(0, 10);
    const current = {
      days: [{ date: opened }],
      prActivity: { githubAvailable: true, githubIncomplete: true, githubPending: true },
    };
    const path = `/api/v1/factories/${PRIMARY_FACTORY_ID}`;
    let syncs = 0;
    let finished = false;
    const syncHistory = (response: Response, request: Request) => {
      const { pathname } = new URL(request.url);
      if (request.method === "POST" && pathname === `${path}/velocity/sync`) syncs++;
      if (!finished || pathname !== `${path}/metrics/velocity`) return response;
      const prActivity = { githubAvailable: true, github: [{ opened, merged: opened }] };
      return Response.json({ current: { days: current.days, prActivity } });
    };
    client.interceptors.response.use(syncHistory);
    try {
      render(
        <FactoriesHarness
          mode="app"
          pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/metrics`}
          experimentalFeatures={["factory_metrics"]}
          factoriesFixture={{
            ...defaultFactoriesFixture,
            metricVelocityByFactoryId: { [PRIMARY_FACTORY_ID]: { current } },
          }}
        />,
      );
      await waitFor(() => expect(syncs).toBe(1), { timeout: 5000 });
      await user.click(screen.getByRole("button", { name: "Last 30 days" }));
      await user.click(screen.getByRole("button", { name: "Last 7 days" }));
      await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent(/GitHub/));
      expect(screen.queryByRole("table", { name: "PR delivery" })).toBeNull();

      finished = true;
      const delivery = await screen.findByRole("table", { name: "PR delivery" }, { timeout: 8000 });
      expect(within(delivery).getByRole("row", { name: /Merged 0 1/ })).toBeVisible();
      expect(syncs).toBe(1);
    } finally {
      client.interceptors.response.eject(syncHistory);
    }
  }, 15_000);

  it.each([
    { phase: "during a backfill", flags: { githubBackfilling: true }, pollMs: 60_000 },
    { phase: "after a failed batch", flags: { githubPending: true, githubFailed: true }, pollMs: 300_000 },
  ])("refreshes GitHub history $phase without another sync request", async ({ flags, pollMs }) => {
    const opened = new Date().toISOString().slice(0, 10);
    const merged = { opened, merged: opened };
    const days = [{ date: opened }];
    const prActivity = { githubAvailable: true, ...flags, githubIncomplete: true, github: [merged] };
    const path = `/api/v1/factories/${PRIMARY_FACTORY_ID}`;
    let syncs = 0;
    let status = 0;
    const syncHistory = (response: Response, request: Request) => {
      const { pathname } = new URL(request.url);
      if (request.method === "POST" && pathname === `${path}/velocity/sync`) syncs++;
      if (!status || pathname !== `${path}/metrics/velocity`) return response;
      if (status !== 200) throw Object.assign(new Error("Refresh failed"), { status });
      return Response.json({ current: { days, prActivity: { githubAvailable: true, github: [merged, merged] } } });
    };
    const intervals = spyOn(globalThis, "setInterval");
    client.interceptors.response.use(syncHistory);
    try {
      render(
        <FactoriesHarness
          mode="app"
          pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/metrics`}
          experimentalFeatures={["factory_metrics"]}
          factoriesFixture={{
            ...defaultFactoriesFixture,
            metricVelocityByFactoryId: { [PRIMARY_FACTORY_ID]: { current: { days, prActivity } } },
          }}
        />,
      );
      const refresh = async (ms: number, nextStatus: number) => {
        const callback = intervals.mock.calls.find(([, interval]: readonly unknown[]) => interval === ms)?.[0];
        intervals.mockClear();
        status = nextStatus;
        if (typeof callback !== "function") throw new Error("Expected a scheduled refresh");
        await act(async () => {
          callback();
        });
      };
      expect(await screen.findByRole("row", { name: "Merged 0 1" }, { timeout: 5000 })).toBeVisible();
      await refresh(pollMs, 503);
      expect(await screen.findByRole("alert")).toBeVisible();
      expect(screen.getByRole("row", { name: "Merged 0 1" })).toBeVisible();
      await refresh(300_000, 200);
      expect(await screen.findByRole("row", { name: "Merged 0 2" })).toBeVisible();
      expect(screen.queryByRole("alert")).toBeNull();
      expect(screen.queryByRole("status")).toBeNull();
      expect(syncs).toBe(0);
    } finally {
      intervals.mockRestore();
      client.interceptors.response.eject(syncHistory);
    }
  });

  it("keeps the date and task filters across Spend, Health and Velocity", async () => {
    const user = userEvent.setup();
    const requests: URL[] = [];
    const captureMetrics = (request: Request) => {
      const url = new URL(request.url);
      if (url.pathname.includes("/metrics/")) requests.push(url);
      return request;
    };
    const today = new Date().toISOString().slice(0, 10);
    const day = {
      date: today,
      modelMicros: "1250000",
      computeMicros: "750000",
      taskCount: 1,
      taskCostMicros: "5200000",
    };
    const report = {
      current: { ...day, days: [day] },
      owners: [{ id: "alex", name: "Alex" }],
      automations: [
        { id: "scan", name: "Scan" },
        { id: "patch", name: "Patch" },
      ],
      labels: [
        { id: "Security", name: "Security" },
        { id: "Tests", name: "Tests" },
      ],
    };
    const totals = { finishedRuns: 4, failedRuns: 1, failedCostMicros: "250000" };
    const health = {
      ...report,
      previous: { totals: { finishedRuns: 4, failedRuns: 3 }, runHistoryIncomplete: true },
      current: {
        totals,
        days: [{ date: today, totals }],
        automations: [
          { id: "scan", name: "Scan", finishedRuns: 3, failedRuns: 1, dailyFinished: [3], dailyFailed: [1] },
          { id: "patch", name: "Patch", finishedRuns: 1, dailyFinished: [1] },
        ],
      },
    };
    const velocityTotals = {
      createdTasks: { total: 9, completed: 3, open: 6 },
      completed: 5,
      timedTasks: 4,
      medianCycleMinutes: 45,
    };
    const velocity = {
      ...report,
      current: { hasTaskActivity: true, totals: velocityTotals, days: [{ date: today, totals: velocityTotals }] },
    };
    client.interceptors.request.use(captureMetrics);
    try {
      render(
        <FactoriesHarness
          mode="app"
          pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/metrics?view=spend&from=${today}&to=${today}&owner=alex&automation=scan&automation=patch&label=Security&label=Tests`}
          experimentalFeatures={["factory_metrics", "factory_task_labels"]}
          factoriesFixture={{
            ...defaultFactoriesFixture,
            spendByFactoryId: { [PRIMARY_FACTORY_ID]: report },
            healthByFactoryId: { [PRIMARY_FACTORY_ID]: health },
            metricVelocityByFactoryId: { [PRIMARY_FACTORY_ID]: velocity },
          }}
        />,
      );
      const spend = await screen.findByRole("article", { name: "Total spend" }, { timeout: 8000 });
      expect(spend).toHaveTextContent("$2.00");
      expect(screen.getByRole("article", { name: "Average per task" })).toHaveTextContent("$5.20");
      const params = requests.at(-1)?.searchParams;
      expect(params?.get("from")).toBe(today);
      expect(params?.get("to")).toBe(today);
      expect(params?.get("ownerIds")).toBe("alex");
      expect(params?.getAll("automationIds")).toEqual(["scan", "patch"]);
      expect(params?.getAll("labels")).toEqual(["Security", "Tests"]);
      await user.click(screen.getByRole("button", { name: "Group spend by automation" }));
      await user.click(await screen.findByRole("menuitemradio", { name: "People" }));
      await user.click(screen.getByRole("button", { name: "Remove filter Label · Tests" }));
      await waitFor(() => expect(requests.at(-1)?.searchParams.getAll("labels")).toEqual(["Security"]));
      expect(await screen.findByRole("button", { name: "Group spend by people" })).toBeVisible();
      expect(requests.some((url) => url.pathname.endsWith("/metrics/health"))).toBe(false);
      await user.click(screen.getByRole("button", { name: "Health" }));
      const successRate = await screen.findByRole("article", { name: "Run success rate" });
      expect(successRate).toHaveTextContent("75%");
      expect(successRate).toHaveTextContent("No comparison");
      expect(screen.getByRole("status")).toHaveTextContent(/run history is incomplete for the comparison period/i);
      expect(screen.getByRole("article", { name: "Spend on failed runs" })).toHaveTextContent("$0.25");
      expect(screen.queryByRole("article", { name: "Total spend" })).toBeNull();
      expect(requests.at(-1)?.pathname).toBe(`/api/v1/factories/${PRIMARY_FACTORY_ID}/metrics/health`);
      expect(requests.at(-1)?.search).toBe(requests.at(-2)?.search);
      const reliability = screen.getByRole("table", { name: "Automation reliability" });
      expect(reliability).not.toHaveTextContent("Patch");
      await user.click(screen.getByRole("button", { name: "All" }));
      expect(reliability).toHaveTextContent("Patch");
      await user.click(screen.getByRole("button", { name: "Velocity" }));
      expect(await screen.findByRole("article", { name: "Tasks completed" })).toHaveTextContent("5");
      expect(screen.getByRole("article", { name: "Median time to complete" })).toHaveTextContent("45m");
      expect(requests.at(-1)?.pathname).toBe(`/api/v1/factories/${PRIMARY_FACTORY_ID}/metrics/velocity`);
      expect(requests.at(-1)?.search).toBe(requests.at(-2)?.search);
      await user.click(screen.getByRole("button", { name: "Spend" }));
      expect(await screen.findByRole("article", { name: "Total spend" })).toHaveTextContent("$2.00");
    } finally {
      client.interceptors.request.eject(captureMetrics);
    }
  });

  it("compares Spend across incomplete run history only without an automation filter", async () => {
    const user = userEvent.setup();
    const report = {
      current: {
        modelMicros: "2000000",
        computeMicros: "2000000",
        taskCostMicros: "4000000",
        taskCount: 1,
        models: [{ id: "model", name: "Model", spendMicros: "2000000" }],
      },
      previous: {
        modelMicros: "1000000",
        computeMicros: "1000000",
        taskCostMicros: "2000000",
        taskCount: 1,
        models: [{ id: "model", name: "Model", spendMicros: "1000000" }],
        runHistoryIncomplete: true,
      },
      automations: [{ id: "scan", name: "Scan" }],
    };
    render(
      <FactoriesHarness
        mode="app"
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/metrics?view=spend&automation=scan`}
        experimentalFeatures={["factory_metrics"]}
        factoriesFixture={{ ...defaultFactoriesFixture, spendByFactoryId: { [PRIMARY_FACTORY_ID]: report } }}
      />,
    );

    const spend = await screen.findByRole("article", { name: "Total spend" }, { timeout: 8000 });
    expect(spend).toHaveTextContent("$4.00");
    expect(screen.getByRole("status")).toHaveTextContent(/run history is incomplete for the comparison period/i);
    const comparisons = () => [
      ...["Total spend", "Average per task", "Models", "Sandboxes"].map((name) =>
        screen.getByRole("article", { name }),
      ),
      screen.getByRole("list", { name: "Models ranked by spend" }),
    ];
    for (const comparison of comparisons()) expect(comparison).toHaveTextContent("No comparison");

    await user.click(screen.getByRole("button", { name: "Remove filter Automation · Scan" }));
    await waitFor(() => {
      for (const comparison of comparisons()) expect(comparison).toHaveTextContent("up 100%");
    });
  });

  it("keeps the board accessible and hides Metrics on a direct visit when disabled", async () => {
    render(<FactoriesHarness mode="app" pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/metrics`} />);

    expect(await screen.findByRole("link", { name: "Board", current: "page" })).toBeVisible();
    expect(screen.getByRole("link", { name: "Velocity" })).toBeVisible();
    expect(screen.queryByRole("link", { name: "Metrics" })).not.toBeInTheDocument();
  });

  it("hides Metrics and denies direct access to workspace members without task read permission", async () => {
    const withoutTaskRead = async (response: Response, request: Request) => {
      if (new URL(request.url).pathname !== "/api/v1/me") return response;
      const { user }: MeMeResponse = await response.json();
      const permissions = user?.permissions?.filter(
        ({ resource, action }) => resource !== "work_orders" || action !== "read",
      );
      return Response.json({ user: { ...user, permissions } });
    };
    client.interceptors.response.use(withoutTaskRead);
    try {
      render(
        <FactoriesHarness
          mode="app"
          pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/metrics`}
          experimentalFeatures={["factory_metrics"]}
        />,
      );
      expect(await screen.findByTestId("permission-denied-page")).toHaveTextContent("work_orders.read");
      expect(screen.getByRole("link", { name: "Velocity" })).toBeVisible();
      expect(screen.queryByRole("link", { name: "Metrics" })).not.toBeInTheDocument();
    } finally {
      client.interceptors.response.eject(withoutTaskRead);
    }
  });
});

it("keeps the date range when the view changes before navigation finishes", async () => {
  const { result } = renderHook(useMetricsParams, {
    wrapper: ({ children }) => <MemoryRouter initialEntries={["/?view=velocity&label=CI"]}>{children}</MemoryRouter>,
  });
  await act(async () => {
    result.current.update({ from: ["2026-12-18"], to: ["2026-12-24"] });
    result.current.update({ view: ["health"] });
  });
  expect(Object.fromEntries(result.current.params)).toEqual({
    view: "health",
    from: "2026-12-18",
    to: "2026-12-24",
    label: "CI",
  });
});
