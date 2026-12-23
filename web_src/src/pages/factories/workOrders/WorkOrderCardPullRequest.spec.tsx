import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import type { ComponentProps } from "react";
import { describe, expect, it, vi, beforeEach } from "bun:test";

import type {
  FactoriesFactory,
  FactoriesFactoryLine,
  FactoriesFactoryPullRequest,
  FactoriesWorkOrder,
  FactoriesWorkOrderCheckScore,
  FactoriesWorkOrderSummary,
} from "@/api-client";

import { buildWorkOrderListEntry } from "../lib/workOrderListModel";
import { WorkOrderCard } from "./WorkOrderCard";

const factory: FactoriesFactory = { id: "factory-1", name: "Refunds", key: "RF" };

const waitingOrder: FactoriesWorkOrder = {
  id: "wo-waiting",
  number: "12",
  title: "Ship refund retries",
  state: "STATE_OPEN",
  createdAt: "2024-06-01T00:00:00Z",
  updatedAt: "2024-06-02T00:00:00Z",
  statusNotes: [{ key: "pr-closure", headline: "Waiting for user review", body: "Tag the agent." }],
  lineDispatches: [],
  assignees: [],
};

const cardProps = {
  organizationId: "org-1",
  factoryKey: "RF",
  factoryLines: [{ id: "line-a", name: "hotfix" }] as FactoriesFactoryLine[],
  canDispatch: true,
  canAssign: true,
  dispatchingOrderIds: new Set<string>(),
  isAssigneesSaving: false,
  onDispatch: vi.fn(),
  onAssigneesSave: vi.fn(),
  onOpen: vi.fn(),
};

const experimentalFeatureHas = { current: (_id: string) => true };

vi.mock("@/hooks/useExperimentalFeature", () => ({
  useExperimentalFeature: () => ({
    has: (id: string) => experimentalFeatureHas.current(id),
    enabledExperimentalFeatures: [],
    isLoading: false,
  }),
}));

beforeEach(() => {
  experimentalFeatureHas.current = () => true;
});

const openPullRequest: FactoriesFactoryPullRequest = {
  id: "pr-2323",
  workOrderId: "wo-waiting",
  number: "2323",
  url: "https://github.com/acme/payments/pull/2323",
  title: "Ship refund retries",
  state: "STATE_OPEN",
};

