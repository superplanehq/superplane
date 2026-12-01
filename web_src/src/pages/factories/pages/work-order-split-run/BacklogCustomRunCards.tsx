import { Frame, FrameHeader } from "@/components/reui/frame";

import type { ManualCustomAutomation } from "../../lib/customAutomation";
import { eligibleColumnAutomations } from "../../lib/customAutomationEligibility";
import { CustomAutomationRunAction } from "../CustomAutomationRunAction";
import { automationsFromStages, stageFromPhase } from "./redesign/automationsViewModel";
import { ConsoleAutomationCard } from "./redesign/consoleAutomationCard";
import { NodeIcon } from "./redesign/redesignShared";
import type { SplitRunFixture } from "./splitRunMocks";
import type { SplitRunFooterActions } from "./useSplitRunFooterActions";

export function BacklogCustomRunCards({
  fixture,
  canUpdate,
  footerActions,
  manualCustomAutomations = [],
  ...identity
}: {
  fixture: SplitRunFixture;
  canUpdate: boolean;
  footerActions: SplitRunFooterActions;
  manualCustomAutomations?: readonly ManualCustomAutomation[];
  organizationId?: string;
  factoryId?: string;
  factoryKey?: string;
  orderId?: string;
  orderNumber?: string;
}) {
  const { organizationId, factoryId, orderId } = identity;
  const phases = fixture.phases.filter((phase) => phase.id.startsWith("backlog-custom-"));
  const automations = automationsFromStages(phases.map(stageFromPhase));
  const eligibleManualAutomations = canUpdate
    ? eligibleColumnAutomations(manualCustomAutomations, "backlog", fixture)
    : [];
  const runAppIds = new Set(phases.map((phase) => phase.appId));
  const idleManualAutomations = eligibleManualAutomations.filter((automation) => !runAppIds.has(automation.id));
  if (automations.length === 0 && idleManualAutomations.length === 0) return null;
  return (
    <section aria-label="Backlog automations" className="space-y-3 py-4">
      <h2 className="text-sm font-medium">Backlog automations</h2>
      {automations.map((automation) => (
        <ConsoleAutomationCard
          key={automation.id}
          automation={automation}
          phase={phases.find((phase) => phase.id === automation.latest.id)}
          phases={phases}
          {...identity}
          expandIdle={false}
          canStopRun={Boolean(canUpdate && organizationId && factoryId && orderId)}
          actionBusy={footerActions.busy}
          onStopRun={(run) => void footerActions.handleStopAutomation(run)}
          manualRun={eligibleManualAutomations.find((entry) => entry.id === automation.latest.appId)}
        />
      ))}
      {organizationId && factoryId && orderId
        ? idleManualAutomations.map((automation) => (
            <Frame key={automation.id} variant="default" spacing="sm" stacked dense>
              <FrameHeader className="flex min-w-0 flex-row items-center gap-2 py-2">
                <NodeIcon iconSlug={automation.icon} />
                <span className="truncate text-[13px] font-medium text-foreground">{automation.name}</span>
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
          ))
        : null}
    </section>
  );
}
