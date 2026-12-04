import type { Meta, StoryObj } from "@storybook/react-vite";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";
import { TaskChatHistory } from "./TaskChatHistory";
import { taskChatHistory } from "./taskChatHistoryModel";
import type { SplitRunPhase } from "./splitRunMocks";

const queryClient = new QueryClient({ defaultOptions: { queries: { enabled: false, retry: false } } });
const started = Date.now();
const names = [
  "Planning",
  "Planning",
  "Implement",
  "Fix PR checks",
  "Merge confidence",
  "Fix PR checks",
  "Merge confidence",
  "Fix PR checks",
  "Merge confidence",
  "Address PR feedback",
  "Merge confidence",
  "Address PR feedback",
  "Merge confidence",
];
const phases: SplitRunPhase[] = names.map((name, index) => ({
  id: `run-${index}`,
  runId: `run-${index}`,
  appId: name,
  name,
  componentName: name,
  status: "passed",
  duration: "",
  startedAt: new Date(started + index * 60_000).toISOString(),
  stream: [],
  canvasSteps: [],
  artifacts: [],
  checks:
    name === "Merge confidence"
      ? [
          {
            id: "risk",
            name: "Risk",
            score: 1,
            maxScore: 3,
            level: "positive",
            summary: "The change is limited to the task chat.",
          },
        ]
      : [],
}));
const entries = taskChatHistory({
  phases,
  messages: [
    {
      id: "answer",
      kind: "text",
      role: "user",
      text: "Keep completed runs collapsed. Show questions immediately.",
      createdAtMs: started + 30_000,
    },
  ],
});
const meta = {
  title: "Factories/Task chat/Run history",
  component: TaskChatHistory,
  decorators: [
    (Story) => (
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <div className="mx-auto max-w-3xl bg-background p-6 text-foreground">
            <Story />
          </div>
        </MemoryRouter>
      </QueryClientProvider>
    ),
  ],
  args: { organizationId: "", entries },
} satisfies Meta<typeof TaskChatHistory>;
export default meta;
type Story = StoryObj<typeof meta>;
export const CompletedHistory: Story = {};
export const BackgroundRun: Story = {
  args: {
    entries: taskChatHistory({
      phases: [
        ...phases,
        {
          ...phases[0],
          id: "active",
          runId: "active",
          componentName: "Address PR feedback",
          startedAt: new Date(started + 900_000).toISOString(),
          status: "running",
        },
      ],
      messages: [],
    }),
  },
};
export const NeedsAnswer: Story = {
  args: {
    entries: taskChatHistory({
      phases: phases.slice(0, 1),
      messages: [],
      pendingPlanningRunId: "run-0",
      planningCanvasId: "Planning",
      planningMessages: [
        {
          id: "question",
          kind: "text",
          role: "agent",
          text: "Should completed runs stay collapsed?",
          createdAtMs: started + 1,
        },
      ],
    }),
    question: <p className="text-sm">Should completed runs stay collapsed?</p>,
  },
};
export const FailedRun: Story = {
  args: {
    entries: taskChatHistory({
      phases: [
        {
          ...phases[0],
          status: "failed",
          stream: [
            {
              id: "error",
              componentName: "Planning",
              at: "",
              status: "failed",
              detail: "Provider credentials expired. Update the provider connection and retry.",
            },
          ],
        },
      ],
      messages: [],
    }),
  },
};
export const Empty: Story = { args: { entries: [] } };
