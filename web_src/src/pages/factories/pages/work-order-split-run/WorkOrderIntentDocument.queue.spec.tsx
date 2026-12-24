import { MemoryRouter } from "react-router";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { TooltipProvider } from "@/ui/tooltip";
import { createWithAgentViewFromSession } from "../planningSessionView";
import { WorkOrderIntentDocument } from "./WorkOrderIntentDocument";
import { analysisChat, INTENT_DOC, IntentDocumentResizeObserver } from "./WorkOrderIntentDocument.testHelpers";

vi.mock("@/hooks/useOrgUserLookup", () => ({
  useOrgUserLookup: () => ({ resolveUser: () => null, isLoading: false }),
}));

vi.mock("@/hooks/useOrganizationBilling", () => ({
  useOrganizationBilling: () => ({
    data: {
      billingEnabled: true,
      occupiedSeats: 3,
      catalogKey: "pay_as_you_go",
      availablePlans: [
        { key: "pay_as_you_go", parallelTaskLimit: 5 },
        { key: "team", priceCents: "2000", perSeat: true, checkoutAvailable: true },
      ],
    },
  }),
}));
vi.mock("@/contexts/usePermissions", () => ({ usePermissions: () => ({ canAct: () => true }) }));

describe("queued task planning", () => {
  beforeEach(() => {
    window.localStorage.clear();
    vi.stubGlobal("ResizeObserver", IntentDocumentResizeObserver);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it.each([
    { runnerState: "pending", blockedByParallelismLimit: true, message: "Parallelism limit reached." },
    { runnerState: "pending", blockedByParallelismLimit: false, message: "Waiting for scheduling." },
    { runnerState: "queued", blockedByParallelismLimit: false, message: "Waiting for a runner." },
  ])(
    "shows queued planning without a working indicator ($runnerState, blocked=$blockedByParallelismLimit)",
    ({ runnerState, blockedByParallelismLimit, message }) => {
      const session = { state: "running", executionId: "execution-1", blockedByParallelismLimit };
      const document = (runnerState: string) => (
        <WorkOrderIntentDocument
          {...INTENT_DOC}
          artifacts={[]}
          isAnalyzing
          analysis={analysisChat({
            isAnalyzing: true,
            view: createWithAgentViewFromSession(
              { ...session, runnerState },
              { composer: "", right: { kind: "empty" }, endConfirmOpen: false },
            ),
          })}
        />
      );
      const queryClient = new QueryClient();
      const rendered = render(document(runnerState), {
        wrapper: ({ children }) => (
          <QueryClientProvider client={queryClient}>
            <TooltipProvider>
              <MemoryRouter>{children}</MemoryRouter>
            </TooltipProvider>
          </QueryClientProvider>
        ),
      });

      const queue = screen.getByRole("status", { name: "Queued for planning" });
      expect(queue).toHaveTextContent(message);
      expect(Boolean(screen.queryByRole("button", { name: "Increase task capacity" }))).toBe(blockedByParallelismLimit);
      expect(queue).toHaveTextContent("Planning starts automatically when a slot is free.");
      expect(screen.queryByTestId("split-run-intent-thinking")).not.toBeInTheDocument();

      rendered.rerender(document("running"));

      expect(screen.queryByRole("status", { name: "Queued for planning" })).not.toBeInTheDocument();
      expect(screen.getByRole("status")).toBeVisible();
    },
  );
});
