import { render, screen, within } from "@testing-library/react";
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

describe("TaskChatTranscript", () => {
  it("shows a running action and stops it", async () => {
    const user = userEvent.setup();
    render(
      <TaskChatTranscript
        chat={chat(
          [
            {
              id: "action-1",
              kind: "action",
              text: "Start Implement",
              dataJson: JSON.stringify({
                state: "running",
                type: "start_automation",
                side_effects: { entry_automation_ids: ["lint"], pull_request: "https://github.com/acme/app/pull/4" },
              }),
            },
          ],
          { state: "running" },
        )}
        canUpdate
        {...handlers}
      />,
    );

    expect(screen.getByRole("status")).toHaveAccessibleName("The assistant is working…");
    expect(screen.getByText("This action is running.")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Stop the assistant" }));
    expect(handlers.onStopAssistant).toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Stop" }));
    expect(handlers.onStop).toHaveBeenCalledWith("action-1");
  });

  it("shows a queued action without confirm buttons", () => {
    render(
      <TaskChatTranscript
        chat={chat([
          {
            id: "queued-1",
            kind: "action",
            text: "Queued",
            dataJson: JSON.stringify({ state: "queued", type: "start_automation", choices: ["queue"] }),
          },
        ])}
        canUpdate
        {...handlers}
      />,
    );
    expect(screen.getByText("This action is queued.")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Reject" })).toBeNull();
  });

  it("hides Stop on a running move", () => {
    render(
      <TaskChatTranscript
        chat={chat([
          {
            id: "move-1",
            kind: "action",
            text: "Move",
            dataJson: JSON.stringify({ state: "running", type: "move_task" }),
          },
        ])}
        canUpdate
        {...handlers}
      />,
    );
    expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();
  });

  it("shows every question and names the action it starts", async () => {
    const user = userEvent.setup();
    render(
      <TaskChatTranscript
        chat={chat([
          {
            id: "q1",
            kind: "question",
            text: "Choose the next step",
            dataJson: JSON.stringify({
              state: "open",
              automation_name: "Planning",
              questions: [
                { prompt: "Which copy?", options: [{ label: "Short" }, { label: "Long" }] },
                {
                  prompt: "Start implementation?",
                  options: [{ label: "Implement", action: { type: "start_automation", automation: "implement" } }],
                },
              ],
            }),
          },
          {
            id: "action-3",
            kind: "action",
            text: "Start the automation",
            dataJson: JSON.stringify({
              state: "proposed",
              type: "start_automation",
              automation_name: "Lint",
              side_effects: { to_stage_name: "Implement" },
            }),
          },
        ])}
        canUpdate
        {...handlers}
      />,
    );

    expect(screen.getByText("Which copy?")).toBeTruthy();
    expect(screen.getByText("Start implementation?")).toBeTruthy();
    expect(screen.getByText("Question from Planning")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Start Implement" }));
    expect(handlers.onAnswer).toHaveBeenCalledWith("q1", "Implement", 1);
    await user.click(screen.getByRole("button", { name: "Start Lint" }));
    expect(handlers.onConfirm).toHaveBeenCalledWith("action-3", undefined);
  });

  it("answers a discussion question when actions are disabled", async () => {
    const user = userEvent.setup();
    render(
      <TaskChatTranscript
        chat={chat(
          [
            {
              id: "q1",
              kind: "question",
              text: "Choose the next step",
              dataJson: JSON.stringify({
                state: "open",
                automation_name: "Planning",
                questions: [
                  { prompt: "Which copy?", options: [{ label: "Short" }] },
                  {
                    prompt: "Start implementation?",
                    options: [{ label: "Implement", action: { type: "start_automation", automation: "implement" } }],
                  },
                ],
              }),
            },
          ],
          { actionsEnabled: false },
        )}
        canUpdate
        {...handlers}
      />,
    );

    await user.click(screen.getByRole("button", { name: "Short" }));
    expect(handlers.onAnswer).toHaveBeenCalledWith("q1", "Short", 0);
    expect(screen.getByRole("button", { name: "Start Implement" })).toBeDisabled();
  });

  it("shows a rejected action without a confirm button", () => {
    render(
      <TaskChatTranscript
        chat={chat([
          {
            id: "action-2",
            kind: "action",
            text: "Start Implement",
            dataJson: JSON.stringify({ state: "rejected", type: "start_automation" }),
          },
        ])}
        canUpdate
        {...handlers}
      />,
    );

    expect(screen.getByText("This action was rejected.")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Confirm" })).toBeNull();
  });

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
    expect(onRetryRun).toHaveBeenCalledWith("Implement");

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
    const onOpenRun = vi.fn();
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

  it("shows the author's avatar and the time on each message", async () => {
    const user = userEvent.setup();
    render(
      <TaskChatTranscript
        chat={chat([
          { id: "u1", kind: "user", text: "Can you check?", authorUserId: "user-1", createdAt: "2026-01-02T16:07:00Z" },
          { id: "a1", kind: "assistant", text: "Yes.", createdAt: "2026-01-02T16:08:00Z" },
        ])}
        canUpdate
        resolveUser={(id) => (id === "user-1" ? { id, name: "Ana Lima", initials: "AL" } : null)}
        {...handlers}
      />,
    );

    const authors = screen.getAllByTestId("task-chat-author");
    expect(authors.map((author) => author.getAttribute("aria-label"))).toEqual(["Ana Lima", "SuperPlane"]);
    expect(authors[0]).toHaveTextContent("AL");
    expect(screen.getAllByTestId("task-chat-message")[0]?.querySelector("time")?.getAttribute("datetime")).toBe(
      "2026-01-02T16:07:00Z",
    );
    await user.hover(authors[0]!);
    expect((await screen.findAllByText("Ana Lima")).length).toBeGreaterThan(0);
  });

  it("shows nothing while the assistant waits and nothing waits for the user", () => {
    render(
      <TaskChatTranscript
        chat={chat([{ id: "a1", kind: "assistant", text: "Done." }], { state: "running", waitState: "pending" })}
        canUpdate
        {...handlers}
      />,
    );
    expect(screen.queryByTestId("task-chat-waiting")).toBeNull();
    expect(screen.queryByTestId("task-chat-working")).toBeNull();
  });

  it("says the assistant works while its turn runs", () => {
    render(
      <TaskChatTranscript
        chat={chat([{ id: "a1", kind: "assistant", text: "Done." }], { state: "running", waitState: "resolved" })}
        canUpdate
        {...handlers}
      />,
    );
    expect(screen.getByTestId("task-chat-working")).toBeTruthy();
    expect(screen.queryByTestId("task-chat-waiting")).toBeNull();
  });

  it("marks an action that needs confirmation like a question", () => {
    render(
      <TaskChatTranscript
        chat={chat(
          [
            {
              id: "act-1",
              kind: "action",
              text: "Start Implement to update PR #58",
              dataJson: JSON.stringify({ state: "proposed", type: "start_automation", automation_name: "Implement" }),
            },
          ],
          { state: "running", waitState: "pending" },
        )}
        canUpdate
        {...handlers}
      />,
    );
    expect(screen.getByTestId("task-chat-message")).toHaveAttribute("data-pending", "true");
    expect(screen.getByText("Needs your confirmation")).toBeTruthy();
    expect(screen.getByTestId("task-chat-waiting")).toHaveTextContent(
      "The assistant is waiting for your confirmation.",
    );
    expect(screen.getByRole("button", { name: "Go to the action" })).toBeTruthy();
  });

  it("marks an open question that needs an answer", () => {
    render(
      <TaskChatTranscript
        chat={chat([
          {
            id: "q1",
            kind: "question",
            text: "Which fix?",
            dataJson: JSON.stringify({
              state: "open",
              questions: [{ prompt: "Which fix?", options: [{ label: "Bump" }, { label: "Wait" }] }],
            }),
          },
        ])}
        canUpdate
        {...handlers}
      />,
    );
    expect(screen.getByTestId("task-chat-question")).toHaveAttribute("data-pending", "true");
    expect(screen.getByText("Needs your answer")).toBeTruthy();
  });

  it("hides an action's text when it only repeats the state", () => {
    render(
      <TaskChatTranscript
        chat={chat([
          {
            id: "action-5",
            kind: "action",
            text: "expired",
            dataJson: JSON.stringify({ state: "expired", type: "start_automation" }),
          },
        ])}
        canUpdate
        {...handlers}
      />,
    );
    expect(screen.queryByText("expired")).toBeNull();
    expect(screen.getByText("This action expired. Ask again.")).toBeTruthy();
  });

  it("shows an expired action without a confirm button", () => {
    render(
      <TaskChatTranscript
        chat={chat([
          {
            id: "action-4",
            kind: "action",
            text: "Start Implement",
            dataJson: JSON.stringify({ state: "expired", type: "start_automation" }),
          },
        ])}
        canUpdate
        {...handlers}
      />,
    );

    expect(screen.getByText("This action expired. Ask again.")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Confirm" })).toBeNull();
  });

  it("shows each answer once on the question card", () => {
    const prompt = "Which copy?";
    const pair = `Question: ${prompt}\nAnswer: Short`;
    render(
      <TaskChatTranscript
        chat={chat([
          {
            id: "q1",
            kind: "question",
            text: prompt,
            dataJson: JSON.stringify({
              state: "answered",
              automation_name: "Planning",
              questions: [{ prompt, answer: "Short", options: [{ label: "Short" }, { label: "Long" }] }],
            }),
          },
          { id: "a1", kind: "answer", text: pair, dataJson: "{}" },
          { id: "d1", kind: "decision", text: pair, dataJson: JSON.stringify({ state: "pinned", source: "question" }) },
        ])}
        canUpdate
        {...handlers}
      />,
    );

    expect(screen.getAllByText(prompt)).toHaveLength(1);
    expect(screen.queryByText(/Question: Which copy\?/)).toBeNull();
    const short = screen.getByRole("button", { name: /Short/ });
    const long = screen.getByRole("button", { name: /Long/ });
    expect(short).toHaveAttribute("aria-pressed", "true");
    expect(short).toBeDisabled();
    expect(long).toHaveAttribute("aria-pressed", "false");
    expect(long).toBeDisabled();
    expect(screen.getByTestId("task-chat-question")).toHaveAttribute("data-state", "closed");
  });

  it("shows the working state after the newest message", () => {
    render(
      <TaskChatTranscript
        chat={chat([{ id: "m1", kind: "user", text: "Plan this" }], { state: "running" })}
        canUpdate
        {...handlers}
      />,
    );

    const log = screen.getByTestId("task-chat-transcript");
    const working = screen.getByTestId("task-chat-working");
    expect(log.lastElementChild).toBe(working);
    expect(within(working).getByRole("status")).toHaveAccessibleName("The assistant is working…");
  });

  it("renders assistant markdown and keeps user text as typed", () => {
    render(
      <TaskChatTranscript
        chat={chat([
          { id: "u1", kind: "user", text: "Use **this** name" },
          { id: "a1", kind: "assistant", text: "**Plan:**\n- First step" },
        ])}
        canUpdate
        {...handlers}
      />,
    );

    expect(screen.getByText("Plan:").tagName).toBe("STRONG");
    expect(screen.getByRole("listitem")).toHaveTextContent("First step");
    expect(screen.getByText("Use **this** name")).toBeTruthy();
  });
});
