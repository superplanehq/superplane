import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeAll, beforeEach, describe, expect, it } from "bun:test";

import type { MeMeResponse } from "@/api-client";
import { client } from "@/api-client/client.gen";

import { factoryRouteSegment, factorySettingsWorkspaceGeneralPath } from "../lib/factoryPagePaths";
import { FIRST_RUN_COPY } from "../pages/onboarding/first-run/firstRunCopy";
import { FactoriesHarness } from "./FactoriesHarness";
import { REFUND_IMPLEMENTER_APP, refundLineCanvasFixture } from "./factoryOwnedCanvasFixture";
import {
  ACME_ONBOARDING_FACTORY_ID,
  ACME_ONBOARDING_FACTORY_KEY,
  FACTORIES_ORGANIZATION_ID,
  LINE_RUN_IMPLEMENT_FAILED_ID,
  PRIMARY_FACTORY_ID,
  PRIMARY_FACTORY_KEY,
  REFUND_FACTORY,
  REFUND_FACTORY_LINES,
  defaultFactoriesFixture,
} from "./factoryPageResponses";
import { lineMetricsFactoriesFixture } from "./lineMetricsFactoriesFixture";
import {
  CONNECTED_SETUP_INTEGRATIONS,
  SETUP_ANSWERS,
  factoriesFixtureWithGithubAccess,
  factoriesFixtureWithSetupAnswers,
} from "./setupStoryFixtures";

