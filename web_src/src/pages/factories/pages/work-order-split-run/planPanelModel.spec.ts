import { describe, expect, it } from "vitest";

import type { CanvasesCanvasRun } from "@/api-client";

import type { BacklogAnalysisRun } from "../../lib/backlogAnalysis";
import { planPanelChat } from "./planPanelModel";
import type { SplitRunFixture } from "./splitRunMocks";

const draft = { footer: { kind: "draft" }, phases: [] } as unknown as SplitRunFixture;

function chatFor(run: CanvasesCanvasRun) {
  const analysisRuns: BacklogAnalysisRun[] = [{ canvasId: "canvas-1", workOrderId: "task-1", run }];
  return planPanelChat({ fixture: draft, analysisRuns });
}

describe("plan panel queue", () => {
  it("shows a queued run as queued for a runner", () => {
    const chat = chatFor({
      id: "run-1",
      state: "STATE_STARTED",
      queueItems: [{ id: "queue-1", nodeId: "agent" }],
    });

    expect(chat?.view.machineStatus).toBe("queued");
    expect(chat?.view.runnerState).toBe("queued");
  });

  it("shows a pending run as waiting for scheduling", () => {
    const chat = chatFor({ id: "run-1", state: "STATE_PENDING" });

    expect(chat?.view.machineStatus).toBe("queued");
    expect(chat?.view.runnerState).toBe("pending");
  });
});
