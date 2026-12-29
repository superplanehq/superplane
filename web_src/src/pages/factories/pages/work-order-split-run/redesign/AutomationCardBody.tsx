import { Badge } from "@/components/reui/badge";
import { Button } from "@/components/ui/button";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { cn } from "@/lib/utils";
import { MarkdownContent } from "@/pages/app/Markdown";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/ui/collapsible";
import { ChevronRight, CircleStop, RotateCw, X } from "lucide-react";
import { useState } from "react";

import { useExperimentalFeature } from "@/hooks/useExperimentalFeature";
import { FEATURE_FACTORY_STEP_ACTIONS } from "@/lib/experimentalFeatures";
import { formatUsdCents, parseWorkOrderMetric } from "../../../lib/workOrderUsage";
import { formatCheckScore, workOrderCheckStatus, type WorkOrderCheckPresentation } from "../../../lib/workOrderChecks";
import { WorkOrderCheckAnalysis } from "../../../WorkOrderCheckDialog";
import { formatCompactTokenValue } from "@/lib/formatTokenCount";
import { displayRunnerModel, joinRunnerModels } from "../draftStartModel";
import { useLivePhaseSpend } from "../liveHeaderSpendContext";
import { PhaseAgentUsageProvider } from "../phaseAgentUsageContext";
import { useSpecificModelIds } from "../specificModelIds";
import type { SplitRunPhase } from "../splitRunMocks";
import type { AutomationStage, ConsoleAutomation } from "./automationsViewModel";
import { AgentRunsPage } from "./consoleAgentRuns";
import { ActionsPage } from "./consoleActionRuns";
import { ArtifactsPage } from "./consoleArtifactRows";
import { CompactRunBody, RunDetailsToggle } from "./consoleCompactRunBody";
import { runFooterLine, runFooterSpendLabel } from "./consoleCardText";
import { artifactsPageCount, consolePages, type ConsolePageId } from "./consolePages";
import { stepActionRuns, type StepActionRow } from "./consoleStepActions";
import { META_TEXT_CLASSNAME } from "./redesignFormat";
import { useStepActions } from "./useStepActions";

// Line tabs on the shadcn Tabs primitives, after ReUI c-tabs-2.
const PANE_TABS_LIST =
  "h-auto w-full justify-start gap-1 overflow-x-auto rounded-none border-b border-border bg-transparent p-0 dark:bg-transparent";
const PANE_TAB =
  "h-7 flex-none gap-1.5 rounded-none border-0 border-b-2 border-transparent px-2 text-[12px] font-medium text-muted-foreground shadow-none " +
  "data-[state=active]:border-primary data-[state=active]:bg-transparent data-[state=active]:text-foreground data-[state=active]:shadow-none " +
  "dark:data-[state=active]:border-primary dark:data-[state=active]:bg-transparent";

const PAGE_LABEL: Record<ConsolePageId, string> = {
  agent: "Agent runs",
  artifacts: "Artifacts",
  checks: "Checks",
  actions: "Actions",
};

export function AutomationCardBody(props: {
  queued?: boolean;
  automation: ConsoleAutomation;
  phase?: SplitRunPhase;
  phases?: SplitRunPhase[];
  linkedPhaseId?: string;
  organizationId?: string;
  factoryId?: string;
  orderId?: string;
  factoryKey?: string;
  orderNumber?: string;
  onStop?: () => void;
  onRetry?: () => void;
  actionBusy: boolean;
}) {
  const { organizationId, factoryId, orderId } = props;
  if (!organizationId || !factoryId || !orderId) {
    return <AutomationCardBodyView {...props} actionRows={[]} actionsFailed={false} />;
  }
  return (
    <AutomationCardBodyWithActions {...props} organizationId={organizationId} factoryId={factoryId} orderId={orderId} />
  );
}

function AutomationCardBodyWithActions(
  props: Parameters<typeof AutomationCardBody>[0] & {
    organizationId: string;
    factoryId: string;
    orderId: string;
  },
) {
  const { has } = useExperimentalFeature(props.organizationId);
  if (!has(FEATURE_FACTORY_STEP_ACTIONS)) {
    return <AutomationCardBodyView {...props} actionRows={[]} />;
  }
  return <AutomationCardBodyActions {...props} />;
}

