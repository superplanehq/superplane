import { render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { CommandSection } from "@/ui/CanvasPage/RunnerLiveLogDialog/types";
import { useLiveLogStream } from "@/ui/CanvasPage/RunnerLiveLogDialog/useLiveLogStream";
import { useSplitRunLiveCanvas } from "../useSplitRunLiveCanvas";
import { LiveAgentSteps } from "./LiveAgentSteps";
import { idleStream, implementPhase, implementStage, RUNNING_RUNNER } from "./LiveAgentSteps.testHelpers";

vi.mock("../useSplitRunLiveCanvas", () => ({ useSplitRunLiveCanvas: vi.fn() }));
vi.mock("@/ui/CanvasPage/RunnerLiveLogDialog/useLiveLogStream", () => ({ useLiveLogStream: vi.fn() }));

const phase = { ...implementPhase(), status: "passed" as const };
const earlierPrompt: CommandSection = {
  index: 1,
  text: "Inspect the task",
  kind: "prompt",
  lines: [],
  events: [],
  status: "passed",
  duration_ms: 20,
  started_at: 1,
  collapsed: true,
};

describe("LiveAgentSteps finished compact summary", () => {
  beforeEach(() => {
    vi.mocked(useSplitRunLiveCanvas).mockReturnValue({
      enabled: true,
      isError: false,
      isLoading: false,
      canvas: undefined,
      rootEventId: undefined,
      stream: [{ ...RUNNING_RUNNER, status: "passed" }],
    });
  });

  it.each([false, true])("hides partial compact replay (stored summary: %s)", (hasStoredSummary) => {
    const title = "Wait for the next message";
    const note = "The task is ready for review.";
    const stage = {
      ...implementStage(),
      status: "passed" as const,
      agentSteps: hasStoredSummary
        ? [
            {
              id: "final",
              title,
              type: "prompt" as const,
              status: "passed" as const,
              summary: "",
              toolCount: 0,
              events: [{ kind: "note" as const, id: "final-note", text: note }],
            },
          ]
        : [],
    };
    const body = () => <LiveAgentSteps stage={stage} phase={phase} organizationId="org-1" compact />;
    const expectPendingSummary = () => {
      if (hasStoredSummary) {
        expect(screen.getByText(title)).toBeVisible();
        expect(screen.getByText(note)).toBeVisible();
      } else {
        expect(screen.getByRole("status", { name: "Waiting for logs" })).toBeVisible();
      }
    };

    vi.mocked(useLiveLogStream).mockReturnValue(idleStream({ isLoading: true, snapshotStatus: "pending" }));
    const view = render(body());
    expectPendingSummary();

    vi.mocked(useLiveLogStream).mockReturnValue(idleStream({ snapshotStatus: "pending", sections: [earlierPrompt] }));
    view.rerender(body());
    expect(screen.queryByText(earlierPrompt.text)).not.toBeInTheDocument();
    expectPendingSummary();

    const finalPrompt = { ...earlierPrompt, index: 2, text: title, events: [{ kind: "note", text: note }] };
    vi.mocked(useLiveLogStream).mockReturnValue(
      idleStream({ isStreaming: false, snapshotStatus: "complete", sections: [earlierPrompt, finalPrompt] }),
    );
    view.rerender(body());
    expect(screen.getByText(title)).toBeVisible();
    expect(screen.getByText(note)).toBeVisible();
    expect(screen.queryByRole("status", { name: "Waiting for logs" })).not.toBeInTheDocument();
  });

  it.each([
    { snapshotStatus: "complete", error: null },
    { snapshotStatus: "unavailable", error: "Task logs not found" },
  ])("clears the skeleton when no transcript is available ($snapshotStatus)", (outcome) => {
    const stage = { ...implementStage(), status: "passed" as const, agentSteps: [] };
    const body = () => <LiveAgentSteps stage={stage} phase={phase} organizationId="org-1" compact />;
    vi.mocked(useLiveLogStream).mockReturnValue(idleStream({ snapshotStatus: "pending" }));
    const view = render(body());
    expect(screen.getByRole("status", { name: "Waiting for logs" })).toBeVisible();

    vi.mocked(useLiveLogStream).mockReturnValue(idleStream({ ...outcome, isStreaming: false }));
    view.rerender(body());
    expect(screen.queryByRole("status", { name: "Waiting for logs" })).not.toBeInTheDocument();
  });
});
