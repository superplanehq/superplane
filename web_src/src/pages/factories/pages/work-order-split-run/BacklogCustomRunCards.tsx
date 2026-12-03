import type { ReactNode } from "react";

import { Frame, FrameHeader } from "@/components/reui/frame";
import { Badge } from "@/components/ui/badge";

import type { ManualCustomAutomation } from "../../lib/customAutomation";
import { eligibleColumnAutomations } from "../../lib/customAutomationEligibility";
import { CustomAutomationRunAction } from "../CustomAutomationRunAction";
import { automationsFromStages, stageFromPhase } from "./redesign/automationsViewModel";
import { ConsoleAutomationCard } from "./redesign/consoleAutomationCard";
import { NodeIcon } from "./redesign/redesignShared";
import { STAGE_CHIP } from "./redesign/stageBoardTone";
import type { SplitRunFixture } from "./splitRunMocks";
import { useStageBoardLayout } from "./taskRuns/taskRunsContext";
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
  const stageBoard = useStageBoardLayout();
  const { organizationId, factoryId, orderId } = identity;
  const phases = fixture.phases.filter((phase) => phase.id.startsWith("backlog-custom-"));
  const automations = automationsFromStages(phases.map(stageFromPhase));
  const eligibleManualAutomations = canUpdate
    ? eligibleColumnAutomations(manualCustomAutomations, "backlog", fixture)
    : [];
  const runAppIds = new Set(phases.map((phase) => phase.appId));
  const idleManualAutomations = eligibleManualAutomations.filter((automation) => !runAppIds.has(automation.id));
  if (automations.length === 0 && idleManualAutomations.length === 0) return null;
  const Section = stageBoard ? StageAutomationsSection : ClassicAutomationsSection;
  const IdleRow = stageBoard ? StageIdleRow : ClassicIdleRow;
  return (
    <Section count={automations.length + idleManualAutomations.length}>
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
            <IdleRow key={automation.id} automation={automation}>
              <CustomAutomationRunAction
                organizationId={organizationId}
                factoryId={factoryId}
                workOrderId={orderId}
                automations={[automation]}
                placement="logs"
              />
            </IdleRow>
          ))
        : null}
    </Section>
  );
}

type SectionProps = { count: number; children: ReactNode };
type IdleRowProps = { automation: ManualCustomAutomation; children: ReactNode };

function ClassicAutomationsSection({ children }: SectionProps) {
  return (
    <section aria-label="Backlog automations" className="space-y-3 py-4">
      <h2 className="text-sm font-medium">Backlog automations</h2>
      {children}
    </section>
  );
}

function ClassicIdleRow({ automation, children }: IdleRowProps) {
  return (
    <Frame variant="default" spacing="sm" stacked dense>
      <FrameHeader className="flex min-w-0 flex-row items-center gap-2 py-2">
        <NodeIcon iconSlug={automation.icon} />
        <span className="truncate text-[13px] font-medium text-foreground">{automation.name}</span>
        <span className="ml-auto">{children}</span>
      </FrameHeader>
    </Frame>
  );
}

/** The stage board groups the automations in one card with a row for each automation. */
function StageAutomationsSection({ count, children }: SectionProps) {
  return (
    <section aria-label="Backlog automations" className="py-4">
      <div className="overflow-hidden rounded-[6px] border border-border bg-muted/20 dark:border-[#2C3032] dark:bg-[#1A1D1F]">
        <div className="flex items-center gap-2 border-b border-border px-3.5 py-2.5 dark:border-[#2C3032]">
          <h2 className="text-[14px] leading-5 font-semibold text-foreground">Backlog automations</h2>
          <Badge variant="secondary" className={STAGE_CHIP}>
            {count}
          </Badge>
        </div>
        <div className="divide-y divide-border dark:divide-[#2C3032] [&>[data-slot=frame]]:m-2.5">{children}</div>
      </div>
    </section>
  );
}

function StageIdleRow({ automation, children }: IdleRowProps) {
  return (
    <div className="flex min-w-0 items-center gap-2.5 px-3.5 py-2.5 transition-colors hover:bg-muted/40 dark:hover:bg-[#202426]">
      <NodeIcon iconSlug={automation.icon} />
      <span className="min-w-0 truncate text-[13px] font-medium text-foreground">{automation.name}</span>
      <span className="ml-auto shrink-0">{children}</span>
    </div>
  );
}
