import { Button } from "@/components/ui/button";
import { ChevronDown, ChevronUp } from "lucide-react";
import type { ReactNode } from "react";

import { PhaseAgentUsageProvider } from "../phaseAgentUsageContext";
import type { SplitRunPhase } from "../splitRunMocks";
import type { ConsoleAutomation } from "./automationsViewModel";
import { LiveAgentSteps } from "./LiveAgentSteps";

/** The latest run as a short live log. The full tabs open on request. */
export function CompactRunBody({
  automation,
  phase,
  organizationId,
  onShowDetails,
  actions,
}: {
  automation: ConsoleAutomation;
  phase?: SplitRunPhase;
  organizationId?: string;
  onShowDetails: () => void;
  /** Stop and Retry stay on the short log. */
  actions: ReactNode;
}) {
  return (
    <PhaseAgentUsageProvider>
      <div className="space-y-2" data-testid={`redesign-compact-run-${automation.id}`}>
        <LiveAgentSteps
          stage={automation.latest}
          phase={phase}
          organizationId={organizationId}
          compact
          reportUsage={false}
        />
        <div className="flex items-center gap-2">
          <RunDetailsToggle expanded={false} onToggle={onShowDetails} />
          {actions}
        </div>
      </div>
    </PhaseAgentUsageProvider>
  );
}

export function RunDetailsToggle({ expanded, onToggle }: { expanded: boolean; onToggle: () => void }) {
  const Icon = expanded ? ChevronUp : ChevronDown;
  return (
    <Button
      type="button"
      size="xs"
      variant="ghost"
      className="-ml-2 gap-1 text-muted-foreground"
      aria-expanded={expanded}
      onClick={onToggle}
    >
      {expanded ? "Show summary" : "Show run details"}
      <Icon className="size-3.5" aria-hidden />
    </Button>
  );
}
