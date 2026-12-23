import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { TooltipProvider } from "@/ui/tooltip";

import { CONFIDENCE_ANALYZING_TOOLTIP } from "../../workOrders/ConfidenceMeter";
import { CREATE_WITH_AGENT_COPY } from "../createWithAgentCopy";
import {
  analysisChat,
  HIGH_CONFIDENCE,
  INTENT,
  INTENT_DOC,
  IntentDocumentResizeObserver,
  renderIntentDocument,
} from "./WorkOrderIntentDocument.testHelpers";
import { WorkOrderIntentDocument } from "./WorkOrderIntentDocument";
import { resetStreamMemoryForTests } from "./useStreamOnUpdate";

const { showErrorToast } = vi.hoisted(() => ({ showErrorToast: vi.fn() }));

vi.mock("@/lib/toast", () => ({ showErrorToast }));

vi.mock("@/hooks/useOrgUserLookup", () => ({
  useOrgUserLookup: () => ({
    resolveUser: (id: string | undefined, name?: string) =>
      id ? { id, name: name ?? "Ada Lovelace", initials: "AL" } : null,
    isLoading: false,
  }),
}));

vi.mock("@/hooks/useSkillSlashCandidates", () => ({
  useSkillSlashCandidates: (
    _organizationId: string | undefined,
    _factoryId: string | undefined,
    filter: string,
    enabled: boolean,
  ) => {
    if (!enabled) {
      return [];
    }
    const all = [{ id: "1", command: "oypirate", title: "Oy Pirate!", description: "Talk like a pirate." }];
    const needle = filter.trim().toLowerCase();
    return needle
      ? all.filter((candidate) => candidate.command.includes(needle) || candidate.title.toLowerCase().includes(needle))
      : all;
  },
}));

describe("WorkOrderIntentDocument composer", () => {
  beforeEach(() => {
    window.localStorage.clear();
    vi.stubGlobal("ResizeObserver", IntentDocumentResizeObserver);
  });

  afterEach(() => {
    window.localStorage.clear();
    vi.unstubAllGlobals();
    resetStreamMemoryForTests();
    showErrorToast.mockReset();
  });

  it("stops the matrix when analysis ends without a score", () => {
    renderIntentDocument(
      <WorkOrderIntentDocument
        {...INTENT_DOC}
        artifacts={[]}
        analysis={analysisChat({
          view: {
            machineStatus: "failed",
            canvasId: "canvas-1",
            canvasRunId: "run-1",
            executionId: "exec-1",
          },
        })}
      />,
    );

    expect(screen.getByTestId("split-run-intent-composer-score")).toHaveTextContent("–");
    expect(screen.getByTestId("split-run-intent-composer-confidence")).toHaveTextContent("–");
    expect(screen.queryByTestId("split-run-intent-verdict-analyzing")).not.toBeInTheDocument();
  });

  it("marks the Plan toggle when the spec changes", () => {
    const { rerender } = renderIntentDocument(
      <WorkOrderIntentDocument
        {...INTENT_DOC}
        artifacts={[INTENT]}
        confidence={HIGH_CONFIDENCE}
        analysis={analysisChat({
          view: {
            machineStatus: "waiting",
            canvasId: "canvas-1",
            canvasRunId: "run-1",
            executionId: "exec-1",
            messages: [{ id: "plan-1", kind: "plan", role: "plan", score: 4 }],
          },
        })}
      />,
    );

    const chips = screen.getByTestId("split-run-intent-composer-chips");
    expect(within(chips).queryByTestId("split-run-intent-plan-status")).not.toBeInTheDocument();

    rerender(
      <TooltipProvider>
        <WorkOrderIntentDocument
          {...INTENT_DOC}
          artifacts={[{ ...INTENT, data: { ...INTENT.data, body: `${INTENT.data.body}\n\nMore scope.\n` } }]}
          confidence={HIGH_CONFIDENCE}
          analysis={analysisChat({
            view: {
              machineStatus: "waiting",
              canvasId: "canvas-1",
              canvasRunId: "run-1",
              executionId: "exec-1",
              messages: [{ id: "plan-1", kind: "plan", role: "plan", score: 4 }],
            },
          })}
        />
      </TooltipProvider>,
    );

    const updated = within(screen.getByTestId("split-run-intent-composer-chips")).getByTestId(
      "split-run-intent-plan-status",
    );
    expect(updated).toHaveAccessibleName(CREATE_WITH_AGENT_COPY.planUpdated);
    expect(updated).toHaveAttribute("role", "status");
    expect(within(screen.getByRole("button", { name: /^(Open|Hide) plan$/ })).getByRole("status")).toBe(updated);
  });

  it("explains the score matrix on hover while the agent works", async () => {
    const user = userEvent.setup();
    renderIntentDocument(
      <WorkOrderIntentDocument
        {...INTENT_DOC}
        artifacts={[INTENT]}
        analysis={analysisChat({
          view: {
            machineStatus: "running",
            canvasId: "canvas-1",
            canvasRunId: "run-1",
            executionId: "exec-1",
          },
        })}
      />,
    );

    await user.hover(screen.getByRole("status", { name: /^Clarity\./ }));
    expect(await screen.findByRole("tooltip")).toHaveTextContent(CONFIDENCE_ANALYZING_TOOLTIP);
  });

  it("replaces the scores and the plan badge with the matrix while the agent works", () => {
    renderIntentDocument(
      <WorkOrderIntentDocument
        {...INTENT_DOC}
        artifacts={[INTENT]}
        confidence={{ ...HIGH_CONFIDENCE, score: 2 }}
        analysis={analysisChat({
          view: {
            machineStatus: "running",
            canvasId: "canvas-1",
            canvasRunId: "run-1",
            executionId: "exec-1",
            messages: [{ id: "plan-1", kind: "plan", role: "plan", score: 2 }],
          },
        })}
      />,
    );

    const chips = screen.getByTestId("split-run-intent-composer-chips");
    expect(within(chips).getByRole("status", { name: /^Clarity\./ })).toBeInTheDocument();
    expect(within(chips).getByRole("status", { name: /^Confidence\./ })).toBeInTheDocument();
    const cardMatrix = screen.getByTestId("split-run-intent-verdict-analyzing");
    expect(cardMatrix.querySelector(".t-matrix")).not.toBeNull();
    expect(cardMatrix).not.toHaveTextContent("Analyzing");
    const planMatrix = within(chips).getByTestId("split-run-intent-plan-chip-analyzing");
    expect(planMatrix.querySelector(".t-matrix")).not.toBeNull();
    expect(planMatrix).not.toHaveTextContent("Analyzing");
    expect(within(chips).queryByTestId("split-run-intent-plan-status")).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-intent-composer-score")).not.toBeInTheDocument();
    expect(screen.getByTestId("split-run-intent-verdict")).toHaveAttribute("data-tone", "analyzing");
  });
});
