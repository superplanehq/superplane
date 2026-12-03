import { fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, mock } from "bun:test";
import type { ReactNode } from "react";

mock.module("@/hooks/useStageRunDesign", () => ({ useStageRunDesign: () => false }));

import type { FactoriesFactoryPullRequest, FactoriesWorkOrderCheck } from "@/api-client";

import { TooltipProvider } from "@/ui/tooltip";

import { OPEN_WORK_ORDER } from "../../../__fixtures__/factoryPageResponses";
import { splitRunFixtureForWorkOrder } from "../splitRunMocks";
import { outcomeSummary } from "./automationsViewModel";
import { ConsoleSummaryPanel } from "./ConsoleSummaryPanel";
import { TaskRunsContext, type TaskRunsValue } from "../taskRuns/taskRunsContext";

const STAGE_BOARD: TaskRunsValue = {
  organizationId: "org-1",
  factoryId: "factory-1",
  runs: [],
  loadFailed: false,
  refreshing: false,
  canRetry: false,
  openRun: () => {},
  runDetailsHref: () => undefined,
  refresh: async () => {},
};

const pullRequest: FactoriesFactoryPullRequest = {
  id: "pr-482",
  workOrderId: OPEN_WORK_ORDER.id,
  number: "482",
  url: "https://github.com/acme/payments/pull/482",
  title: "Fix duplicate refund on retry",
  state: "STATE_OPEN",
  mergeable: true,
};

function check(key: string, score?: number): FactoriesWorkOrderCheck {
  return { id: key, key, name: key, score, maxScore: 5 };
}

function renderPanel(checks: FactoriesWorkOrderCheck[], pr = pullRequest) {
  const fixture = splitRunFixtureForWorkOrder(OPEN_WORK_ORDER, { checks, demoArtifacts: false });
  render(<ConsoleSummaryPanel fixture={fixture} outcome={outcomeSummary(fixture)} stages={[]} pullRequests={[pr]} />);
}

describe("ConsoleSummaryPanel start time", () => {
  it("announces the start time with the person who started the task on the stage board", () => {
    const fixture = {
      ...splitRunFixtureForWorkOrder(OPEN_WORK_ORDER, { demoArtifacts: false }),
      startedLabel: "Started 14:20",
      startedBy: { id: "user-1", name: "Ada Lovelace", initials: "AL" },
      autoStarted: false,
    };
    render(
      <TaskRunsContext.Provider value={STAGE_BOARD}>
        <TooltipProvider>
          <ConsoleSummaryPanel fixture={fixture} outcome={outcomeSummary(fixture)} stages={[]} />
        </TooltipProvider>
      </TaskRunsContext.Provider>,
    );

    expect(screen.getByRole("img", { name: "14:20, started by Ada Lovelace" })).toBeInTheDocument();
  });
});

