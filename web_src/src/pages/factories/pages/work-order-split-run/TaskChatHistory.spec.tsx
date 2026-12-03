import { render, screen, fireEvent, cleanup } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { TaskChatHistory } from "./TaskChatHistory";
import { taskChatHistory } from "./taskChatHistoryModel";

vi.mock("./redesign/LiveAgentSteps", () => ({
  LiveAgentSteps: () => <p>Internal agent stream</p>,
}));
vi.mock("./WorkOrderIntentTranscript", () => ({
  WorkOrderIntentTranscript: ({ messages }: { messages: { id: string; text: string }[] }) => (
    <>
      {messages.map((message) => (
        <p key={message.id}>{message.text}</p>
      ))}
    </>
  ),
}));
vi.mock("./redesign/consoleArtifactRows", () => ({ ArtifactsPage: () => null }));
vi.mock("./redesign/consoleCheckRows", () => ({ ConsoleCheckRows: () => null }));
afterEach(cleanup);

it("keeps an idle Planning question actionable outside run details", () => {
  const onReply = vi.fn();
  const onAnswer = vi.fn();
  const now = Date.now();
  const entries = taskChatHistory({
    phases: [
      {
        id: "attempt",
        appId: "planning",
        runId: "run",
        name: "Planning",
        componentName: "Planning",
        status: "passed",
        startedAt: new Date(now).toISOString(),
        duration: "",
        artifacts: [],
        stream: [],
        canvasSteps: [],
      },
    ],
    messages: [],
    planningCanvasId: "planning",
    pendingPlanningRunId: "run",
    planningMessages: [{ id: "question", kind: "text", role: "agent", text: "Which approach?", createdAtMs: now + 1 }],
  });
  render(
    <TaskChatHistory
      organizationId="org"
      factoryKey="workspace"
      orderNumber="2"
      entries={entries}
      onReply={onReply}
      question={<button onClick={onAnswer}>Use the compact approach</button>}
    />,
  );
  expect(screen.getByText("Which approach?")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Use the compact approach" }));
  expect(onAnswer).toHaveBeenCalledOnce();
  fireEvent.click(screen.getByRole("button", { name: "Request an update" }));
  expect(onReply).toHaveBeenCalledOnce();
  fireEvent.click(screen.getByRole("button", { name: /Planning.*Needs your answer/ }));
  expect(screen.getByRole("link", { name: "View run" }).getAttribute("href")).toContain("run");
  expect(screen.queryByText("Internal agent stream")).toBeNull();
  expect(screen.getAllByText("Which approach?")).toHaveLength(1);
});
