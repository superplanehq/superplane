import type { ReactNode } from "react";
import type { FactoriesFactoryStageRun } from "@/api-client";
import { Frame, FrameHeader } from "@/components/reui/frame";
import type { ManualCustomAutomation } from "../../../lib/customAutomation";
import { CustomAutomationRunAction } from "../../CustomAutomationRunAction";
import { BacklogRunsSummary, type BacklogRunsLead } from "../taskRuns/BacklogRunsSummary";
import { TaskRunRows } from "../taskRuns/TaskRunRow";
import { taskRunPhaseStatus } from "../taskRuns/taskRuns";
import type { ConsoleAutomation } from "./automationsViewModel";
import { cn } from "@/lib/utils";
import { useStageBoardLayout } from "../taskRuns/taskRunsContext";
import { NodeIcon } from "./redesignShared";
import { STAGE_CARD, STAGE_TITLE } from "./stageBoardTone";

/** Agent cards first, then one row per automation run. */
export function ColumnRunList({
  automations,
  taskRuns,
  collapsed,
  renderCard,
}: {
  automations: ConsoleAutomation[];
  taskRuns: FactoriesFactoryStageRun[];
  collapsed: boolean;
  renderCard: (automation: ConsoleAutomation) => ReactNode;
}) {
  const list = (
    <>
      {automations.map(renderCard)}
      <TaskRunRows runs={taskRuns} variant="timeline" belowCard={automations.length > 0} />
    </>
  );
  if (!collapsed) return list;
  return (
    <BacklogRunsSummary lead={earliestRun(automations, taskRuns)} total={automations.length + taskRuns.length}>
      {list}
    </BacklogRunsSummary>
  );
}

function earliestRun(automations: ConsoleAutomation[], taskRuns: FactoriesFactoryStageRun[]): BacklogRunsLead {
  const leads: BacklogRunsLead[] = [
    ...automations.map((automation) => ({
      name: automation.name,
      startedAt: automation.runs[0]?.startedAt ?? automation.latest.startedAt,
      status: automation.latest.status,
    })),
    ...taskRuns.map((run) => ({
      name: run.automationName || "Automation",
      startedAt: run.run?.createdAt,
      status: taskRunPhaseStatus(run.status),
    })),
  ];
  const startedAt = (lead: BacklogRunsLead) => Date.parse(lead.startedAt ?? "") || Infinity;
  return leads.reduce((first, lead) => (startedAt(lead) < startedAt(first) ? lead : first));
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
