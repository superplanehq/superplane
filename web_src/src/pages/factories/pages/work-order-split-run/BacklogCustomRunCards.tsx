import { useId, useState, type ReactNode } from "react";

import { ChevronRight } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/utils";

import type { ManualCustomAutomation } from "../../lib/customAutomation";
import { eligibleColumnAutomations } from "../../lib/customAutomationEligibility";
import { CustomAutomationRunAction } from "../CustomAutomationRunAction";
import { automationsFromStages, stageFromPhase } from "./redesign/automationsViewModel";
import { ConsoleAutomationCard } from "./redesign/consoleAutomationCard";
import { NodeIcon } from "./redesign/redesignShared";
import { STAGE_CHIP } from "./redesign/stageBoardTone";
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
    <BacklogAutomationsSection count={automations.length + idleManualAutomations.length}>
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
            <IdleAutomationRow key={automation.id} automation={automation}>
              <CustomAutomationRunAction
                organizationId={organizationId}
                factoryId={factoryId}
                workOrderId={orderId}
                automations={[automation]}
                placement="logs"
              />
            </IdleAutomationRow>
          ))
        : null}
    </BacklogAutomationsSection>
  );
}

type SectionProps = { count: number; children: ReactNode };
type IdleRowProps = { automation: ManualCustomAutomation; children: ReactNode };

/** Start collapsed to leave room for the chat. */
function BacklogAutomationsSection({ count, children }: SectionProps) {
  const [open, setOpen] = useState(false);
  const contentId = useId();
  return (
    <section aria-label="Backlog automations" className="py-3">
      <h2>
        <button
          type="button"
          aria-expanded={open}
          aria-controls={contentId}
          onClick={() => setOpen(!open)}
          className="group -mx-1.5 flex w-[calc(100%+0.75rem)] items-center gap-2 rounded-[4px] px-1.5 py-1 text-left"
        >
          <span className="text-[14px] leading-5 font-semibold text-foreground">Backlog automations</span>
          <Badge variant="secondary" className={STAGE_CHIP}>
            {count}
          </Badge>
          <ChevronRight
            aria-hidden
            className={cn(
              "size-4 text-muted-foreground transition-transform group-hover:text-foreground",
              open && "rotate-90",
            )}
          />
        </button>
      </h2>
      {open ? (
        <div id={contentId} className="mt-1.5 space-y-0.5">
          {children}
        </div>
      ) : null}
    </section>
  );
}

function IdleAutomationRow({ automation, children }: IdleRowProps) {
  return (
    <div className="-mx-1.5 flex min-w-0 items-center gap-2.5 rounded-[4px] px-1.5 py-1.5 transition-colors hover:bg-muted/50 dark:hover:bg-[#202426]">
      <NodeIcon iconSlug={automation.icon} />
      <span className="min-w-0 truncate text-[13px] font-medium text-foreground">{automation.name}</span>
      <span className="ml-auto shrink-0">{children}</span>
    </div>
  );
}
