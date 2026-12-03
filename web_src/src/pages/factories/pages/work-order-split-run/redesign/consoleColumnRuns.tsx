import type { ReactNode } from "react";
import type { FactoriesFactoryStageRun } from "@/api-client";
import { Frame, FrameHeader } from "@/components/reui/frame";
import { isActiveStageRun } from "@/hooks/useFactoryStageRuns";
import type { ManualCustomAutomation } from "../../../lib/customAutomation";
import { CustomAutomationRunAction } from "../../CustomAutomationRunAction";
import { BacklogRunsSummary, type BacklogRunsLead } from "../taskRuns/BacklogRunsSummary";
import { TaskRunRows } from "../taskRuns/TaskRunRow";
import { taskRunPhaseStatus } from "../taskRuns/taskRuns";
import type { ConsoleAutomation } from "./automationsViewModel";
import { plainRunTitle } from "./consoleCardText";
import { cn } from "@/lib/utils";
import { useStageBoardLayout } from "../taskRuns/taskRunsContext";
import { NodeIcon } from "./redesignShared";
import { STAGE_CARD, STAGE_TITLE } from "./stageBoardTone";

function hasActiveColumnRuns(automations: ConsoleAutomation[], taskRuns: FactoriesFactoryStageRun[]): boolean {
  return (
    taskRuns.some(isActiveStageRun) ||
    automations.some((automation) =>
      automation.runs.some((run) => run.status === "running" || run.status === "waiting" || run.status === "pending"),
    )
  );
}

/** Agent cards first, then one row per automation run. */
export function ColumnRunList({
  automations,
  taskRuns,
  summaryRunCount,
  renderCard,
}: {
  automations: ConsoleAutomation[];
  taskRuns: FactoriesFactoryStageRun[];
  summaryRunCount?: number;
  renderCard: (automation: ConsoleAutomation) => ReactNode;
}) {
  const list = (
    <>
      {automations.map(renderCard)}
      <TaskRunRows runs={taskRuns} variant="timeline" belowCard={automations.length > 0} />
    </>
  );
  if (summaryRunCount === undefined || summaryRunCount < 2 || hasActiveColumnRuns(automations, taskRuns)) return list;
  return (
    <BacklogRunsSummary lead={earliestRun(automations, taskRuns)} total={summaryRunCount}>
      {list}
    </BacklogRunsSummary>
  );
}

function earliestRun(automations: ConsoleAutomation[], taskRuns: FactoriesFactoryStageRun[]): BacklogRunsLead {
  const leads: BacklogRunsLead[] = [
    ...automations.flatMap((automation) =>
      automation.runs.map((run) => ({
        name: run.name.trim() ? plainRunTitle(run.name) : automation.name,
        startedAt: run.startedAt,
        status: run.status,
      })),
    ),
    ...taskRuns.map((run) => ({
      name: run.automationName || "Automation",
      startedAt: run.run?.createdAt,
      status: taskRunPhaseStatus(run.status),
    })),
  ];
  return leads.reduce((first, lead) => (runStartTime(lead) < runStartTime(first) ? lead : first));
}

function runStartTime(run: BacklogRunsLead): number {
  const timestamp = Date.parse(run.startedAt ?? "");
  return Number.isNaN(timestamp) ? Infinity : timestamp;
}

export function IdleManualAutomation({
  automation,
  organizationId,
  factoryId,
  orderId,
}: {
  automation: ManualCustomAutomation;
  organizationId: string;
  factoryId: string;
  orderId: string;
}) {
  const stageBoard = useStageBoardLayout();
  return (
    <Frame
      variant="default"
      spacing="sm"
      stacked
      dense
      className={stageBoard ? STAGE_CARD : "[--frame-radius:var(--radius-lg)]"}
    >
      <FrameHeader className={cn("flex min-w-0 flex-row items-center gap-2", stageBoard ? "py-[9px]" : "py-2")}>
        <NodeIcon iconSlug={automation.icon} />
        <span className={cn("truncate font-medium text-foreground", stageBoard ? STAGE_TITLE : "text-[13px]")}>
          {automation.name}
        </span>
        <span className="ml-auto">
          <CustomAutomationRunAction
            organizationId={organizationId}
            factoryId={factoryId}
            workOrderId={orderId}
            automations={[automation]}
            placement="logs"
          />
        </span>
      </FrameHeader>
    </Frame>
  );
}
