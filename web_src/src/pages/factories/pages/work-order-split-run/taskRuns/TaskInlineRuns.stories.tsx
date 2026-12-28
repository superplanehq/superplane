import type { Meta, StoryObj } from "@storybook/react-vite";
import type { ReactNode } from "react";
import { expect, fn, userEvent, within } from "storybook/test";

import { PermissionsContext } from "@/contexts/permissionsContextState";
import { usePermissions } from "@/contexts/usePermissions";
import { ComponentStoryShell } from "../../../__fixtures__/ComponentStoryShell";
import { withFactoriesTheme } from "../../../__fixtures__/factoriesStoryTheme";
import type { CreateWithAgentView } from "../../createWithAgentTypes";
import { AutomationsConsoleVariant } from "../redesign/AutomationsConsoleVariant";
import { LiveHeaderSpendProvider } from "../liveHeaderSpendContext";
import type { SplitRunFixture } from "../splitRunMocks";
import { SPLIT_RUN_RUNNING } from "../splitRunRunningFixture";
import { WorkOrderIntentDocument } from "../WorkOrderIntentDocument";
import { taskInlineRunsHandlers, type TaskInlineRunsScene } from "./taskInlineRunsFixtures";
import { TaskRunsProvider } from "./TaskRunsProvider";

const PLANNING_VIEW: CreateWithAgentView = {
  repository: "acme/payments",
  machineStatus: "waiting",
  canvasId: "planning-app",
  canvasRunId: "planning-run",
  executionId: "planning-execution",
  messages: [
    {
      id: "agent-1",
      kind: "text",
      role: "agent",
      text: "Retries currently get a new request ID. I drafted a plan to reuse a stable key and test a replay of the same refund.",
    },
  ],
  composer: "",
  created: [],
  right: { kind: "empty" },
  endConfirmOpen: false,
  selectableModelKey: "",
  refining: false,
};

const VERIFY_FIXTURE: SplitRunFixture = {
  ...SPLIT_RUN_RUNNING,
  phases: SPLIT_RUN_RUNNING.phases.map((phase) => ({ ...phase, status: "passed" as const })),
};

type TaskRunsProps = {
  scene: TaskInlineRunsScene;
  phases: SplitRunFixture["phases"];
  children: () => ReactNode;
};

function TaskRuns({ scene, phases, children }: TaskRunsProps) {
  const permissions = usePermissions();
  const canReadCanvases = (resource: string, action: string) => resource === "canvases" && action === "read";
  return (
    <PermissionsContext.Provider value={{ ...permissions, canAct: canReadCanvases, hasPermission: canReadCanvases }}>
      <TaskRunsProvider
        organizationId="org"
        factoryId="factory"
        factoryKey="payments"
        orderId={`task-inline-runs-${scene}`}
        orderNumber="104"
        phases={phases}
        canRetry
      >
        {children}
      </TaskRunsProvider>
    </PermissionsContext.Provider>
  );
}

function PlanningChat({ scene }: { scene: TaskInlineRunsScene }) {
  return (
    <TaskRuns scene={scene} phases={[]}>
      {() => (
        <div className="mx-auto h-[720px] max-w-[760px] overflow-hidden rounded-lg border border-border bg-background">
          <WorkOrderIntentDocument
            title="Ship idempotent refund retries"
            description="Retries of a failed refund must not refund the customer twice."
            artifacts={[]}
            analysis={{
              organizationId: "org",
              factoryId: "factory",
              view: PLANNING_VIEW,
              composer: scene === 3 ? "Use the original refund attempt" : "",
              canSend: true,
              onComposerChange: fn(),
              onSend: fn(),
              onSubmitSurvey: fn(),
            }}
          />
        </div>
      )}
    </TaskRuns>
  );
}

function TaskTimeline({ scene }: { scene: TaskInlineRunsScene }) {
  const fixture = scene === 4 ? SPLIT_RUN_RUNNING : VERIFY_FIXTURE;
  return (
    <TaskRuns scene={scene} phases={fixture.phases}>
      {() => (
        <div className="mx-auto max-w-[1100px] rounded-lg border border-border bg-background p-4">
          <LiveHeaderSpendProvider>
            <AutomationsConsoleVariant
              fixture={fixture}
              source={fixture.source}
              organizationId="org"
              factoryId="factory"
              orderId={`task-inline-runs-${scene}`}
            />
          </LiveHeaderSpendProvider>
        </div>
      )}
    </TaskRuns>
  );
}

const meta = {
  title: "Factories/Pages/Task Split Run/Inline automation runs",
  parameters: { layout: "fullscreen" },
  decorators: [
    withFactoriesTheme,
    (Story) => (
      <ComponentStoryShell className="min-h-svh bg-muted/40 p-6 text-foreground">
        <Story />
      </ComponentStoryShell>
    ),
  ],
} satisfies Meta;

export default meta;

type Story = StoryObj<typeof meta>;

export const Acknowledgment: Story = {
  name: "01 — The acknowledgment appears in chat",
  parameters: { msw: { handlers: taskInlineRunsHandlers(1) } },
  render: () => <PlanningChat scene={1} />,
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await expect(await canvas.findByRole("link", { name: /View comment/ })).toBeVisible();
  },
};

export const RunArrivesWhilePlanning: Story = {
  name: "02 — A webhook run arrives while planning",
  parameters: { msw: { handlers: taskInlineRunsHandlers(2) } },
  render: () => <PlanningChat scene={2} />,
};

export const RunsKeepArriving: Story = {
  name: "03 — Each delivery gets its own row",
  parameters: { msw: { handlers: taskInlineRunsHandlers(3) } },
  render: () => <PlanningChat scene={3} />,
};

export const WebhookDuringImplementation: Story = {
  name: "04 — A webhook arrives during implementation",
  parameters: { msw: { handlers: taskInlineRunsHandlers(4) } },
  render: () => <TaskTimeline scene={4} />,
};

export const PreviewDeployments: Story = {
  name: "05 — Preview deployments under Verify",
  parameters: { msw: { handlers: taskInlineRunsHandlers(5) } },
  render: () => <TaskTimeline scene={5} />,
};

export const FailedRun: Story = {
  name: "06 — A run fails",
  parameters: { msw: { handlers: taskInlineRunsHandlers(6) } },
  render: () => <TaskTimeline scene={6} />,
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await userEvent.click(await canvas.findByTestId("task-run-row-preview-202"));
    await expect(await canvas.findByRole("button", { name: "Retry run" })).toBeVisible();
  },
};
