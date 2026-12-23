import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import type { FactoriesTaskChat } from "@/api-client";

import { TaskChatTranscript } from "./TaskChatTranscript";

function chat(messages: FactoriesTaskChat["messages"], extra: Partial<FactoriesTaskChat> = {}): FactoriesTaskChat {
  return { id: "chat-1", state: "idle", actionsEnabled: true, readOnly: false, messages, ...extra };
}

const handlers = {
  onAnswer: vi.fn(),
  onConfirm: vi.fn(),
  onReject: vi.fn(),
  onStop: vi.fn(),
  onStopAssistant: vi.fn(),
};

describe("TaskChatTranscript run entries", () => {
  it("shows why a run failed and expands to checks, artifact version, and run link", async () => {
    const user = userEvent.setup();
    render(
      <TaskChatTranscript
        chat={chat([
          {
            id: "r1",
            kind: "run_event",
            text: "Implement failed",
            dataJson: JSON.stringify({
              state: "failed",
              result: "failed",
              run_id: "run-1",
              canvas_id: "canvas-1",
              failure_reason: "The build did not pass.",
              checks: [{ name: "Build", level: "error" }],
              artifact_versions: [{ key: "plan", version: 2 }],
            }),
          },
        ])}
        canUpdate
        runHref={(runId, canvasId) => `/runs/${canvasId}/${runId}`}
        {...handlers}
      />,
    );

    expect(screen.getByTestId("task-chat-run-failure")).toHaveTextContent("The build did not pass.");
    expect(screen.queryByText("Build (error)")).not.toBeVisible();
    await user.click(screen.getByText("Implement failed"));
    expect(screen.getByText("Build (error)")).toBeTruthy();
    expect(screen.getByText("plan version 2")).toBeTruthy();
    expect(screen.getByRole("link", { name: "Open the run" }).getAttribute("href")).toBe("/runs/canvas-1/run-1");
  });

  it("asks the assistant to run a failed automation again only when actions are on", async () => {
    const user = userEvent.setup();
    const onRetryRun = vi.fn();
    const failed = {
      id: "r1",
      kind: "run_event",
      text: "Implement failed",
      dataJson: JSON.stringify({
        state: "failed",
        result: "failed",
        run_id: "run-1",
        automation_name: "Implement",
        failure_reason: "The runner disconnected before the task finished. Run it again.",
      }),
    };
    const { rerender } = render(
      <TaskChatTranscript chat={chat([failed])} canUpdate onRetryRun={onRetryRun} {...handlers} />,
    );

    await user.click(screen.getByRole("button", { name: "Run it again" }));
    expect(onRetryRun).toHaveBeenCalledWith({ automationName: "Implement", runId: "run-1" });

    rerender(
      <TaskChatTranscript
        chat={chat([failed], { actionsEnabled: false })}
        canUpdate
        onRetryRun={onRetryRun}
        {...handlers}
      />,
    );
    expect(screen.queryByRole("button", { name: "Run it again" })).toBeNull();
  });

  it("opens a run inside the task when the task can show it", async () => {
    const user = userEvent.setup();
    const onOpenRun = vi.fn(() => true);
    render(
      <TaskChatTranscript
        chat={chat([
          {
            id: "r1",
            kind: "run_event",
            text: "Implement finished",
            dataJson: JSON.stringify({ state: "finished", run_id: "run-1", canvas_id: "canvas-1" }),
          },
        ])}
        canUpdate
        runHref={(runId, canvasId) => `/runs/${canvasId}/${runId}`}
        onOpenRun={onOpenRun}
        {...handlers}
      />,
    );

    await user.click(screen.getByText("Implement finished"));
    expect(screen.queryByRole("link", { name: "Open the run" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Open the run" }));
    expect(onOpenRun).toHaveBeenCalledWith("run-1");
  });

  it("opens the run page when the task does not show the run", async () => {
    const user = userEvent.setup();
    const assign = vi.spyOn(window.location, "assign").mockImplementation(() => undefined);
    render(
      <TaskChatTranscript
        chat={chat([
          {
            id: "r1",
            kind: "run_event",
            text: "Review finished",
            dataJson: JSON.stringify({ state: "finished", run_id: "run-2", canvas_id: "canvas-1" }),
          },
        ])}
        canUpdate
        runHref={(runId, canvasId) => `/runs/${canvasId}/${runId}`}
        onOpenRun={() => false}
        {...handlers}
      />,
    );

    await user.click(screen.getByText("Review finished"));
    await user.click(screen.getByRole("button", { name: "Open the run" }));
    expect(assign).toHaveBeenCalledWith("/runs/canvas-1/run-2");
    assign.mockRestore();
  });

  it("shows a run once, with its latest state and the starter from its start", () => {
    const event = (id: string, state: string, createdAt: string, data: Record<string, unknown> = {}) => ({
      id,
      kind: "run_event",
      text: `Implement ${state}`,
      createdAt,
      dataJson: JSON.stringify({ state, run_id: "run-1", automation_name: "Implement", ...data }),
    });
    render(
      <TaskChatTranscript
        chat={chat([
          event("r1", "started", "2026-01-02T16:07:00Z", { started_by: "user", started_by_name: "Ana" }),
          { id: "u1", kind: "user", text: "How is it going?" },
          event("r2", "failed", "2026-01-02T16:20:00Z", {
            result: "failed",
            duration_seconds: 780,
            failure_reason: "The runner disconnected.",
          }),
        ])}
        canUpdate
        {...handlers}
      />,
    );

    const lines = screen.getAllByTestId("task-chat-run-event");
    expect(lines).toHaveLength(1);
    expect(lines[0]).toHaveTextContent("Implement failed after 13m 0s");
    expect(lines[0]).toHaveTextContent("by Ana");
    expect(lines[0]).toHaveTextContent("The runner disconnected.");
    expect(screen.queryByText("The run is in progress.")).toBeNull();
  });

  it("names who started a run and when", () => {
    const start = (id: string, data: Record<string, unknown>) => ({
      id,
      kind: "run_event",
      text: "Implement started",
      createdAt: "2026-01-02T16:07:00Z",
      dataJson: JSON.stringify({ state: "started", automation_name: "Implement", stage: "Build", ...data }),
    });
    render(
      <TaskChatTranscript
        chat={chat([
          start("r1", { run_id: "run-1", started_by: "user", started_by_name: "Ana" }),
          start("r2", { run_id: "run-2", started_by: "chat", started_by_name: "Ana" }),
          start("r3", { run_id: "run-3", started_by: "trigger", trigger: "Webhook" }),
        ])}
        canUpdate
        {...handlers}
      />,
    );

    const lines = screen.getAllByTestId("task-chat-run-event");
    expect(lines).toHaveLength(3);
    expect(lines[0]).toHaveTextContent("Implement started in Build");
    expect(lines[0]).toHaveTextContent("by Ana");
    expect(lines[0]).toHaveTextContent("Jan 2");
    expect(lines[1]).toHaveTextContent("by the chat for Ana");
    expect(lines[2]).toHaveTextContent("by an external event");
  });
});
