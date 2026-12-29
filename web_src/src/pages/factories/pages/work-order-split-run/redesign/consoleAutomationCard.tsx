import { Frame, FrameHeader, FramePanel } from "@/components/reui/frame";
import { cn } from "@/lib/utils";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/ui/collapsible";
import { ChevronRight } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";

import { type SplitRunPhase, type SplitRunPhaseStatus } from "../splitRunMocks";
import type { ManualCustomAutomation } from "../../../lib/customAutomation";
import { CustomAutomationRunAction } from "../../CustomAutomationRunAction";
import { useSplitRunLiveCanvas } from "../useSplitRunLiveCanvas";
import { AutomationCardBody } from "./AutomationCardBody";
import {
  consoleCanStop,
  consoleHeaderStatus,
  consoleStopRunId,
  runMetaLine,
  type ConsoleDisplayStatus,
  type ConsoleRunTiming,
} from "./consoleCardText";
import { StepOutputCounts } from "./consoleOutputChips";
import type { ConsoleAutomation } from "./automationsViewModel";
import { META_TEXT_CLASSNAME } from "./redesignFormat";
import { PlainStatusGlyph } from "./redesignShared";
import { STAGE_CARD, STAGE_TITLE } from "./stageBoardTone";

function isLiveAutomationStatus(status: ConsoleDisplayStatus): boolean {
  return status === "running" || status === "waiting" || status === "queued";
}

function useCardExpansion(live: boolean, expandIdle: boolean, linked: boolean) {
  const card = useRef<HTMLDivElement>(null);
  const [open, setOpen] = useState(live || expandIdle || linked);
  const closedByUser = useRef(false);
  useEffect(() => {
    if (linked) card.current?.scrollIntoView({ block: "nearest" });
  }, [linked]);
  useEffect(() => {
    if (live) {
      setOpen(true);
      return;
    }
    if (closedByUser.current) {
      setOpen(false);
      return;
    }
    if (linked) {
      setOpen(true);
      return;
    }
    if (expandIdle) {
      return;
    }
    setOpen(false);
  }, [expandIdle, live, linked]);
  const handleOpenChange = (next: boolean) => {
    closedByUser.current = !next;
    setOpen(next);
  };
  return { card, open, handleOpenChange };
}

export function ConsoleAutomationCard({
  automation,
  phase,
  phases,
  organizationId,
  factoryId,
  orderId,
  factoryKey,
  orderNumber,
  expandIdle,
  reviewRunId,
  canStopRun,
  actionBusy,
  onStopRun,
  onRerunStep,
  onRestartRun,
  manualRun,
}: {
  automation: ConsoleAutomation;
  phase?: SplitRunPhase;
  phases: SplitRunPhase[];
  organizationId?: string;
  factoryId?: string;
  orderId?: string;
  factoryKey?: string;
  orderNumber?: string;
  /** True for the current-column card on a draft that has not started a run. */
  expandIdle: boolean;
  reviewRunId?: string | null;
  canStopRun: boolean;
  actionBusy: boolean;
  onStopRun?: (run: { appId: string; runId: string }) => void;
  onRerunStep?: (phase: SplitRunPhase) => void;
  onRestartRun?: () => void;
  manualRun?: ManualCustomAutomation;
}) {
  const { latest } = automation;
  const { queuedIds, timing, report } = useAgentQueueReports();
  const headerStatus = consoleHeaderStatus(automation.runs, queuedIds);
  const stopping = useStopRequested(latest.status, actionBusy);
  const shownStatus: ConsoleDisplayStatus = stopping.active && latest.status === "running" ? "cancelled" : headerStatus;
  const phaseStatus = shownPhaseStatus(shownStatus);
  const shownPhase = phase && phaseStatus !== phase.status ? { ...phase, status: phaseStatus } : phase;
  const live = isLiveAutomationStatus(shownStatus);
  const ticking =
    headerStatus === "running" && [...timing.values()].some((entry) => entry.workStartedAt && !entry.workEndedAt);
  const now = useTickingNow(ticking);
  const linkedPhase = reviewRunId ? phases.find((entry) => entry.runId === reviewRunId) : undefined;
  const linkedRun = automation.runs.find((run) => run.id === linkedPhase?.id);
  const { card, open, handleOpenChange } = useCardExpansion(live, expandIdle, Boolean(linkedRun));
  const stopPhase = phaseForStop(phases, automation.runs, queuedIds) ?? shownPhase;
  const stopRun = cardStopRun({
    canStopRun,
    onStopRun,
    shownStatus,
    runs: automation.runs,
    queuedIds,
    stopPhase,
    requestStop: stopping.request,
  });
  const retry = cardRetry(canStopRun, shownStatus, shownPhase, onRerunStep, onRestartRun);
  return (
    <Frame
      ref={card}
      variant="default"
      spacing="sm"
      stacked
      dense
      className={STAGE_CARD}
      data-testid={`redesign-console-automation-${automation.id}`}
    >
      {probedPhases(phases, automation, timing).map((entry) => (
        <AgentQueueProbe key={entry.id} organizationId={organizationId} phase={entry} onQueue={report} />
      ))}
      <Collapsible open={open} onOpenChange={handleOpenChange} className="group/collapsible">
        <ConsoleCardHeader
          automation={automation}
          shownStatus={shownStatus}
          shownPhase={shownPhase}
          timer={shownStatus === "queued" ? "" : runMetaLine(latest, automation.runs, timing, now)}
          queueSummary={mixedQueueSummary(automation.runs, queuedIds)}
          runAction={logsRunAction(manualRun, organizationId, factoryId, orderId)}
        />
        <CollapsibleContent>
          <FramePanel className="space-y-3">
            <AutomationCardBody
              key={linkedRun?.id}
              linkedPhaseId={linkedRun?.id}
              queued={shownStatus === "queued"}
              automation={automation}
              phase={shownPhase}
              phases={phases.map((entry) => (entry.id === latest.id && shownPhase ? shownPhase : entry))}
              organizationId={organizationId}
              factoryId={factoryId}
              orderId={orderId}
              factoryKey={factoryKey}
              orderNumber={orderNumber}
              onStop={stopRun}
              onRetry={retry}
              actionBusy={actionBusy}
            />
          </FramePanel>
        </CollapsibleContent>
      </Collapsible>
    </Frame>
  );
}