function AutomationCardBodyActions(
  props: Parameters<typeof AutomationCardBody>[0] & {
    organizationId: string;
    factoryId: string;
    orderId: string;
  },
) {
  const actions = useStepActions(
    props.organizationId,
    props.factoryId,
    props.orderId,
    props.automation,
    props.phases ?? [],
  );
  return (
    <AutomationCardBodyView
      {...props}
      actionRows={actions.rows}
      actionsFailed={actions.isError}
      onRetryActions={actions.retry}
    />
  );
}

function AutomationCardBodyView({
  automation,
  phase,
  organizationId,
  factoryKey,
  orderNumber,
  onStop,
  onRetry,
  actionBusy,
  phases,
  linkedPhaseId,
  queued = false,
  actionRows,
  actionsFailed = false,
  onRetryActions,
}: {
  queued?: boolean;
  automation: ConsoleAutomation;
  phase?: SplitRunPhase;
  phases?: SplitRunPhase[];
  linkedPhaseId?: string;
  organizationId?: string;
  factoryKey?: string;
  orderNumber?: string;
  onStop?: () => void;
  onRetry?: () => void;
  actionBusy: boolean;
  actionRows: StepActionRow[];
  actionsFailed?: boolean;
  onRetryActions?: () => void;
}) {
  const { latest, runs } = automation;
  const cardPhases = phases ?? (phase ? [phase] : []);
  const pages = consolePages(latest, phase, runs, actionRows.length, actionsFailed);
  const [chosen, setChosen] = useState<ConsolePageId>();
  const compactLog = useCompactLog(pages, Boolean(linkedPhaseId));
  const active = chosen && pages.includes(chosen) ? chosen : pages[0];
  if (compactQueuedRun(queued, runs.length, automation, pages)) {
    return <CompactQueuedRun actionBusy={actionBusy} onStop={onStop} />;
  }
  if (compactLog.shown) {
    return (
      <CompactRunBody
        automation={automation}
        phase={phase}
        organizationId={organizationId}
        onShowDetails={compactLog.toggle}
        actions={<CardFooterActions actionBusy={actionBusy} onRetry={onRetry} onStop={onStop} queued={queued} />}
      />
    );
  }
  return (
    <PhaseAgentUsageProvider>
      <div className="space-y-3">
        {compactLog.available ? <RunDetailsToggle expanded onToggle={compactLog.toggle} /> : null}
        <QueuedRunNote show={queuedNoteWithoutAgentPage(queued, pages)} />
        {pages.includes("agent") ? null : <StageDescription stage={latest} />}
        <CardPageTabs
          pages={pages}
          active={active}
          stage={latest}
          runCount={runs.length}
          actionCount={actionRows.length}
          onChange={setChosen}
        />
        {/* The log stays mounted so live steps and spend keep streaming. */}
        {pages.includes("agent") ? (
          <div className={cn(active !== "agent" && "hidden")}>
            <AgentRunsPage
              runs={runs}
              phases={cardPhases}
              automationName={automation.name}
              organizationId={organizationId}
              factoryKey={factoryKey}
              orderNumber={orderNumber}
              usagePhaseId={latest.id}
              linkedPhaseId={linkedPhaseId}
            />
          </div>
        ) : null}
        <CardDetailPage active={active} stage={latest} />
        {/* Keep disclosures mounted so tab changes and history updates preserve user choices. */}
        {pages.includes("actions") ? (
          <div className={cn(active !== "actions" && "hidden")}>
            <ActionsPage
              runs={stepActionRuns(automation, cardPhases, actionRows)}
              failed={actionsFailed}
              onRetry={onRetryActions}
            />
          </div>
        ) : null}
        <CardRunFooter
          automation={automation}
          phases={cardPhases}
          actionBusy={actionBusy}
          onRetry={onRetry}
          onStop={onStop}
          queued={queued}
        />
      </div>
    </PhaseAgentUsageProvider>
  );
}

/** Open agent cards on the short log. Other cards keep the tabs. */
function useCompactLog(pages: ConsolePageId[], initiallyExpanded: boolean) {
  const [showDetails, setShowDetails] = useState(initiallyExpanded);
  const available = pages.includes("agent");
  return {
    available,
    shown: available && !showDetails,
    toggle: () => setShowDetails((current) => !current),
  };
}

function compactQueuedRun(
  queued: boolean,
  runCount: number,
  automation: ConsoleAutomation,
  pages: ConsolePageId[],
): boolean {
  return queued && runCount === 1 && !queuedRunKeepsResults(automation, pages);
}

function queuedNoteWithoutAgentPage(queued: boolean, pages: ConsolePageId[]): boolean {
  return queued && !pages.includes("agent");
}

