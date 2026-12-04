import type { Meta, StoryObj } from "@storybook/react-vite";
import { delay, http, HttpResponse } from "msw";
import { MemoryRouter } from "react-router";
import type { SplitRunPhase } from "../splitRunMocks";
import { TaskRunsContext, type TaskRunsValue } from "../taskRuns/taskRunsContext";
import { automationsFromStages, stageFromPhase } from "./automationsViewModel";
import { ConsoleAutomationCard } from "./consoleAutomationCard";

const organizationId = "storybook-org";
const taskRuns: TaskRunsValue = {
  organizationId,
  factoryId: "storybook-factory",
  runs: [],
  loadFailed: false,
  refreshing: false,
  canRetry: false,
  openRun: () => console.log("Open run"),
  runDetailsHref: () => undefined,
  refresh: async () => console.log("Refresh runs"),
};

function BacklogAccordion({ running }: { running: boolean }) {
  const status = running ? "running" : "passed";
  const phase: SplitRunPhase = {
    id: "backlog",
    name: "Backlog",
    componentName: "Backlog",
    appId: `storybook-backlog-${status}`,
    status,
    duration: "1m 54s",
    artifacts: [],
    canvasSteps: [],
    stream: [
      {
        id: "backlog-agent",
        at: "12:00:00",
        component: "runnerOpenRouter",
        componentName: "Backlog agent",
        nodeId: "backlog-agent",
        executionId: "backlog-execution",
        status,
      },
    ],
  };
  const [automation] = automationsFromStages([stageFromPhase(phase)]);
  return (
    <MemoryRouter>
      <TaskRunsContext.Provider value={taskRuns}>
        <div className="mx-auto max-w-2xl">
          <ConsoleAutomationCard
            automation={automation}
            phase={phase}
            phases={[phase]}
            organizationId={organizationId}
            expandIdle={false}
            canStopRun={false}
            actionBusy={false}
          />
        </div>
      </TaskRunsContext.Provider>
    </MemoryRouter>
  );
}

function backlogLogHandlers(running: boolean) {
  const api = `/api/v1/canvases/storybook-backlog-${running ? "running" : "passed"}`;
  const logUrl = `${api}/runner-logs`;
  const encoder = new TextEncoder();
  const prompt = (index: number, title: string, note: string, finished: boolean) =>
    encoder.encode(
      [
        { type: "cmd_start", index, kind: "prompt", text: title },
        { type: "line", index, text: note },
        ...(finished ? [{ type: "cmd_end", index, status: "passed", duration_ms: 500 }] : []),
      ]
        .map((record) => JSON.stringify(record) + "\n")
        .join(""),
    );

  return [
    http.get(api, () => HttpResponse.json({ canvas: { spec: { nodes: [] } } })),
    http.get(`${api}/node-executions/backlog-execution/runner-live-logs/session`, () =>
      HttpResponse.json({ backend: "integrated", stream_url: logUrl }),
    ),
    http.get(logUrl, ({ request }) => {
      const headers = {
        "Content-Type": "application/x-ndjson",
        "X-SuperPlane-Log-State": running ? "active" : "archived",
        "X-SuperPlane-Log-Cursor": "backlog-cursor",
      };
      if (new URL(request.url).searchParams.has("after")) return new HttpResponse(null, { status: 204, headers });
      const body = new ReadableStream<Uint8Array>({
        async start(controller) {
          controller.enqueue(prompt(1, "Inspect the task", "I will review the task context.", !running));
          await delay(4000);
          if (request.signal.aborted) return;
          controller.enqueue(
            running
              ? encoder.encode('{"type":"line","index":1,"text":"I found the relevant run."}\n')
              : prompt(2, "Wait for the next message", "The task is ready for review.", true),
          );
          controller.close();
        },
      });
      return new HttpResponse(body, { headers });
    }),
  ];
}

const meta = {
  title: "Pages/Factories/Task console/Backlog accordion",
  component: BacklogAccordion,
  parameters: { layout: "padded" },
} satisfies Meta<typeof BacklogAccordion>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Finished: Story = {
  args: { running: false },
  parameters: { msw: { handlers: backlogLogHandlers(false) } },
};

export const Running: Story = {
  args: { running: true },
  parameters: { msw: { handlers: backlogLogHandlers(true) } },
};