describe("FactoriesHarness tasks", () => {
  beforeAll(() => {
    client.setConfig({ baseUrl: "http://localhost" });
  });

  it("opens Metrics from the link after Velocity when the organization enables it", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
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
    expect(await screen.findByRole("heading", { name: "No activity in this period" })).toBeVisible();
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
      automations: [{ id: "scan", name: "Scan" }],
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
        automations: [{ id: "scan", name: "Scan", ...totals, dailyFinished: [4], dailyFailed: [1] }],
      },
    };
    const velocityTotals = { started: 9, completed: 5, timedTasks: 4, medianCycleMinutes: 45 };
    const velocity = {
      ...report,
      current: { hasTaskActivity: true, totals: velocityTotals, days: [{ date: today, totals: velocityTotals }] },
    };
    client.interceptors.request.use(captureMetrics);
    try {
      render(
        <FactoriesHarness
          pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/metrics?from=${today}&to=${today}&owner=alex&automation=scan&label=Security&label=Tests`}
          experimentalFeatures={["factory_metrics", "factory_task_labels"]}
          factoriesFixture={{
            ...defaultFactoriesFixture,
            spendByFactoryId: { [PRIMARY_FACTORY_ID]: report },
            healthByFactoryId: { [PRIMARY_FACTORY_ID]: health },
            metricVelocityByFactoryId: { [PRIMARY_FACTORY_ID]: velocity },
          }}
        />,
      );
      expect(await screen.findByRole("article", { name: "Total spend" })).toHaveTextContent("$2.00");
      expect(screen.getByRole("article", { name: "Average per task" })).toHaveTextContent("$5.20");
      const params = requests.at(-1)?.searchParams;
      expect(params?.get("from")).toBe(today);
      expect(params?.get("to")).toBe(today);
      expect(params?.get("ownerIds")).toBe("alex");
      expect(params?.get("automationIds")).toBe("scan");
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
      await user.click(screen.getByRole("button", { name: "Velocity" }));
      expect(await screen.findByRole("article", { name: "Tasks completed" })).toHaveTextContent("5");
      expect(screen.getByRole("article", { name: "Median cycle time" })).toHaveTextContent("45m");
      expect(requests.at(-1)?.pathname).toBe(`/api/v1/factories/${PRIMARY_FACTORY_ID}/metrics/velocity`);
      expect(requests.at(-1)?.search).toBe(requests.at(-2)?.search);
      await user.click(screen.getByRole("button", { name: "Spend" }));
      expect(await screen.findByRole("article", { name: "Total spend" })).toHaveTextContent("$2.00");
    } finally {
      client.interceptors.request.eject(captureMetrics);
    }
  });

  it("keeps the board accessible and hides Metrics on a direct visit when disabled", async () => {
    render(<FactoriesHarness pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/metrics`} />);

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

  it("shows the Tasks board when Tasks opens from the factory sidebar", async () => {
    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/work-orders`}
        factoriesFixture={defaultFactoriesFixture}
      />,
    );

    expect(await screen.findByTestId("work-orders-header", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(screen.queryByTestId("mission-views")).not.toBeInTheDocument();
  }, 10000);

  it("serves a factory-owned canvas so app clicks do not bounce to Overview", async () => {
    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/overview`}
        factoriesFixture={defaultFactoriesFixture}
      />,
    );

    expect(await screen.findByTestId("overview-work-orders-card", {}, { timeout: 8000 })).toBeInTheDocument();

    const response = await fetch("http://localhost/api/v1/canvases/app-refund-implementer");
    const body = (await response.json()) as { canvas?: { metadata?: { factoryId?: string } } };
    expect(body.canvas?.metadata?.factoryId).toBe(PRIMARY_FACTORY_ID);
  }, 10000);

  it("keeps a canvas run view on the factory inspector page", async () => {
    const implementerAppId = REFUND_IMPLEMENTER_APP.id ?? "app-refund-implementer";
    const lineId = REFUND_FACTORY_LINES[0]?.id ?? "line-plan-and-implement";

    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/apps/${implementerAppId}?run=${LINE_RUN_IMPLEMENT_FAILED_ID}&from=lines&lineId=${lineId}`}
        factoriesFixture={defaultFactoriesFixture}
        appFixture={refundLineCanvasFixture()}
      />,
    );

    expect(await screen.findByTestId("factory-app-canvas-page", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(await screen.findByTestId("factory-app-edit", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(screen.queryByTestId("factory-app-split-run-page")).not.toBeInTheDocument();
    expect(screen.queryByTestId("factory-app-workspace-toggles")).not.toBeInTheDocument();

    const sidebar = await screen.findByTestId("factory-automation-runs-sidebar", {}, { timeout: 8000 });
    expect(screen.queryByTestId("canvas-runs-sidebar")).not.toBeInTheDocument();
    expect(within(sidebar).getByTestId("work-order-card-wo-failed-refunds")).toBeInTheDocument();
    expect(within(sidebar).getByText("Ship idempotent refund retries")).toBeInTheDocument();
  }, 15000);

  it("shows the edit workspace chrome in factory Configure", async () => {
    const implementerAppId = REFUND_IMPLEMENTER_APP.id ?? "app-refund-implementer";
    const lineId = REFUND_FACTORY_LINES[0]?.id ?? "line-plan-and-implement";

    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/apps/${implementerAppId}?configure=1&run=${LINE_RUN_IMPLEMENT_FAILED_ID}&from=lines&lineId=${lineId}`}
        factoriesFixture={defaultFactoriesFixture}
        appFixture={refundLineCanvasFixture()}
      />,
    );

    expect(await screen.findByTestId("factory-app-canvas-page", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(await screen.findByTestId("factory-app-discard", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(screen.getByTestId("factory-app-save")).toBeInTheDocument();
    expect(screen.queryByTestId("factory-app-workspace-agent")).not.toBeInTheDocument();
    expect(screen.getByTestId("factory-app-workspace-components")).toHaveAttribute("aria-pressed", "false");
    expect(screen.getByTestId("factory-app-more-options")).toBeInTheDocument();
    expect(screen.queryByTestId("building-blocks-sidebar")).not.toBeInTheDocument();
    // Header chrome can render while the workspace still shows Loading….
    // Wait for the edit session so a missing sidebar is a real absence.
    await waitFor(() => expect(document.querySelector(".sp-canvas-editing")).not.toBeNull(), { timeout: 8000 });
    expect(screen.queryByTestId("factory-automation-runs-sidebar")).not.toBeInTheDocument();
  }, 15000);

  it("opens an edit session in factory Configure", async () => {
    const implementerAppId = REFUND_IMPLEMENTER_APP.id ?? "app-refund-implementer";

    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/apps/${implementerAppId}?configure=1&from=automations`}
        factoriesFixture={defaultFactoriesFixture}
        appFixture={refundLineCanvasFixture()}
      />,
    );

    expect(await screen.findByTestId("factory-app-canvas-page", {}, { timeout: 8000 })).toBeInTheDocument();
    // `sp-canvas-editing` marks the active edit session. Without it the canvas
    // stays live, so a component click opens the run inspector and never the
    // component editor sidebar.
    await waitFor(() => expect(document.querySelector(".sp-canvas-editing")).not.toBeNull(), { timeout: 8000 });
  }, 15000);

  it("does not open the managed-agent chat from factory Configure", async () => {
    const implementerAppId = REFUND_IMPLEMENTER_APP.id ?? "app-refund-implementer";
    const lineId = REFUND_FACTORY_LINES[0]?.id ?? "line-plan-and-implement";

    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/apps/${implementerAppId}?configure=1&agent=1&run=${LINE_RUN_IMPLEMENT_FAILED_ID}&from=lines&lineId=${lineId}`}
        factoriesFixture={defaultFactoriesFixture}
        appFixture={refundLineCanvasFixture()}
      />,
    );

    expect(await screen.findByTestId("factory-app-canvas-page", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(screen.queryByTestId("factory-app-workspace-agent")).not.toBeInTheDocument();
    expect(screen.getByTestId("factory-app-workspace-components")).toBeInTheDocument();
    await waitFor(() => expect(document.querySelector(".sp-canvas-editing")).not.toBeNull(), { timeout: 8000 });
    expect(screen.queryByTestId("canvas-tool-sidebar")).not.toBeInTheDocument();
    expect(screen.queryByPlaceholderText("Describe the change to build...")).not.toBeInTheDocument();

    fireEvent.keyDown(window, { key: "b", metaKey: true });

    expect(screen.queryByTestId("canvas-tool-sidebar")).not.toBeInTheDocument();
    expect(screen.queryByPlaceholderText("Describe the change to build...")).not.toBeInTheDocument();
  }, 15000);

  it("toggles the components sidebar from the factory Configure header", async () => {
    const user = userEvent.setup();
    const implementerAppId = REFUND_IMPLEMENTER_APP.id ?? "app-refund-implementer";
    const lineId = REFUND_FACTORY_LINES[0]?.id ?? "line-plan-and-implement";

    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/apps/${implementerAppId}?configure=1&run=${LINE_RUN_IMPLEMENT_FAILED_ID}&from=lines&lineId=${lineId}`}
        factoriesFixture={defaultFactoriesFixture}
        appFixture={refundLineCanvasFixture()}
      />,
    );

    expect(await screen.findByTestId("factory-app-canvas-page", {}, { timeout: 8000 })).toBeInTheDocument();
    const componentsToggle = await screen.findByTestId("factory-app-workspace-components", {}, { timeout: 8000 });
    expect(componentsToggle).toHaveAttribute("aria-pressed", "false");
    expect(screen.queryByTestId("building-blocks-sidebar")).not.toBeInTheDocument();

    await user.click(componentsToggle);

    expect(await screen.findByTestId("building-blocks-sidebar", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(componentsToggle).toHaveAttribute("aria-pressed", "true");

    await user.click(componentsToggle);

    expect(screen.queryByTestId("building-blocks-sidebar")).not.toBeInTheDocument();
    expect(componentsToggle).toHaveAttribute("aria-pressed", "false");
  }, 15000);

  it("lets the signed-in user open workspace settings from the workspace menu", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/overview`}
        factoriesFixture={defaultFactoriesFixture}
      />,
    );

    await user.click(await screen.findByTestId("factories-workspace-switch", {}, { timeout: 8000 }));
    const settingsLink = await screen.findByTestId("factories-workspace-settings-link");
    expect(settingsLink).toHaveAttribute(
      "href",
      factorySettingsWorkspaceGeneralPath(FACTORIES_ORGANIZATION_ID, factoryRouteSegment(REFUND_FACTORY)),
    );
    expect(settingsLink).not.toHaveClass("pointer-events-none");
  }, 10000);

  it("lets the signed-in user open organization settings from the user menu", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/overview`}
        factoriesFixture={defaultFactoriesFixture}
      />,
    );

    const trigger = await screen.findByTestId("factories-sidebar-user-menu-trigger", {}, { timeout: 8000 });
    expect(screen.queryByTestId("factories-sidebar-organization-settings-link")).not.toBeInTheDocument();
    await user.click(trigger);
    const orgCog = await screen.findByTestId("factories-sidebar-organization-settings-link");
    await user.click(orgCog);
    const sidebar = await screen.findByTestId("factory-settings-sidebar", {}, { timeout: 8000 });
    expect(screen.getByTestId("factories-sidebar")).toBeInTheDocument();
    expect(within(sidebar).queryByTestId("factory-settings-back")).not.toBeInTheDocument();
    expect(within(sidebar).getByTestId("factory-settings-nav-organization-general")).toHaveAttribute(
      "aria-current",
      "page",
    );
  }, 10000);
});

describe("FactoriesHarness workspace setup", () => {
  beforeAll(() => {
    client.setConfig({ baseUrl: "http://localhost" });
  });

  beforeEach(() => {
    localStorage.clear();
  });

  it("mounts the same setup page as the app, without workspace chrome", async () => {
    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/setup`}
        factoriesFixture={defaultFactoriesFixture}
        onboardingSeed={{ pending: { workspaceId: PRIMARY_FACTORY_ID, workspaceName: "Refunds Factory" } }}
      />,
    );

    expect(await screen.findByTestId("workspace-setup", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(screen.queryByTestId("workspace-setup-cancel")).not.toBeInTheDocument();
    expect(screen.queryByTestId("factories-sidebar")).not.toBeInTheDocument();
  }, 10000);

  it("does not infer global GitHub access from an organization integration", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/setup`}
        factoriesFixture={defaultFactoriesFixture}
        onboardingSeed={{ pending: { workspaceId: PRIMARY_FACTORY_ID, workspaceName: "Refunds Factory" } }}
        orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
      />,
    );

    await user.click(await screen.findByTestId("first-run-get-started", {}, { timeout: 8000 }));
    await user.click(
      within(await screen.findByTestId("first-run-host-github", {}, { timeout: 8000 })).getByRole("button"),
    );

    expect(await screen.findByTestId("first-run-connect-github", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(screen.queryByTestId("first-run-github-connected")).not.toBeInTheDocument();
    expect(screen.queryByTestId("first-run-github-continue")).not.toBeInTheDocument();
  }, 15000);

  it("opens repository selection when GitHub is already linked", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/setup`}
        factoriesFixture={factoriesFixtureWithSetupAnswers({ initial: true })}
        onboardingSeed={{ pending: { workspaceId: PRIMARY_FACTORY_ID, workspaceName: "Refunds Factory" } }}
        orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
      />,
    );

    await user.click(await screen.findByTestId("first-run-get-started", {}, { timeout: 8000 }));
    await user.click(
      within(await screen.findByTestId("first-run-host-github", {}, { timeout: 8000 })).getByRole("button"),
    );

    expect(await screen.findByTestId("first-run-choose", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(screen.queryByTestId("first-run-connect-github")).not.toBeInTheDocument();
  }, 15000);

  it("skips installation when initial onboarding already has repository access", async () => {
    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/setup?githubConnected=1`}
        factoriesFixture={factoriesFixtureWithSetupAnswers({ initial: true })}
        onboardingSeed={{ pending: { workspaceId: PRIMARY_FACTORY_ID, workspaceName: "Refunds Factory" } }}
        orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
      />,
    );

    expect(await screen.findByTestId("first-run-choose", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(screen.queryByTestId("first-run-connect-github")).not.toBeInTheDocument();
  }, 15000);

  it("opens the repository list when the VCS step already has repository access", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/setup?step=vcs&githubConnected=1`}
        factoriesFixture={factoriesFixtureWithGithubAccess()}
        onboardingSeed={{ pending: { workspaceId: PRIMARY_FACTORY_ID, workspaceName: "Refunds Factory" } }}
        orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
      />,
    );

    await user.click(
      await screen.findByRole("button", { name: FIRST_RUN_COPY.choose.useOrganization("acme") }, { timeout: 8000 }),
    );
    expect(await screen.findByRole("option", { name: /acme\/api/ }, { timeout: 8000 })).toBeInTheDocument();
  }, 15000);

  it("restores the saved connection's repositories on a direct repo-step load", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/setup?step=repo&githubConnected=1`}
        factoriesFixture={factoriesFixtureWithSetupAnswers(SETUP_ANSWERS.vcs)}
        onboardingSeed={{ pending: { workspaceId: PRIMARY_FACTORY_ID, workspaceName: "Refunds Factory" } }}
        orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
      />,
    );

    expect(await screen.findByTestId("first-run-choose", {}, { timeout: 8000 })).toBeInTheDocument();
    await user.click(
      await screen.findByRole("button", { name: FIRST_RUN_COPY.choose.useOrganization("acme") }, { timeout: 8000 }),
    );
    expect(await screen.findByRole("option", { name: /acme\/api/ }, { timeout: 8000 })).toBeInTheDocument();
  }, 15000);

  it("opens setup after Create new workspace", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/overview`}
        factoriesFixture={defaultFactoriesFixture}
      />,
    );

    await user.click(await screen.findByTestId("factories-workspace-switch", {}, { timeout: 8000 }));
    await user.click(screen.getByTestId("factories-workspace-create"));

    expect(await screen.findByTestId("workspace-setup", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(screen.queryByText("The workspace was created without a key")).not.toBeInTheDocument();
    expect(screen.queryByTestId("factories-sidebar")).not.toBeInTheDocument();
  }, 15000);

  it("opens a connected GitHub backlog ready to scan", async () => {
    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/setup?step=issues`}
        factoriesFixture={factoriesFixtureWithSetupAnswers(SETUP_ANSWERS.repository)}
        onboardingSeed={{ pending: { workspaceId: PRIMARY_FACTORY_ID, workspaceName: "Refunds Factory" } }}
        orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
      />,
    );

    expect(await screen.findByTestId("first-run-tickets", {}, { timeout: 8000 })).toBeInTheDocument();
    const githubIssues = await screen.findByRole("button", { name: /GitHub issues/ }, { timeout: 8000 });
    expect(githubIssues).toHaveAttribute("aria-pressed", "false");
    await userEvent.setup().click(githubIssues);
    expect(screen.getByTestId("first-run-step-connect")).toHaveAttribute("data-state", "done");
    expect(screen.getByTestId("first-run-analyze-tickets")).toBeEnabled();
  }, 15000);
});

describe("FactoriesHarness Acme onboarding", () => {
  beforeAll(() => {
    client.setConfig({ baseUrl: "http://localhost" });
  });

  it("opens Acme onboarding from the switcher with an empty line board", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}`} factoriesFixture={defaultFactoriesFixture} />,
    );

    await user.click(await screen.findByTestId("factories-workspace-switch", {}, { timeout: 8000 }));
    await user.click(screen.getByTestId(`factories-workspace-option-${ACME_ONBOARDING_FACTORY_ID}`));

    expect(
      await screen.findByRole("button", { name: /Switch workspace, Acme onboarding/ }, { timeout: 8000 }),
    ).toBeInTheDocument();
    expect(await screen.findByTestId("lines-detail-page", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(screen.getByTestId("lines-column-title-backlog")).toHaveTextContent("Backlog");
    await waitFor(() => {
      expect(screen.getByTestId("lines-column-title-phase-0")).toHaveTextContent("Implement");
    });
    expect(screen.getByTestId("lines-column-title-verify")).toHaveTextContent("Verify");
    expect(screen.getByTestId("lines-column-title-done")).toHaveTextContent("Done");
    expect(screen.queryByTestId("lines-column-title-phase-1")).not.toBeInTheDocument();
    expect(screen.getByTestId("backlog-onboarding-card")).toBeInTheDocument();
    expect(screen.getByTestId("lines-backlog-column")).not.toHaveTextContent("No tasks in the backlog.");
    expect(screen.getByTestId("lines-phase-column-0")).toHaveTextContent("Nothing here.");
    expect(screen.getByTestId("lines-verify-column")).toHaveTextContent("No tasks in Verify.");
    expect(screen.getByTestId("lines-done-column")).toHaveTextContent("No tasks in Done.");
    expect(screen.queryByTestId("lines-phase-column-1")).not.toBeInTheDocument();
    expect(screen.queryAllByTestId(/^work-order-card-/)).toHaveLength(0);
  }, 15000);

  it("opens the populated Semaphore line board from the first-run Acme board", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${ACME_ONBOARDING_FACTORY_KEY}`}
        factoriesFixture={lineMetricsFactoriesFixture}
        enableOnboarding={false}
      />,
    );

    await user.click(await screen.findByTestId("factories-workspace-switch", {}, { timeout: 8000 }));
    await user.click(screen.getByTestId(`factories-workspace-option-${PRIMARY_FACTORY_ID}`));

    expect(
      await screen.findByRole("button", { name: /Switch workspace, Semaphore/ }, { timeout: 8000 }),
    ).toBeInTheDocument();
    expect(screen.getByTestId("factories-sidebar")).toBeInTheDocument();
    expect(await screen.findByTestId("lines-detail-page", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(screen.queryByTestId("workspace-setup")).not.toBeInTheDocument();
    expect((await screen.findAllByTestId(/^work-order-card-/, {}, { timeout: 8000 })).length).toBeGreaterThan(0);
  }, 15000);
});