function CompactQueuedRun({ actionBusy, onStop }: { actionBusy: boolean; onStop?: () => void }) {
  return (
    <div className="flex items-center justify-between gap-3">
      <p className="text-[12.5px] text-muted-foreground">Waiting for an available agent slot.</p>
      {onStop ? (
        <Button size="sm" variant="outline" className="gap-1.5" disabled={actionBusy} onClick={onStop}>
          <X className="size-3.5" aria-hidden />
          Cancel
        </Button>
      ) : null}
    </div>
  );
}

function QueuedRunNote({ show }: { show: boolean }) {
  if (!show) {
    return null;
  }
  return <p className="text-[12.5px] text-muted-foreground">Waiting for an available agent slot.</p>;
}

function queuedRunKeepsResults(automation: ConsoleAutomation, pages: ConsolePageId[]): boolean {
  const stage = automation.latest;
  if (pages.some((page) => page !== "agent")) {
    return true;
  }
  if (stage.description?.trim() || stage.checks.length > 0 || stage.agentSteps.length > 0) {
    return true;
  }
  return artifactsPageCount(stage) > 0;
}

function CardPageTabs({
  pages,
  active,
  stage,
  runCount,
  actionCount,
  onChange,
}: {
  pages: ConsolePageId[];
  active?: ConsolePageId;
  stage: AutomationStage;
  runCount: number;
  actionCount: number;
  onChange: (page: ConsolePageId) => void;
}) {
  // One page needs no chooser: the content renders bare and the header
  // badges already name it.
  if (pages.length < 2 || !active) {
    return null;
  }
  return (
    <Tabs value={active} onValueChange={(next) => onChange(next as ConsolePageId)}>
      <TabsList aria-label="Run details" className={PANE_TABS_LIST}>
        {pages.map((page) => (
          <TabsTrigger key={page} value={page} className={PANE_TAB}>
            {PAGE_LABEL[page]}
            <PageTabDetail page={page} stage={stage} runCount={runCount} actionCount={actionCount} />
          </TabsTrigger>
        ))}
      </TabsList>
    </Tabs>
  );
}

function CardRunFooter({
  queued,
  automation,
  phases,
  actionBusy,
  onRetry,
  onStop,
}: {
  automation: ConsoleAutomation;
  queued: boolean;
  phases: SplitRunPhase[];
  actionBusy: boolean;
  onRetry?: () => void;
  onStop?: () => void;
}) {
  const stage = automation.latest;
  const { lead, spendLabel, model } = useCardFooterMeta(automation, phases);
  if (!lead && !spendLabel && !model && !onRetry && !onStop) {
    return null;
  }
  return (
    <div
      className="flex flex-wrap items-center gap-x-3 gap-y-2 border-t pt-3"
      data-testid={`redesign-console-run-footer-${stage.id}`}
    >
      <CardFooterMeta lead={lead} spendLabel={spendLabel} model={model} />
      <CardFooterActions actionBusy={actionBusy} onRetry={onRetry} onStop={onStop} queued={queued} />
    </div>
  );
}

function useCardFooterMeta(automation: ConsoleAutomation, phases: SplitRunPhase[]) {
  const stage = automation.latest;
  const live = useLivePhaseSpend(stage.id);
  const modelIds = useSpecificModelIds();
  const phasesById = new Map(phases.map((phase) => [phase.id, phase]));
  let tokens = 0;
  let cents = 0;
  const models = automation.runs.map((run) => {
    const phase = phasesById.get(run.id);
    const recordedTokens = parseWorkOrderMetric(phase?.totalTokens);
    const recordedCents = parseWorkOrderMetric(phase?.costCents);
    tokens += run.id === stage.id ? Math.max(recordedTokens, live.tokens) : recordedTokens;
    cents += run.id === stage.id ? Math.max(recordedCents, live.cents) : recordedCents;
    return phase?.model ?? run.model;
  });
  return {
    lead: runFooterLine(stage),
    spendLabel: runFooterSpendLabel(
      cents > 0 ? formatUsdCents(cents) : undefined,
      tokens > 0 ? formatCompactTokenValue(tokens) : undefined,
    ),
    model: displayRunnerModel(joinRunnerModels(models), modelIds),
  };
}

