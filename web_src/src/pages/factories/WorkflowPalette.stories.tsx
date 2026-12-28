import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { MemoryRouter } from "react-router";
import { withFactoriesTheme } from "./__fixtures__/factoriesStoryTheme";
import { getWorkOrderDisplayStatusMeta, type WorkOrderDisplayStatus } from "./lib/workOrderProgress";
import { ColumnLaneMenu } from "./pages/ColumnLaneMenu";
import { lineBoardColumnLaneProps, type LineBoardColumnColorId } from "./pages/lineBoardColumnColors";
import "./pages/stageRuns/stageRuns.css";
import { WorkOrderBoardLane, WorkOrderKanbanBoard } from "./workOrders/WorkOrderBoardChrome";

const stages: { title: string; color: LineBoardColumnColorId; status: WorkOrderDisplayStatus; task: string }[] = [
  { title: "Backlog", color: "slate", status: "draft", task: "Prepare the implementation plan" },
  { title: "Implement", color: "sky", status: "running", task: "Add repository notifications" },
  { title: "Verify", color: "yellow", status: "waiting", task: "Review the pull request" },
  { title: "Triage", color: "teal", status: "draft", task: "Confirm the reported issue" },
  { title: "Approve", color: "purple", status: "waiting", task: "Approve the release" },
  { title: "Done", color: "lime", status: "completed", task: "Connect the issue tracker" },
];

const views = [
  ["vivid", "Vivid"],
  ["dim", "Soft"],
  ["borders", "Bordered"],
  ["off", "Off"],
] as const;

function WorkflowPalette({ empty = false }: { empty?: boolean }) {
  const [colors, setColors] = useState<Record<string, LineBoardColumnColorId | null>>(() =>
    Object.fromEntries(stages.map(({ title, color }) => [title, color])),
  );

  return (
    <div className="space-y-6 p-6">
      {views.map(([view, label]) => (
        <section key={view}>
          <h1 className="mb-3 text-sm font-semibold">{label}</h1>
          <div className="flex h-64">
            <WorkOrderKanbanBoard testId={`palette-${view}`} surface="stages">
              {stages.map((stage) => {
                const status = getWorkOrderDisplayStatusMeta(stage.status);
                const colorId = colors[stage.title];
                return (
                  <WorkOrderBoardLane
                    key={stage.title}
                    title={stage.title}
                    count={empty ? 0 : 1}
                    emptyDescription="Nothing here."
                    subheader={<p className="text-xs text-muted-foreground">{empty ? "0 tasks" : "1 task"}</p>}
                    actions={
                      <ColumnLaneMenu
                        title={stage.title}
                        testId={`palette-${view}-${stage.title}-menu`}
                        colorId={colorId}
                        onColorChange={(color) => {
                          console.log("Change column color", { column: stage.title, color });
                          setColors((current) => ({ ...current, [stage.title]: color }));
                        }}
                      />
                    }
                    {...lineBoardColumnLaneProps(colorId, view)}
                  >
                    <article className="rounded-md border border-border bg-card p-3">
                      <p className="mb-3 text-sm font-medium">{stage.task}</p>
                      <span
                        className={`inline-flex items-center gap-1.5 rounded-full border px-2 py-0.5 text-xs ${status.className}`}
                      >
                        <span className={`size-1.5 rounded-full ${status.dotClassName}`} />
                        {status.label}
                      </span>
                    </article>
                  </WorkOrderBoardLane>
                );
              })}
            </WorkOrderKanbanBoard>
          </div>
        </section>
      ))}
    </div>
  );
}

const meta = {
  title: "Factories/Design System/Workflow Palette",
  component: WorkflowPalette,
  decorators: [
    withFactoriesTheme,
    (Story) => (
      <MemoryRouter>
        <Story />
      </MemoryRouter>
    ),
  ],
  parameters: { layout: "fullscreen" },
} satisfies Meta<typeof WorkflowPalette>;
export default meta;
type Story = StoryObj<typeof meta>;
export const Light: Story = { globals: { theme: "light" } };
export const Dark: Story = { globals: { theme: "dark" } };
export const EmptyDark: Story = { globals: { theme: "dark" }, args: { empty: true } };