describe("ConsoleSummaryPanel empty assessments", () => {
  it("shows failure without scores", () => {
    renderPanel([], {
      ...pullRequest,
      currentRevision: { id: "current-revision" },
      activities: [
        {
          title: "Merge confidence",
          revision: { id: "current-revision" },
          run: { id: "failed-run", canvasId: "merge-app", result: "RESULT_FAILED" },
        },
      ],
    });
    expect(screen.getByText(/Assessment failed/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Merge confidence" })).not.toBeInTheDocument();
  });
  for (const scenario of ["stale revision", "newer assessment", "unrelated automation"]) {
    it(`does not show an empty failure for ${scenario}`, () => {
      renderPanel([], {
        ...pullRequest,
        currentRevision: { id: "current-revision" },
        activities: [
          {
            title: scenario === "unrelated automation" ? "Visual Evidence" : "Merge confidence",
            revision: { id: scenario === "stale revision" ? "old-revision" : "current-revision" },
            run: {
              id: "failed-run",
              canvasId: "merge-app",
              result: "RESULT_FAILED",
              createdAt: "2026-11-13T10:00:00Z",
            },
          },
          ...(scenario === "newer assessment"
            ? [
                {
                  title: "Merge confidence",
                  revision: { id: "current-revision" },
                  run: {
                    id: "new-run",
                    canvasId: "merge-app",
                    result: "RESULT_UNKNOWN" as const,
                    createdAt: "2026-11-13T10:01:00Z",
                  },
                },
              ]
            : []),
        ],
      });
      expect(screen.queryByText(/Assessment failed/)).not.toBeInTheDocument();
    });
  }
});

describe("ConsoleSummaryPanel mergeable chip", () => {
  it("hides Mergeable when a scored merge confidence metric is critical", () => {
    renderPanel([check("risk-review", 4), check("security-review", 5)]);

    expect(screen.getByRole("link", { name: "Review pull request #482." })).toBeInTheDocument();
    expect(screen.queryByTestId("work-order-mergeable-chip")).not.toBeInTheDocument();
  });

  it("shows Mergeable when scores are caution and other checks do not count", () => {
    renderPanel([check("risk-review", 3), check("performance-review", 3), check("planning-review", 1)]);

    expect(screen.getByTestId("work-order-mergeable-chip")).toHaveTextContent("Mergeable");
  });

  it("shows Mergeable when a higher-is-better metric has no score", () => {
    renderPanel([check("security-review"), check("performance-review"), check("reversibility-review")]);

    expect(screen.getByTestId("work-order-mergeable-chip")).toHaveTextContent("Mergeable");
  });
});

describe("ConsoleSummaryPanel pull requests in several repositories", () => {
  const paymentsPullRequest = { ...pullRequest, repository: "acme/payments" };
  const docsPullRequest: FactoriesFactoryPullRequest = {
    id: "pr-5",
    workOrderId: OPEN_WORK_ORDER.id,
    repository: "acme/docs",
    number: "5",
    url: "https://github.com/acme/docs/pull/5",
    title: "Add AGENTS.md",
    state: "STATE_OPEN",
  };

  function renderTwoRepositoryPanel(panelReview?: ReactNode) {
    const pullRequests = [paymentsPullRequest, docsPullRequest];
    const fixture = splitRunFixtureForWorkOrder({ ...OPEN_WORK_ORDER, pullRequests }, { demoArtifacts: false });
    render(
      <ConsoleSummaryPanel
        fixture={fixture}
        outcome={outcomeSummary(fixture)}
        stages={[]}
        pullRequests={pullRequests}
        panelReview={panelReview}
      />,
    );
  }

  it("does not list again the pull requests that the review strip shows", () => {
    renderTwoRepositoryPanel(<div>Review strip</div>);

    expect(screen.queryByTestId("redesign-console-pull-requests")).not.toBeInTheDocument();
  });

  it("hides Mergeable only on the pull request whose repository has a critical check", () => {
    const pullRequests = [
      { ...paymentsPullRequest, mergeable: true },
      { ...docsPullRequest, mergeable: true },
    ];
    const checks = [
      { ...check("risk-review", 4), id: "payments-risk", repository: "acme/payments" },
      { ...check("risk-review", 1), id: "docs-risk", repository: "acme/docs" },
    ];
    const fixture = splitRunFixtureForWorkOrder(OPEN_WORK_ORDER, { checks, demoArtifacts: false });
    render(
      <ConsoleSummaryPanel
        fixture={fixture}
        outcome={outcomeSummary(fixture)}
        stages={[]}
        pullRequests={pullRequests}
      />,
    );

    const chips = screen.getAllByTestId("work-order-mergeable-chip");
    expect(chips).toHaveLength(1);
    expect(screen.getByText("acme/docs #5").parentElement).toContainElement(chips[0]!);
  });

  it("names the repository of each listed pull request", () => {
    renderTwoRepositoryPanel();

    const section = within(screen.getByTestId("redesign-console-pull-requests"));
    expect(section.getByText("acme/payments #482")).toBeInTheDocument();
    expect(section.getByText("acme/docs #5")).toBeInTheDocument();
  });

  it("gives each reviewed repository its own merge confidence section on the stage board", () => {
    const pullRequests = [paymentsPullRequest, docsPullRequest];
    const checks = [
      {
        ...check("risk-review", 4),
        id: "payments-risk",
        repository: "acme/payments",
        level: "LEVEL_CRITICAL" as const,
      },
      { ...check("risk-review", 1), id: "docs-risk", repository: "acme/docs", level: "LEVEL_POSITIVE" as const },
    ];
    const fixture = splitRunFixtureForWorkOrder({ ...OPEN_WORK_ORDER, pullRequests }, { checks, demoArtifacts: false });
    render(
      <TaskRunsContext.Provider value={STAGE_BOARD}>
        <ConsoleSummaryPanel
          fixture={fixture}
          outcome={outcomeSummary(fixture)}
          stages={[]}
          pullRequests={pullRequests}
          panelReview={<div>Review strip</div>}
        />
      </TaskRunsContext.Provider>,
    );

    const sections = within(screen.getByTestId("redesign-console-review-confidence")).getAllByRole("button", {
      name: "Merge confidence",
    });
    expect(sections).toHaveLength(2);
    expect(sections[0]).toHaveAccessibleDescription("acme/payments #482 · 1 check needs review");
    expect(sections[1]).toHaveAccessibleDescription("acme/docs #5 · All checks passed");

    fireEvent.click(sections[1]!);
    expect(within(screen.getByTestId("split-run-check-docs-risk")).getByRole("img", { name: "Passed" })).toBeVisible();
    expect(screen.queryByTestId("split-run-check-payments-risk")).not.toBeInTheDocument();
  });
});

describe("ConsoleSummaryPanel merge confidence per pull request", () => {
  const paymentsPullRequest = { ...pullRequest, repository: "acme/payments" };
  const docsPullRequest: FactoriesFactoryPullRequest = {
    id: "pr-5",
    workOrderId: OPEN_WORK_ORDER.id,
    repository: "acme/docs",
    number: "5",
    url: "https://github.com/acme/docs/pull/5",
    title: "Add AGENTS.md",
    state: "STATE_OPEN",
  };

  function renderWith(checks: FactoriesWorkOrderCheck[], pullRequests: FactoriesFactoryPullRequest[]) {
    const fixture = splitRunFixtureForWorkOrder(OPEN_WORK_ORDER, { checks, demoArtifacts: false });
    render(
      <ConsoleSummaryPanel
        fixture={fixture}
        outcome={outcomeSummary(fixture)}
        stages={[]}
        pullRequests={pullRequests}
      />,
    );
  }

  function confidenceFor(repository: string) {
    const row = screen
      .getAllByTestId("redesign-console-pull-request-checks")
      .find((element) => element.dataset.repository === repository);
    if (!row) throw new Error(`No merge confidence for ${repository}`);
    return row;
  }

  it("starts merge confidence collapsed and toggles each repository independently", () => {
    renderWith(
      [
        { ...check("risk-review", 4), id: "payments-risk", repository: "acme/payments", level: "LEVEL_CRITICAL" },
        { ...check("risk-review", 1), id: "docs-risk", repository: "acme/docs", level: "LEVEL_POSITIVE" },
      ],
      [paymentsPullRequest, docsPullRequest],
    );

    expect(screen.queryByTestId("redesign-console-checks")).not.toBeInTheDocument();
    const payments = confidenceFor("acme/payments");
    const docs = confidenceFor("acme/docs");
    const paymentsToggle = within(payments).getByRole("button", { name: "Merge confidence" });
    const docsToggle = within(docs).getByRole("button", { name: "Merge confidence" });
    expect(paymentsToggle).toHaveAttribute("aria-expanded", "false");
    expect(docsToggle).toHaveAttribute("aria-expanded", "false");
    expect(paymentsToggle).toHaveAccessibleDescription(/1 check needs review/);
    expect(within(payments).queryByTestId("split-run-check-payments-risk")).not.toBeInTheDocument();

    fireEvent.click(paymentsToggle);
    expect(paymentsToggle).toHaveAttribute("aria-expanded", "true");
    expect(within(payments).getByTestId("split-run-check-payments-risk")).toBeInTheDocument();
    expect(within(payments).queryByTestId("split-run-check-docs-risk")).not.toBeInTheDocument();
    expect(docsToggle).toHaveAttribute("aria-expanded", "false");

    fireEvent.click(paymentsToggle);
    expect(paymentsToggle).toHaveAttribute("aria-expanded", "false");
    expect(within(payments).queryByTestId("split-run-check-payments-risk")).not.toBeInTheDocument();
  });

  it("keeps current assessments separate when repositories share an automation", () => {
    const automation = { appId: "merge-app" };
    renderWith(
      [
        {
          ...check("risk-review", 1),
          id: "payments-risk",
          repository: "acme/payments",
          level: "LEVEL_POSITIVE",
          runId: "payments-run",
          automation,
        },
        {
          ...check("security-review", 5),
          id: "payments-security",
          repository: "acme/payments",
          level: "LEVEL_POSITIVE",
          runId: "old-run",
          automation,
        },
        {
          ...check("security-review", 5),
          id: "docs-security",
          repository: "acme/docs",
          level: "LEVEL_POSITIVE",
          runId: "docs-run",
          automation,
        },
      ],
      [
        {
          ...paymentsPullRequest,
          activities: [
            {
              run: {
                id: "payments-run",
                canvasId: "merge-app",
                result: "RESULT_FAILED",
                createdAt: "2026-11-06T14:24:00Z",
              },
            },
          ],
        },
        {
          ...docsPullRequest,
          activities: [
            {
              run: {
                id: "docs-run",
                canvasId: "merge-app",
                result: "RESULT_PASSED",
                createdAt: "2026-11-06T14:25:00Z",
              },
            },
          ],
        },
      ],
    );
    const payments = confidenceFor("acme/payments");
    const docs = confidenceFor("acme/docs");
    expect(within(payments).getByText(/Assessment failed/)).toBeInTheDocument();
    expect(within(docs).getByText(/All checks passed/)).toBeInTheDocument();
    fireEvent.click(within(payments).getByRole("button", { name: "Merge confidence" }));
    expect(
      within(screen.getByTestId("split-run-check-payments-risk")).getByRole("img", { name: "Passed" }),
    ).toBeInTheDocument();
    expect(
      within(screen.getByTestId("split-run-check-payments-security")).getByRole("img", { name: "Not assessed" }),
    ).toBeInTheDocument();
  });

  it("shows a failed assessment without scores under its pull request", () => {
    const failed = { id: "payments-run", canvasId: "merge-app", result: "RESULT_FAILED" as const };
    renderWith(
      [],
      [
        { ...paymentsPullRequest, activities: [{ title: "Merge confidence", run: failed }] },
        { ...docsPullRequest, activities: [{ title: "Visual evidence", run: { ...failed, id: "docs-run" } }] },
      ],
    );

    expect(within(confidenceFor("acme/payments")).getByText(/Assessment failed/)).toBeInTheDocument();
    expect(
      screen
        .queryAllByTestId("redesign-console-pull-request-checks")
        .some((element) => element.dataset.repository === "acme/docs"),
    ).toBe(false);
    expect(screen.queryByTestId("redesign-console-checks")).not.toBeInTheDocument();
  });

  it("keeps a check without a repository in the merge confidence list when several repositories have pull requests", () => {
    renderWith(
      [
        { ...check("risk-review", 1), id: "payments-risk", repository: "acme/payments" },
        { ...check("drift-review", 1), id: "task-drift" },
      ],
      [paymentsPullRequest, docsPullRequest],
    );

    const list = screen.getByTestId("redesign-console-checks");
    fireEvent.click(within(list).getByRole("button", { name: "Merge confidence" }));
    expect(within(list).getByTestId("split-run-check-task-drift")).toBeInTheDocument();
    expect(within(list).queryByTestId("split-run-check-payments-risk")).not.toBeInTheDocument();
  });

  it("puts the checks of the only pull request under it", () => {
    renderWith(
      [check("risk-review", 1), check("security-review", 5)],
      [{ ...pullRequest, repository: "acme/payments" }],
    );

    expect(screen.queryByTestId("redesign-console-checks")).not.toBeInTheDocument();
    expect(screen.getAllByTestId("redesign-console-pull-request-checks")).toHaveLength(1);
  });
});

describe("ConsoleSummaryPanel merge confidence", () => {
  it("does not reuse scores from an older run of the same revision", async () => {
    const user = userEvent.setup();
    renderPanel(
      [
        {
          ...check("risk-review", 1),
          level: "LEVEL_POSITIVE",
          runId: "current-run",
          automation: { appId: "merge-app" },
        },
        {
          ...check("security-review", 5),
          level: "LEVEL_POSITIVE",
          runId: "old-run",
          automation: { appId: "merge-app" },
        },
      ],
      {
        ...pullRequest,
        currentRevision: { id: "current-revision" },
        activities: [
          {
            revision: { id: "current-revision" },
            run: { id: "old-run", canvasId: "merge-app", createdAt: "2026-11-06T14:22:00Z", result: "RESULT_PASSED" },
          },
          {
            revision: { id: "current-revision" },
            run: {
              id: "current-run",
              canvasId: "merge-app",
              createdAt: "2026-11-06T14:23:00Z",
              result: "RESULT_FAILED",
            },
          },
        ],
      },
    );

    expect(screen.queryByText("All checks passed")).not.toBeInTheDocument();
    expect(screen.getByText("Assessment failed")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Merge confidence" }));
    expect(
      within(screen.getByTestId("split-run-check-security-review")).getByRole("img", { name: "Not assessed" }),
    ).toBeInTheDocument();
    expect(
      within(screen.getByTestId("split-run-check-risk-review")).getByRole("img", { name: "Passed" }),
    ).toBeInTheDocument();
  });

  it("does not reuse an assessment after the pull request head changes", async () => {
    const user = userEvent.setup();
    renderPanel(
      [
        {
          ...check("security-review", 5),
          level: "LEVEL_POSITIVE",
          runId: "old-run",
          automation: { appId: "merge-app" },
        },
      ],
      {
        ...pullRequest,
        currentRevision: { id: "new-revision" },
        activities: [
          { revision: { id: "old-revision" }, run: { id: "old-run", canvasId: "merge-app", result: "RESULT_PASSED" } },
        ],
      },
    );

    expect(screen.getByText("Checks not fully assessed")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Merge confidence" }));
    expect(
      within(screen.getByTestId("split-run-check-security-review")).getByRole("img", { name: "Not assessed" }),
    ).toBeInTheDocument();
  });

  it("shows assessment failure when the first run reports only favorable scores", () => {
    renderPanel(
      [
        {
          ...check("risk-review", 1),
          level: "LEVEL_POSITIVE",
          runId: "current-run",
          automation: { appId: "merge-app" },
        },
      ],
      { ...pullRequest, activities: [{ run: { id: "current-run", canvasId: "merge-app", result: "RESULT_FAILED" } }] },
    );

    expect(screen.getByText("Assessment failed")).toBeInTheDocument();
    expect(screen.queryByText("All checks passed")).not.toBeInTheDocument();
  });

  it("shows assessment failure when the first run fails before it reports a score", () => {
    renderPanel([], {
      ...pullRequest,
      activities: [
        { title: "Merge confidence", run: { id: "current-run", canvasId: "merge-app", result: "RESULT_FAILED" } },
      ],
    });

    expect(screen.getByText("Assessment failed")).toBeInTheDocument();
  });

  it("does not show a failure from another automation when no score exists", () => {
    renderPanel([], {
      ...pullRequest,
      activities: [
        { title: "Visual evidence", run: { id: "other-run", canvasId: "other-app", result: "RESULT_FAILED" } },
      ],
    });

    expect(screen.queryByTestId("redesign-console-checks")).not.toBeInTheDocument();
  });
});
