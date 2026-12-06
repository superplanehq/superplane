import { describe, expect, it } from "bun:test";
import { chatPlanningRuns, chatRunSnapshots, taskChatHistory } from "./taskChatHistoryModel";
import type { SplitRunPhase } from "./splitRunMocks";

const now = Date.now();
function run(id: string, offset: number, status: SplitRunPhase["status"] = "passed"): SplitRunPhase {
  return {
    id,
    runId: id,
    appId: "automation",
    name: "Review",
    componentName: "Review",
    status,
    startedAt: new Date(now + offset).toISOString(),
    duration: "",
    stream: [],
    canvasSteps: [],
    artifacts: [],
  };
}

describe("task chat history", () => {
  it("groups finished runs without hiding messages, failures, or unanswered questions", () => {
    const entries = taskChatHistory({
      phases: [run("a", 0), run("b", 1), run("c", 3), run("d", 4, "failed"), run("e", 5), run("f", 6)],
      messages: [{ id: "reply", kind: "text", role: "user", text: "Change the approach", createdAtMs: now + 2 }],
      pendingPlanningRunId: "e",
    });
    expect(
      entries.map((entry) => (entry.kind === "message" ? entry.message.id : entry.runs.map((run) => run.phase.id))),
    ).toEqual([["a", "b"], "reply", ["c"], ["d"], ["e"], ["f"]]);
  });

  it("shows Planning attempts separately and keeps the reply between attempts", () => {
    const phases = chatPlanningRuns(
      [run("aggregate", 0)],
      [0, 2].map((offset) => ({
        canvasId: "automation",
        workOrderId: "task",
        run: {
          id: `p${offset}`,
          createdAt: new Date(now + offset).toISOString(),
          state: "STATE_FINISHED",
          result: "RESULT_PASSED",
        },
      })),
    );
    const entries = taskChatHistory({
      phases,
      messages: [],
      planningCanvasId: "automation",
      planningMessages: [
        { id: "question", kind: "text", role: "agent", text: "Which approach?", createdAtMs: now },
        { id: "answer", kind: "text", role: "user", text: "The compact one", createdAtMs: now + 1 },
      ],
    });
    expect(entries.map((entry) => entry.kind)).toEqual(["runs", "message", "message", "runs"]);
    const question = entries[1];
    expect(question.kind === "message" && question.source).toBe("Planning");
    expect(question.kind === "message" && question.message.id).toBe("planning-question");
  });

  it("excludes synthetic phases, duplicate runs, and the assistant's own run", () => {
    const entries = taskChatHistory({
      messages: [],
      assistantCanvasId: "assistant",
      phases: [
        run("a", 0),
        run("a", 0),
        { ...run("synthetic", 1), runId: undefined },
        { ...run("assistant-run", 2), appId: "assistant" },
      ],
    });
    expect(entries.flatMap((entry) => (entry.kind === "runs" ? entry.runs.map((run) => run.phase.runId) : []))).toEqual(
      ["a"],
    );
  });

  it("keeps the artifact and check version reported by each run", () => {
    const phases = chatRunSnapshots(
      [run("a", 0), run("b", 1)],
      ["a", "b"].flatMap((id, index) => [
        {
          type: "order.artifact.added",
          timestamp: new Date(now + index).toISOString(),
          event: {
            run: { id },
            artifact: { id: "plan", type: "markdown", data: { content: `Version ${index + 1}` } },
          },
        },
        {
          type: "order.check.reported",
          timestamp: new Date(now + index).toISOString(),
          event: {
            run: { id },
            check: { id: "clarity", name: "Clarity", score: index + 1, maxScore: 3, level: "positive" },
          },
        },
      ]),
    );
    expect(phases.map((phase) => phase.artifacts[0].data?.content)).toEqual(["Version 1", "Version 2"]);
    expect(phases.map((phase) => phase.checks?.[0].score)).toEqual([1, 2]);
  });
  it("attributes plan snapshots by embedded run ID and applies live updates only to their owning run", () => {
    const phases = chatRunSnapshots(
      [run("a", 0), run("b", 1)],
      [
        {
          type: "order.artifact.added",
          event: { artifact: { id: "plan", type: "markdown", data: { canvasRunId: "a", body: "First plan" } } },
        },
      ],
      [{ id: "plan", type: "TYPE_MARKDOWN", data: { canvasRunId: "b", body: "Revised plan" } }],
    );
    expect(phases.map((phase) => phase.artifacts[0].data?.body)).toEqual(["First plan", "Revised plan"]);
  });
});