function CardFooterMeta({ lead, spendLabel, model }: { lead?: string; spendLabel?: string; model?: string }) {
  return (
    <span className={cn(META_TEXT_CLASSNAME, "inline-flex min-w-0 flex-wrap items-center gap-x-1")}>
      {lead ? <span>{lead}</span> : null}
      {lead && spendLabel ? <span aria-hidden>·</span> : null}
      {spendLabel ? <span className={cn(META_TEXT_CLASSNAME, "font-medium")}>{spendLabel}</span> : null}
      {(lead || spendLabel) && model ? <span aria-hidden>·</span> : null}
      {model ? <span>{model}</span> : null}
    </span>
  );
}

function CardFooterActions({
  queued,
  actionBusy,
  onRetry,
  onStop,
}: {
  queued: boolean;
  actionBusy: boolean;
  onRetry?: () => void;
  onStop?: () => void;
}) {
  return (
    <div className="ms-auto flex shrink-0 items-center gap-1.5">
      {onRetry ? (
        <Button size="sm" variant="outline" className="gap-1.5" disabled={actionBusy} onClick={onRetry}>
          <RotateCw className="size-3.5" aria-hidden />
          Retry
        </Button>
      ) : null}
      {onStop ? (
        <Button size="sm" variant="outline" className="gap-1.5" disabled={actionBusy} onClick={onStop}>
          <CircleStop className="size-3.5" aria-hidden />
          {queued ? "Cancel" : "Stop"}
        </Button>
      ) : null}
    </div>
  );
}

/** Type-specific tab detail: a count on Agent runs, Artifacts, and Checks. */
function PageTabDetail({
  page,
  stage,
  runCount,
  actionCount,
}: {
  page: ConsolePageId;
  stage: AutomationStage;
  runCount: number;
  actionCount: number;
}) {
  const count =
    page === "agent"
      ? runCount
      : page === "artifacts"
        ? artifactsPageCount(stage)
        : page === "actions"
          ? actionCount
          : stage.checks.length;
  if (count === 0) {
    return null;
  }
  return <span className="tabular-nums opacity-60">{count}</span>;
}

function CardDetailPage({ active, stage }: { active?: ConsolePageId; stage: AutomationStage }) {
  if (active === "artifacts") {
    return <ArtifactsPage stage={stage} />;
  }
  if (active === "checks") {
    return <ChecksPage checks={stage.checks} />;
  }
  return null;
}

/** The stage description always shows above the tabs. It is context, not a page. */
function StageDescription({ stage }: { stage: AutomationStage }) {
  if (stage.id === "backlog" || !stage.description?.trim()) {
    return null;
  }
  return (
    <div className="text-[12.5px] leading-5 text-muted-foreground">
      <MarkdownContent content={stage.description} variant="workspace" />
    </div>
  );
}

/** Every score on one page: value and verdict up front, the analysis on demand. */
function ChecksPage({ checks }: { checks: WorkOrderCheckPresentation[] }) {
  return (
    <div className="flex flex-col divide-y divide-border">
      {checks.map((check) => (
        <CheckSection key={check.id} check={check} defaultOpen={checks.length === 1} />
      ))}
    </div>
  );
}

function CheckSection({ check, defaultOpen }: { check: WorkOrderCheckPresentation; defaultOpen: boolean }) {
  const { value, scale } = formatCheckScore(check);
  const status = workOrderCheckStatus(check);
  const expandable = Boolean(check.analysis?.trim());
  const header = (
    <>
      <span className="text-[12px] font-medium text-foreground">{check.name}</span>
      <span className={cn("text-[13px] font-semibold tabular-nums", status.className)}>
        {value}
        {scale}
      </span>
      <Badge variant="outline" className={cn("border", status.badgeClassName)}>
        {status.label}
      </Badge>
    </>
  );
  return (
    <Collapsible defaultOpen={defaultOpen && expandable} className="py-2.5 first:pt-0 last:pb-0">
      {expandable ? (
        <CollapsibleTrigger className="group flex w-full cursor-pointer items-center gap-2 text-left">
          {header}
          <ChevronRight
            className="ms-auto size-3.5 shrink-0 text-muted-foreground transition-transform group-data-[state=open]:rotate-90"
            aria-hidden
          />
        </CollapsibleTrigger>
      ) : (
        <div className="flex items-center gap-2">{header}</div>
      )}
      {check.summary ? <p className="mt-1.5 text-[12px] leading-5 text-muted-foreground">{check.summary}</p> : null}
      {expandable ? (
        <CollapsibleContent>
          <WorkOrderCheckAnalysis check={check} />
        </CollapsibleContent>
      ) : null}
    </Collapsible>
  );
}
