import type { Meta, StoryObj } from "@storybook/react-vite";
import { useId, useState } from "react";
import { fn } from "storybook/test";
import { http, HttpResponse, delay } from "msw";
import { ComponentStoryShell } from "../../__fixtures__/ComponentStoryShell";
import { withFactoriesTheme } from "../../__fixtures__/factoriesStoryTheme";
import { WorkOrderBoardLane, WorkOrderKanbanBoard } from "../../workOrders/WorkOrderBoardChrome";
import type { ColumnAutomation } from "../../lib/columnAutomations";
import { useColumnAutomationRun } from "@/hooks/useColumnAutomationRun";
import { columnAutomationRowsSubheader } from "../columnAutomationRowsSubheader";
import { StageRunsProvider } from "./StageRunsProvider";
import { lifecycleHandlers } from "./stageRunFixtures";

const stages = [
  { key: "backlog", name: "Backlog" },
  { key: "phase-0", name: "Implement" },
  { key: "verify", name: "Verify" },
  { key: "done", name: "Done" },
];
const openTask = fn();
const openSettings = fn();
const taskNames = [
  "Revoke MCP credentials when an account closes",
  "Expose model thinking capabilities",
  "Reject consumed runner grants",
];

function LifecyclePreview({ scene = 1 }: { scene?: number }) {
  const [task, setTask] = useState<string>();
  const history = [7, 11, 15].includes(scene);
  const runId = scene === 8 ? "failed" : scene === 12 ? "scheduled" : "manual";
  let initialPath = "/";
  if (history) initialPath = `/?stageHistory=backlog&stageRunStatus=${scene === 11 ? "active" : "all"}`;
  if ([4, 8, 12, 14].includes(scene)) initialPath = `/?stageRun=${runId}`;
  return (
    <ComponentStoryShell initialPath={initialPath} className="flex h-screen flex-col bg-background p-6 text-foreground">
      <p className="mb-4 text-sm font-semibold">SuperPlane Prod</p>
      <StageRunsProvider
        organizationId="org"
        factoryId={`lifecycle-${scene}`}
        factoryKey="workspace"
        stages={stages}
        onOpenWorkOrder={(_id, order) => {
          setTask(order?.title);
          openTask(order);
        }}
      >
        <WorkOrderKanbanBoard testId="stage-run-lifecycle">
          {stages.map((stage) => (
            <LifecycleColumn key={stage.key} stage={stage} scene={scene} />
          ))}
        </WorkOrderKanbanBoard>
        {task && (
          <p role="status" className="mt-3 text-sm">
            Opened task: {task}
          </p>
        )}
      </StageRunsProvider>
    </ComponentStoryShell>
  );
}

function LifecycleColumn({ stage, scene }: { stage: (typeof stages)[number]; scene: number }) {
  const run = useColumnAutomationRun("org", `lifecycle-${scene}`, "workspace", "preview-line");
  const backlog = stage.key === "backlog";
  const names = backlog
    ? [
        "Listens to GitHub issues",
        "Listens to Sentry exceptions",
        "Listens to Dependabot alerts",
        "CloudFlare security audit",
        "E2E Pruner",
        "ESLint AutoFix",
        "Plans new tasks",
      ]
    : [
        stage.key === "verify"
          ? "Checks pull requests"
          : stage.key === "done"
            ? "Closes tasks when pull requests merge"
            : "Runs the Implement agent",
      ];
  const automations: ColumnAutomation[] = names.map((name, index) => ({
    id: `${stage.key}-${index}`,
    name,
    kind: "custom",
    trigger: "Manual or automatic",
    action: "Run automation",
    iconSrc: "",
    iconAlt: "",
    iconName: backlog
      ? ["github", "activity", "cpu", "sparkles", "sparkles", "sparkles", "sparkles"][index]
      : stage.key === "phase-0"
        ? "cpu"
        : stage.key === "verify"
          ? "git-branch"
          : "check",
    health: "healthy",
    runningCount: 0,
    catalogId: "custom",
    columnKey: stage.key,
    canvasId: index === 4 ? "pruner" : "eslint",
    canRunNow: backlog && index >= 3 && index <= 5,
  }));
  const [open, setOpen] = useState(!backlog || scene === 1);
  const disclosure = { open, setOpen, contentId: useId() };
  const created = backlog && scene >= 5;
  const tasks = created ? ["Remove unused imports in the board filters", ...taskNames] : taskNames;
  if (backlog && scene >= 13) tasks.unshift("Fix hook dependencies in the task sidebar");
  return (
    <WorkOrderBoardLane
      title={stage.name}
      count={tasks.length}
      emptyDescription="No tasks in this stage."
      tone={stage.key === "phase-0" ? "running" : stage.key === "done" ? "done" : "neutral"}
      subheaderOwnSpacing
      subheader={columnAutomationRowsSubheader({
        title: stage.name,
        stageKey: stage.key,
        automations,
        rowCount: automations.length,
        disclosure,
        onRowAction: (automation) => openSettings(automation),
        onRun: run.onRun,
        runPending: run.runPending,
        runningAutomationId: run.runningAutomationId,
        testId: `scene-${stage.key}`,
      })}
    >
      <div className="flex flex-col gap-2">
        {tasks.map((name) => (
          <article key={name} className="rounded-md border border-border bg-background/40 p-3">
            <p className="text-sm">{name}</p>
            <p className="mt-2 text-xs text-muted-foreground">
              {created && !taskNames.includes(name) ? "ESLint AutoFix · just now" : "1 day ago"}
            </p>
          </article>
        ))}
      </div>
    </WorkOrderBoardLane>
  );
}

const meta = {
  title: "Factories/Stage run lifecycle",
  component: LifecyclePreview,
  decorators: [withFactoriesTheme],
  parameters: { layout: "fullscreen" },
} satisfies Meta<typeof LifecyclePreview>;
export default meta;
type Story = StoryObj<typeof meta>;
const scene = (value: number): Story => ({
  args: { scene: value },
  parameters: { msw: { handlers: lifecycleHandlers(value) } },
});
export const StartFromStage = scene(1);
export const Queued = scene(2);
export const OverlappingRuns = scene(3);
export const InspectProgress = scene(4);
export const TaskCreated = scene(5);
export const Completed = scene(6);
export const History = scene(7);
export const Failed = scene(8);
export const TaskNavigation = scene(9);
export const BusyStage = scene(10);
export const ActiveHistory = scene(11);
export const NoTaskCreated = scene(12);
export const MultipleTasks = scene(13);
export const ChooseTask = scene(14);
export const CompletedMultipleTasks = scene(15);
export const Loading: Story = {
  parameters: {
    msw: {
      handlers: [
        http.get("*/api/v1/factories/:factoryId/stage-runs/summary", async () => {
          await delay("infinite");
          return HttpResponse.json({ stages: [] });
        }),
        ...lifecycleHandlers(1),
      ],
    },
  },
};
export const RecoverableError: Story = {
  parameters: {
    msw: {
      handlers: [
        http.get("*/api/v1/factories/:factoryId/stage-runs/summary", () =>
          HttpResponse.json({ message: "Could not load runs" }, { status: 500 }),
        ),
        ...lifecycleHandlers(1),
      ],
    },
  },
};
