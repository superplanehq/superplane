import type { Meta, StoryObj } from "@storybook/react-vite";

import type { FactoriesTaskChat } from "@/api-client";

import { TaskChatTranscript } from "./TaskChatTranscript";

const noop = () => undefined;

function chat(messages: FactoriesTaskChat["messages"], extra: Partial<FactoriesTaskChat> = {}): FactoriesTaskChat {
  return { id: "chat-1", state: "idle", actionsEnabled: true, readOnly: false, messages, ...extra };
}

const meta = {
  title: "Factories/Task chat",
  component: TaskChatTranscript,
  args: {
    canUpdate: true,
    onAnswer: noop,
    onConfirm: noop,
    onReject: noop,
    onUnpin: noop,
  },
} satisfies Meta<typeof TaskChatTranscript>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Empty: Story = { args: { chat: chat([]) } };

export const Discussion: Story = {
  args: {
    chat: chat([
      { id: "u1", kind: "user", text: "Why did the check fail?" },
      { id: "a1", kind: "assistant", text: "The merge check failed because the build did not pass." },
    ]),
  },
};

export const RunningWork: Story = {
  args: {
    chat: chat([
      {
        id: "r1",
        kind: "run_event",
        text: "Implementation started",
        dataJson: JSON.stringify({
          state: "started",
          run_id: "run-1",
          automation_name: "Implement",
          activity: ["Implement is in progress."],
        }),
      },
    ]),
  },
};

export const CompletedGroup: Story = {
  args: {
    chat: chat([
      { id: "r1", kind: "run_event", text: "Planning finished", dataJson: JSON.stringify({ state: "finished" }) },
      { id: "r2", kind: "run_event", text: "Implementation finished", dataJson: JSON.stringify({ state: "finished" }) },
    ]),
  },
};

export const Failure: Story = {
  args: {
    chat: chat([
      {
        id: "r1",
        kind: "run_event",
        text: "Implementation failed",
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
    ]),
    runHref: () => "/runs/canvas-1/run-1",
  },
};

export const OpenQuestion: Story = {
  args: {
    chat: chat([
      {
        id: "q1",
        kind: "question",
        text: "Start implementation?",
        dataJson: JSON.stringify({
          state: "open",
          automation_name: "Planning",
          questions: [{ prompt: "Start implementation?", options: [{ label: "Start implementation" }] }],
        }),
      },
    ]),
  },
};

export const ProposalCard: Story = {
  args: {
    chat: chat([
      {
        id: "c1",
        kind: "action",
        text: "Proposed action",
        dataJson: JSON.stringify({
          state: "proposed",
          type: "start_automation",
          side_effects: { from_stage: "backlog", to_stage: "implement" },
        }),
      },
    ]),
  },
};

export const ExpiredCard: Story = {
  args: {
    chat: chat([
      {
        id: "c2",
        kind: "action",
        text: "Proposed action",
        dataJson: JSON.stringify({ state: "expired", type: "start_automation" }),
      },
    ]),
  },
};

export const ReadOnly: Story = {
  args: {
    chat: chat([{ id: "u1", kind: "user", text: "What happened?" }], {
      readOnly: true,
      actionsEnabled: false,
      decisions: [{ id: "d1", kind: "decision", text: "Keep the current plan" }],
    }),
  },
};