function cardRetry(
  canStopRun: boolean,
  status: ConsoleDisplayStatus,
  phase?: SplitRunPhase,
  onRerunStep?: (phase: SplitRunPhase) => void,
  onRestartRun?: () => void,
) {
  if (!canStopRun || status !== "failed") return undefined;
  if (onRerunStep && phase?.stepIndex != null) return () => onRerunStep(phase);
  return onRestartRun;
}

function logsRunAction(
  manualRun: ManualCustomAutomation | undefined,
  organizationId?: string,
  factoryId?: string,
  orderId?: string,
) {
  if (!manualRun || !organizationId || !factoryId || !orderId) {
    return undefined;
  }
  return (
    <CustomAutomationRunAction
      organizationId={organizationId}
      factoryId={factoryId}
      workOrderId={orderId}
      automations={[manualRun]}
      placement="logs"
    />
  );
}

function cardStopRun({
  canStopRun,
  onStopRun,
  shownStatus,
  runs,
  queuedIds,
  stopPhase,
  requestStop,
}: {
  canStopRun: boolean;
  onStopRun?: (run: { appId: string; runId: string }) => void;
  shownStatus: ConsoleDisplayStatus;
  runs: ConsoleAutomation["runs"];
  queuedIds: ReadonlySet<string>;
  stopPhase?: SplitRunPhase;
  requestStop: () => void;
}) {
  if (
    !canStopRun ||
    !onStopRun ||
    !consoleCanStop(shownStatus, runs, queuedIds) ||
    !stopPhase?.appId ||
    !stopPhase.runId
  ) {
    return undefined;
  }
  return () => {
    requestStop();
    onStopRun({ appId: stopPhase.appId ?? "", runId: stopPhase.runId ?? "" });
  };
}

function ConsoleCardHeader({
  automation,
  shownStatus,
  shownPhase,
  timer,
  queueSummary,
  runAction,
}: {
  automation: ConsoleAutomation;
  shownStatus: ConsoleDisplayStatus;
  shownPhase?: SplitRunPhase;
  timer: string;
  queueSummary: string;
  runAction?: ReactNode;
}) {
  return (
    <FrameHeader
      className="relative flex min-w-0 flex-row items-center gap-2 py-[9px]"
      data-testid={`redesign-console-card-header-${automation.id}`}
    >
      <CollapsibleTrigger
        className="absolute inset-0 z-10 cursor-pointer rounded-[inherit]"
        aria-label={`Toggle ${automation.name} details`}
      />
      <PlainStatusGlyph status={shownStatus} />
      {shownStatus === "cancelled" ? (
        <span className="shrink-0 text-[13px] font-medium text-muted-foreground">Stopped</span>
      ) : null}
      {shownStatus === "queued" ? (
        <span className="shrink-0 text-[13px] font-medium text-muted-foreground">Queued</span>
      ) : null}
      <span className={cn("shrink-0 font-medium text-foreground", STAGE_TITLE)}>{automation.name}</span>
      {queueSummary ? (
        <span className={META_TEXT_CLASSNAME}>{queueSummary}</span>
      ) : (
        <StepOutputCounts stage={automation.latest} phase={shownPhase} runs={automation.runs} />
      )}
      <span className="ml-auto flex shrink-0 items-center gap-2">
        {runAction}
        {timer ? <span className={cn(META_TEXT_CLASSNAME, "px-1.5")}>{timer}</span> : null}
        <ChevronRight
          className="size-4 shrink-0 text-muted-foreground transition-transform duration-200 group-data-[state=open]/collapsible:rotate-90"
          aria-hidden
        />
      </span>
    </FrameHeader>
  );
}

