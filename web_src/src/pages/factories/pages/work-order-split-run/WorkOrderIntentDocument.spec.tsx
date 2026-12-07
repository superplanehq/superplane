import { StrictMode } from "react";
import { act, fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { TooltipProvider } from "@/ui/tooltip";

import { INTENT_DOCUMENT_TITLE } from "../../lib/intentDocument";
import {
  HIGH_CLARITY,
  HIGH_CONFIDENCE,
  INTENT,
  INTENT_DOC,
  IntentDocumentResizeObserver,
  notifyIntentResize,
  renderIntentDocument,
} from "./WorkOrderIntentDocument.testHelpers";
import { WorkOrderIntentDocument } from "./WorkOrderIntentDocument";
import { resetStreamMemoryForTests } from "./useStreamOnUpdate";

vi.mock("@/hooks/useOrgUserLookup", () => ({
  useOrgUserLookup: () => ({
    resolveUser: (id: string | undefined, name?: string) =>
      id ? { id, name: name ?? "Ada Lovelace", initials: "AL" } : null,
    isLoading: false,
  }),
}));

describe("WorkOrderIntentDocument", () => {
  beforeEach(() => {
    window.localStorage.clear();
    vi.stubGlobal("ResizeObserver", IntentDocumentResizeObserver);
  });

  afterEach(() => {
    window.localStorage.clear();
    vi.unstubAllGlobals();
    resetStreamMemoryForTests();
  });

  it("shows the original request and the generated summary", () => {
    renderIntentDocument(
      <WorkOrderIntentDocument
        {...INTENT_DOC}
        artifacts={[INTENT]}
        clarity={HIGH_CLARITY}
        confidence={HIGH_CONFIDENCE}
      />,
    );

    expect(screen.getByTestId("split-run-intent-session")).toHaveTextContent("Show a clearer empty state");
    expect(screen.queryByText("Original request")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
    expect(screen.getByTestId("split-run-description")).toHaveTextContent(
      "Imported from GitHub: billing empty state is unclear.",
    );
    expect(screen.getByRole("heading", { name: "Clearer empty state" })).toBeInTheDocument();
    const summary = screen.getByTestId("split-run-intent-summary");
    expect(summary.parentElement).not.toHaveAttribute("data-streaming");
    expect(summary).toHaveTextContent("A person can add a payment method from the empty billing page.");
    expect(within(summary).getByRole("heading", { name: "Problem" })).toBeInTheDocument();
    expect(within(summary).getByRole("heading", { name: "Proposed outcome" })).toBeInTheDocument();
    expect(within(summary).getByRole("heading", { name: "Constraints" })).toBeInTheDocument();
    expect(within(summary).queryByRole("heading", { name: "Scope" })).not.toBeInTheDocument();
    const result = screen.getByTestId("split-run-intent-result");
    const clarityChip = within(result).getByTestId("split-run-intent-clarity");
    expect(clarityChip).toHaveAccessibleName("Clarity 4/5");
    expect(clarityChip).toHaveTextContent("Clarity");
    expect(clarityChip).toHaveTextContent("4");
    expect(
      within(clarityChip).getByTestId("split-run-intent-clarity-meter").querySelectorAll("[data-filled='true']"),
    ).toHaveLength(4);
    const chip = within(result).getByTestId("split-run-intent-confidence");
    expect(chip).toHaveAccessibleName("Confidence 4/5");
    expect(chip).toHaveTextContent("Confidence");
    expect(
      within(chip).getByTestId("split-run-intent-confidence-meter").querySelectorAll("[data-filled='true']"),
    ).toHaveLength(4);
    expect(screen.queryByTestId("split-run-intent-clarity-copy")).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-intent-confidence-copy")).not.toBeInTheDocument();
    expect(
      within(screen.getByTestId("split-run-intent-request")).queryByTestId("split-run-overview-checks"),
    ).toBeNull();
  });

  it("reveals each score why on hover and pins it on click", async () => {
    const user = userEvent.setup();
    renderIntentDocument(
      <WorkOrderIntentDocument
        {...INTENT_DOC}
        artifacts={[INTENT]}
        clarity={HIGH_CLARITY}
        confidence={HIGH_CONFIDENCE}
      />,
    );

    await user.hover(screen.getByTestId("split-run-intent-confidence"));
    expect(await screen.findByTestId("split-run-intent-confidence-copy")).toHaveTextContent(
      "This issue is a good fit for an agent on this factory line.",
    );
    await user.click(screen.getByTestId("split-run-intent-clarity"));
    expect(await screen.findByTestId("split-run-intent-clarity-copy")).toHaveTextContent(HIGH_CLARITY.summary);
    expect(screen.getByTestId("split-run-intent-clarity")).toHaveAttribute("aria-pressed", "true");
  });

  it("shows a dash for Clarity when only Confidence exists", () => {
    renderIntentDocument(<WorkOrderIntentDocument {...INTENT_DOC} artifacts={[INTENT]} confidence={HIGH_CONFIDENCE} />);

    expect(screen.getByTestId("split-run-intent-confidence")).toHaveAccessibleName("Confidence 4/5");
    expect(screen.getByTestId("split-run-intent-clarity")).toHaveTextContent("–");
  });

  it("puts source context on the left after Start and hides confidence", () => {
    renderIntentDocument(
      <WorkOrderIntentDocument
        {...INTENT_DOC}
        artifacts={[INTENT]}
        confidence={HIGH_CONFIDENCE}
        contextSidebar={<aside data-testid="split-run-overview-sidebar">Source</aside>}
      />,
    );

    const request = screen.getByTestId("split-run-intent-request");
    const result = screen.getByTestId("split-run-intent-result");
    expect(within(request).getByTestId("split-run-overview-sidebar")).toHaveTextContent("Source");
    expect(screen.queryByTestId("split-run-intent-confidence")).not.toBeInTheDocument();
    expect(within(result).queryByTestId("split-run-overview-checks")).toBeNull();
    expect(screen.queryByTestId("split-run-intent-chat")).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-intent-session")).not.toBeInTheDocument();
    expect(within(result).getByTestId("split-run-intent-summary")).toBeInTheDocument();
  });

  it("keeps a decision note on the plan pane", () => {
    renderIntentDocument(
      <WorkOrderIntentDocument
        {...INTENT_DOC}
        artifacts={[INTENT]}
        resultFooter={<div data-testid="split-run-review">Ready</div>}
      />,
    );

    expect(within(screen.getByTestId("split-run-intent-result")).getByTestId("split-run-review")).toHaveTextContent(
      "Ready",
    );
    expect(within(screen.getByTestId("split-run-intent-request")).queryByTestId("split-run-review")).toBeNull();
  });

  it("shows the summary and the full plan", () => {
    renderIntentDocument(<WorkOrderIntentDocument {...INTENT_DOC} artifacts={[INTENT]} />);

    expect(screen.getByTestId("split-run-intent-summary")).toBeInTheDocument();
    expect(screen.getByTestId("split-run-intent-plan")).toHaveTextContent("The empty state tells the user");
    expect(screen.getByTestId("split-run-intent-plan-panel")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Show full plan" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Hide full plan" })).not.toBeInTheDocument();
    expect(screen.getByTestId("split-run-intent-body").querySelector('[data-slot="separator"]')).not.toBeNull();
  });

  it("starts the request pane at two fifths width and lets the reader drag the split", () => {
    renderIntentDocument(<WorkOrderIntentDocument {...INTENT_DOC} artifacts={[INTENT]} />);

    const request = screen.getByTestId("split-run-intent-request");
    const handle = screen.getByTestId("split-run-intent-resize-handle");
    expect(request.style.getPropertyValue("--intent-left")).toBe("40%");
    expect(handle).toHaveAttribute("aria-label", "Resize the request and plan");

    const split = request.parentElement;
    expect(split).toBeTruthy();
    vi.spyOn(split as HTMLElement, "getBoundingClientRect").mockReturnValue({
      x: 0,
      y: 0,
      top: 0,
      left: 0,
      bottom: 400,
      right: 1000,
      width: 1000,
      height: 400,
      toJSON: () => ({}),
    });

    fireEvent.pointerDown(handle, { clientX: 500, pointerId: 1 });
    fireEvent.pointerMove(window, { clientX: 620, pointerId: 1 });
    fireEvent.pointerUp(window, { clientX: 620, pointerId: 1 });
    expect(request.style.getPropertyValue("--intent-left")).toBe("62%");
  });

  it("streams the summary when the spec updates after open", () => {
    const { rerender } = renderIntentDocument(
      <StrictMode>
        <WorkOrderIntentDocument
          {...INTENT_DOC}
          streamKey="order-stream"
          artifacts={[{ ...INTENT, data: { ...INTENT.data, body: "# Old title\n\nOld summary only.\n" } }]}
        />
      </StrictMode>,
    );

    expect(screen.getByTestId("split-run-intent-summary").parentElement).not.toHaveAttribute("data-streaming");

    rerender(
      <TooltipProvider>
        <StrictMode>
          <WorkOrderIntentDocument {...INTENT_DOC} streamKey="order-stream" artifacts={[INTENT]} />
        </StrictMode>
      </TooltipProvider>,
    );

    expect(screen.getByTestId("split-run-intent-summary").parentElement).toHaveAttribute("data-streaming");
    expect(screen.getByTestId("split-run-intent-summary")).toHaveTextContent("A");
    expect(screen.queryByRole("heading", { name: "Constraints" })).not.toBeInTheDocument();
  });

  it("streams the first spec that arrives while the card is open", () => {
    const { rerender } = renderIntentDocument(
      <StrictMode>
        <WorkOrderIntentDocument {...INTENT_DOC} streamKey="order-first-spec" artifacts={[]} isAnalyzing />
      </StrictMode>,
    );

    expect(screen.getByTestId("split-run-intent-summary").parentElement).not.toHaveAttribute("data-streaming");

    rerender(
      <TooltipProvider>
        <StrictMode>
          <WorkOrderIntentDocument {...INTENT_DOC} streamKey="order-first-spec" artifacts={[INTENT]} isAnalyzing />
        </StrictMode>
      </TooltipProvider>,
    );

    expect(screen.getByTestId("split-run-intent-summary").parentElement).toHaveAttribute("data-streaming");
    expect(screen.queryByRole("heading", { name: "Constraints" })).not.toBeInTheDocument();
  });

  it("does not stream when artifacts load after the card opens", () => {
    const { rerender } = renderIntentDocument(
      <StrictMode>
        <WorkOrderIntentDocument {...INTENT_DOC} streamKey="order-open" streamReady={false} artifacts={[]} />
      </StrictMode>,
    );

    expect(screen.queryByRole("heading", { name: INTENT_DOCUMENT_TITLE })).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-run-intent-summary")).not.toBeInTheDocument();
    expect(screen.getByRole("status", { name: "Loading the spec" })).toBeInTheDocument();
    expect(screen.getByTestId("split-run-intent-result")).not.toHaveAttribute("data-reveal");

    rerender(
      <TooltipProvider>
        <StrictMode>
          <WorkOrderIntentDocument {...INTENT_DOC} streamKey="order-open" streamReady artifacts={[INTENT]} />
        </StrictMode>
      </TooltipProvider>,
    );

    expect(screen.queryByRole("status", { name: "Loading the spec" })).not.toBeInTheDocument();
    expect(screen.getByTestId("split-run-intent-result")).toHaveAttribute("data-reveal");
    expect(screen.getByTestId("split-run-intent-summary").parentElement).not.toHaveAttribute("data-streaming");
    expect(screen.getByRole("heading", { name: "Constraints" })).toBeInTheDocument();
  });

  it("collapses a long request and expands it on Show more", async () => {
    const user = userEvent.setup();
    renderIntentDocument(
      <WorkOrderIntentDocument
        {...INTENT_DOC}
        description={"Imported from GitHub.\n\n" + "Need a payment method.\n".repeat(40)}
        artifacts={[INTENT]}
      />,
    );

    const content = screen.getByTestId("work-order-description-markdown").parentElement;
    Object.defineProperty(content!, "scrollHeight", { configurable: true, get: () => 640 });
    act(() => notifyIntentResize());

    expect(screen.getByRole("button", { name: /show more/i })).toBeInTheDocument();
    expect(content).toHaveStyle({ maxHeight: "220px" });

    await user.click(screen.getByRole("button", { name: /show more/i }));
    expect(screen.getByRole("button", { name: /show less/i })).toBeInTheDocument();
    expect(content).not.toHaveStyle({ maxHeight: "220px" });
  });
});