function renderCard(props: Partial<ComponentProps<typeof WorkOrderCard>> = {}) {
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <MemoryRouter>
        <WorkOrderCard entry={buildWorkOrderListEntry(waitingOrder, factory)} {...cardProps} {...props} />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

function entryWithScores(checkScores: FactoriesWorkOrderCheckScore[]) {
  return buildWorkOrderListEntry({ ...waitingOrder, checkScores } as FactoriesWorkOrderSummary, factory);
}

describe("WorkOrderCard pull request pill", () => {
  it("shows labels on workspace cards when enabled", () => {
    const entry = buildWorkOrderListEntry({ ...waitingOrder, labels: [{ name: "Security" }] }, factory);
    renderCard({ entry });
    expect(screen.getByRole("group", { name: "Task labels" })).toHaveTextContent("Security");
  });

  it("keeps labels off the public board even with cached workspace data", () => {
    const entry = buildWorkOrderListEntry({ ...waitingOrder, labels: [{ name: "Security" }] }, factory);
    renderCard({ entry, interactive: false });
    expect(screen.queryByRole("group", { name: "Task labels" })).not.toBeInTheDocument();
  });

  it("omits task labels when the feature is disabled", () => {
    experimentalFeatureHas.current = () => false;
    const entry = buildWorkOrderListEntry({ ...waitingOrder, labels: [{ name: "Security" }] }, factory);
    renderCard({ entry });
    expect(screen.getByText(waitingOrder.title!)).toBeInTheDocument();
    expect(screen.queryByText("Security")).not.toBeInTheDocument();
    expect(screen.queryByTitle("Security")).not.toBeInTheDocument();
  });

  it("shows Review plus the number and hides Waiting for user review", () => {
    renderCard({ pullRequests: [openPullRequest] });

    const pill = screen.getByRole("link", { name: "Review pull request #2323." });
    expect(pill).toHaveTextContent("Review #2323");
    expect(pill).toHaveAttribute("href", "https://github.com/acme/payments/pull/2323");
    expect(screen.queryByText("Waiting for user review")).not.toBeInTheDocument();
  });

  it("shows a Mergeable pill next to an open Review pill", () => {
    renderCard({ pullRequests: [{ ...openPullRequest, mergeable: true }] });

    expect(screen.getByRole("link", { name: "Review pull request #2323." })).toBeInTheDocument();
    expect(screen.getByTestId("work-order-mergeable-chip")).toHaveTextContent("Mergeable");
  });

  it("keeps Waiting for user review when the pull request is closed", () => {
    renderCard({
      pullRequests: [{ ...openPullRequest, id: "pr-closed", state: "STATE_CLOSED" }],
    });

    expect(screen.getByRole("link", { name: "Closed pull request #2323." })).toBeInTheDocument();
    expect(screen.getByText("Waiting for user review")).toBeInTheDocument();
  });

  it("does not show an attention badge when idle waiting has a pull request", () => {
    const idleOrder = { ...waitingOrder, id: "wo-idle", statusNotes: [] };
    renderCard({
      entry: buildWorkOrderListEntry(idleOrder, factory),
      pullRequests: [{ ...openPullRequest, workOrderId: "wo-idle" }],
    });

    expect(screen.getByRole("link", { name: "Review pull request #2323." })).toBeInTheDocument();
    expect(screen.queryByText("Needs attention")).not.toBeInTheDocument();
  });

  it("shows the completed check-wait title after checks pass", () => {
    renderCard({
      checksPassedOrderIds: new Set(["wo-waiting"]),
      checksPassedLabels: new Map([
        ["wo-waiting", "Checks passed on [2e46445](https://github.com/acme/app/commit/2e46445)"],
      ]),
    });

    expect(screen.getByText(/Checks passed on/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "2e46445" })).toHaveAttribute(
      "href",
      "https://github.com/acme/app/commit/2e46445",
    );
    expect(screen.queryByText("Status checks passed")).not.toBeInTheDocument();
  });

  it("shows the check-fix activity on the card while the fixer runs", () => {
    renderCard({
      addressingFeedbackOrderIds: new Set(["wo-waiting"]),
      addressingFeedbackLabels: new Map([
        ["wo-waiting", "Fixing failed checks on [d8b80c2](https://github.com/acme/app/commit/d8b80c2)"],
      ]),
    });

    expect(screen.getByText(/Fixing failed checks on/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "d8b80c2" })).toHaveAttribute(
      "href",
      "https://github.com/acme/app/commit/d8b80c2",
    );
    expect(screen.queryByText("Addressing PR comments")).not.toBeInTheDocument();
    expect(screen.queryByText("Waiting for user review")).not.toBeInTheDocument();
  });

  it("keeps the checks-passed title next to the pull request pill", () => {
    renderCard({
      pullRequests: [openPullRequest],
      checksPassedOrderIds: new Set(["wo-waiting"]),
      checksPassedLabels: new Map([
        ["wo-waiting", "Checks passed on [2e46445](https://github.com/acme/app/commit/2e46445)"],
      ]),
    });

    expect(screen.getByRole("link", { name: "Review pull request #2323." })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "2e46445" })).toHaveAttribute(
      "href",
      "https://github.com/acme/app/commit/2e46445",
    );
    expect(screen.queryByText("Waiting for user review")).not.toBeInTheDocument();
  });

  it("names extra attached pull requests with a count", () => {
    renderCard({
      pullRequests: [
        openPullRequest,
        {
          id: "pr-1801",
          workOrderId: "wo-waiting",
          number: "1801",
          url: "https://github.com/acme/payments/pull/1801",
          state: "STATE_CLOSED",
        },
      ],
    });

    expect(screen.getByRole("link", { name: "Review pull request #2323. 1 more pull request." })).toHaveTextContent(
      "Review #2323 +1",
    );
  });

  it("hides the Mergeable chip when the pull request merge flag is off", () => {
    experimentalFeatureHas.current = () => false;
    renderCard({ pullRequests: [{ ...openPullRequest, mergeable: true }] });

    expect(screen.queryByTestId("work-order-mergeable-chip")).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Review pull request #2323." })).toBeInTheDocument();
  });

  it("shows Status checks passed when the pull request is mergeable but the flag is off", () => {
    experimentalFeatureHas.current = () => false;
    renderCard({
      pullRequests: [{ ...openPullRequest, mergeable: true }],
      checksPassedOrderIds: new Set(["wo-waiting"]),
      checksPassedLabels: new Map([
        ["wo-waiting", "Checks passed on [2e46445](https://github.com/acme/app/commit/2e46445)"],
      ]),
    });

    expect(screen.getByRole("link", { name: "Review pull request #2323." })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "2e46445" })).toHaveAttribute(
      "href",
      "https://github.com/acme/app/commit/2e46445",
    );
    expect(screen.queryByTestId("work-order-mergeable-chip")).not.toBeInTheDocument();
  });

  it("hides Mergeable and shows Status checks passed when a merge confidence check is critical", () => {
    renderCard({
      entry: entryWithScores([{ key: "risk-review", name: "Blast radius", score: 4, maxScore: 5 }]),
      pullRequests: [{ ...openPullRequest, mergeable: true }],
      checksPassedOrderIds: new Set(["wo-waiting"]),
    });

    expect(screen.getByRole("link", { name: "Review pull request #2323." })).toBeInTheDocument();
    expect(screen.queryByTestId("work-order-mergeable-chip")).not.toBeInTheDocument();
    expect(screen.getByText("Status checks passed")).toBeInTheDocument();
  });

  it("keeps Mergeable when merge confidence scores are caution", () => {
    renderCard({
      entry: entryWithScores([
        { key: "risk-review", name: "Blast radius", score: 3, maxScore: 5 },
        { key: "performance-review", name: "Performance", score: 3, maxScore: 5 },
      ]),
      pullRequests: [{ ...openPullRequest, mergeable: true }],
      checksPassedOrderIds: new Set(["wo-waiting"]),
    });

    expect(screen.getByTestId("work-order-mergeable-chip")).toHaveTextContent("Mergeable");
    expect(screen.queryByText("Status checks passed")).not.toBeInTheDocument();
  });

  it("keeps Mergeable when no scored merge confidence metric exists", () => {
    renderCard({
      entry: entryWithScores([
        { key: "planning-review", name: "Planning", score: 1, maxScore: 5 },
        { key: "security-review", name: "Security" },
      ]),
      pullRequests: [{ ...openPullRequest, mergeable: true }],
    });

    expect(screen.getByTestId("work-order-mergeable-chip")).toHaveTextContent("Mergeable");
  });

  it("uses merge confidence checks from the prop when the lines board passes them", () => {
    renderCard({
      entry: entryWithScores([{ key: "risk-review", name: "Blast radius", score: 1, maxScore: 5 }]),
      mergeConfidence: {
        score: 2,
        maxScore: 5,
        checks: [{ key: "security-review", name: "Security", score: 2, maxScore: 5 }],
      },
      pullRequests: [{ ...openPullRequest, mergeable: true }],
    });

    expect(screen.queryByTestId("work-order-mergeable-chip")).not.toBeInTheDocument();
  });
});