function useStopRequested(status: SplitRunPhaseStatus, actionBusy: boolean) {
  const [stopping, setStopping] = useState(false);
  const sawBusy = useRef(false);
  useEffect(() => {
    if (status !== "running") {
      sawBusy.current = false;
      setStopping(false);
      return;
    }
    if (actionBusy) {
      sawBusy.current = true;
      return;
    }
    if (sawBusy.current) {
      sawBusy.current = false;
      setStopping(false);
    }
  }, [actionBusy, status]);
  return { active: stopping, request: () => setStopping(true) };
}

function shownPhaseStatus(status: ConsoleDisplayStatus): SplitRunPhaseStatus {
  return status === "queued" ? "running" : status;
}

function probedPhases(
  phases: SplitRunPhase[],
  automation: ConsoleAutomation,
  timing: ReadonlyMap<string, ConsoleRunTiming>,
): SplitRunPhase[] {
  const runIds = new Set(automation.runs.map((run) => run.id));
  return phases.filter((phase) => {
    if (!runIds.has(phase.id) || !phase.appId || !phase.runId) {
      return false;
    }
    if (phase.status === "running") {
      return true;
    }
    const known = timing.get(phase.id);
    return Boolean(known?.workStartedAt && !known.workEndedAt);
  });
}

function phaseForStop(
  phases: SplitRunPhase[],
  runs: ConsoleAutomation["runs"],
  queuedIds: ReadonlySet<string>,
): SplitRunPhase | undefined {
  const runId = consoleStopRunId(runs, queuedIds);
  return runId ? phases.find((phase) => phase.id === runId) : undefined;
}

function sameOpenStarts(previous: string[] | undefined, next: string[] | undefined): boolean {
  if (previous === next) {
    return true;
  }
  if (!previous || !next || previous.length !== next.length) {
    return false;
  }
  return previous.every((value, index) => value === next[index]);
}

function useAgentQueueReports() {
  const [timing, setTiming] = useState<ReadonlyMap<string, ConsoleRunTiming>>(() => new Map());
  const report = useCallback((id: string, next: ConsoleRunTiming) => {
    setTiming((current) => {
      const previous = current.get(id);
      if (
        previous?.queued === next.queued &&
        previous?.workStartedAt === next.workStartedAt &&
        previous?.workEndedAt === next.workEndedAt &&
        previous?.completedWorkMs === next.completedWorkMs &&
        sameOpenStarts(previous?.openStartedAt, next.openStartedAt)
      ) {
        return current;
      }
      const copy = new Map(current);
      copy.set(id, next);
      return copy;
    });
  }, []);
  const queuedIds = useMemo(() => {
    const ids = new Set<string>();
    for (const [id, entry] of timing) {
      if (entry.queued) {
        ids.add(id);
      }
    }
    return ids;
  }, [timing]);
  return { queuedIds, timing, report };
}

function AgentQueueProbe({
  organizationId,
  phase,
  onQueue,
}: {
  organizationId?: string;
  phase: SplitRunPhase;
  onQueue: (id: string, timing: ConsoleRunTiming) => void;
}) {
  const live = useSplitRunLiveCanvas(organizationId, phase);
  const queued = Boolean(live.agentQueue?.queued);
  const workStartedAt = live.agentQueue?.workStartedAt;
  const workEndedAt = live.agentQueue?.workEndedAt;
  const completedWorkMs = live.agentQueue?.completedWorkMs;
  const openStartedAt = live.agentQueue?.openStartedAt;
  useEffect(() => {
    if (!live.agentQueue) {
      return;
    }
    onQueue(phase.id, { queued, workStartedAt, workEndedAt, completedWorkMs, openStartedAt });
  }, [completedWorkMs, live.agentQueue, onQueue, openStartedAt, phase.id, queued, workEndedAt, workStartedAt]);
  return null;
}

function useTickingNow(active: boolean): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!active) {
      return;
    }
    setNow(Date.now());
    const id = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, [active]);
  return now;
}

function mixedQueueSummary(runs: ConsoleAutomation["runs"], queuedIds: ReadonlySet<string>): string {
  const active = runs.filter((run) => run.status === "running");
  const queued = active.filter((run) => queuedIds.has(run.id)).length;
  const running = active.length - queued;
  return running > 0 && queued > 0 ? `${running} running · ${queued} queued` : "";
}
