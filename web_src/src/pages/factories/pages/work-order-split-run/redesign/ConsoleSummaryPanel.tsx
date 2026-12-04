import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/components/reui/alert";
import { Frame, FrameDescription, FrameHeader, FramePanel } from "@/components/reui/frame";
import { Button } from "@/components/ui/button";
import { overlayHeaderSpend } from "@/lib/overlayHeaderSpend";
import type { OrgUserDisplay } from "@/lib/orgUserDisplay";
import { safeExternalUrl } from "@/lib/safeExternalUrl";
import { cn } from "@/lib/utils";
import { type ReactNode } from "react";

import type { FactoriesFactoryPullRequest, FactoriesWorkOrderArtifact } from "@/api-client";

import { CONFIDENCE_CHECK_KEY, CONFIDENCE_CHECK_NAME, isScoreCheckName } from "../../../lib/confidenceScore";
import {
  checksForRepository,
  isMergeConfidenceMetric,
  mergeConfidencePanelFacts,
} from "../../../lib/mergeConfidenceScore";
import { isPlanningReviewMetric } from "../../../lib/planningReviewScore";
import { workOrderCardPullRequestShowsMergeable } from "../../../lib/workOrderCardPullRequest";
import { splitRunDecisionTone } from "../splitRunFooter";
import { attentionToneClassName } from "../splitRunNoteActionStyle";
import { toArtifactDataRecord } from "../../../lib/workOrderArtifact";
import { pullRequestLabel, pullRequestRepositoryLabel } from "../../../lib/workOrderPullRequest";
import { WorkOrderArtifactInline } from "../../../WorkOrderArtifactInline";
import { WorkOrderMergeableChip, WorkOrderPullRequestChip } from "../../../workOrders/WorkOrderPullRequestChip";
import { useStageRunDesign } from "@/hooks/useStageRunDesign";
import { useLiveHeaderSpendOverlay } from "../liveHeaderSpendContext";
import { ConsoleCheckRows, PullRequestConfidence, StageReviewConfidence } from "./consoleCheckRows";
import { ConsoleSummaryContext } from "./consoleSummaryContext";
import { PullRequestChecksContext, PullRequestAssessmentFailuresContext } from "./pullRequestChecksContext";
import type { SplitRunFixture } from "../splitRunMocks";
import { splitRunPanelArtifacts } from "../splitRunPopupModel";
import { isPullRequestReviewFooter, openReviewPullRequests, pullRequestReviewNote } from "../splitRunPullRequestReview";
import type { SplitRunSource } from "../splitRunSource";
import type { AutomationStage, outcomeSummary } from "./automationsViewModel";
import { PanelStatusTitle } from "./redesignShared";
import { STAGE_PANEL } from "./stageBoardTone";
import { useStageBoardLayout } from "../taskRuns/taskRunsContext";

/**
 * Reads top to bottom by priority: the decision, then what the run
 * produced (pull request, checks, artifacts), then reference details.
 * The strip under the status never goes blank: a decision when there is
 * one, the live run while an automation works, a waiting note otherwise.
 */
type ConsoleSummaryPanelProps = {
  fixture: SplitRunFixture;
  outcome: ReturnType<typeof outcomeSummary>;
  stages: AutomationStage[];
  pullRequests?: FactoriesFactoryPullRequest[];
  /** Every artifact on this task. Merged with what the runs produced. */
  artifacts?: FactoriesWorkOrderArtifact[];
  panelReview?: ReactNode;
  source?: SplitRunSource;
  actionBusy?: boolean;
  /** Cancels the live run. The live note shows Stop only when set. */
  onStopLiveRun?: () => void;
  organizationId?: string;
  assigneeIds?: string[];
  owner?: OrgUserDisplay;
  canEditOwner?: boolean;
  ownerBusy?: boolean;
  onOwnerSave?: (assigneeIds: string[]) => Promise<void>;
};

export function ConsoleSummaryPanel({
  fixture,
  outcome,
  stages,
  pullRequests,
  artifacts,
  panelReview,
  source,
  actionBusy = false,
  onStopLiveRun,
  organizationId,
  assigneeIds,
  owner,
  canEditOwner = false,
  ownerBusy = false,
  onOwnerSave,
}: ConsoleSummaryPanelProps) {
  const liveSpend = useLiveHeaderSpendOverlay();
  const spend = overlayHeaderSpend(outcome.spend, outcome.tokens, liveSpend);
  const panel = consolePanelFacts({
    fixture,
    outcome,
    stages,
    pullRequests,
    artifacts,
    source,
    panelReview,
  });
  const shownOwner = owner ?? outcome.owner;
  const shownAssigneeIds = assigneeIds ?? fixture.assigneeIds;
  const stageBoard = useStageBoardLayout();
  return (
    <aside className="lg:sticky lg:top-0 lg:self-start" data-testid="redesign-console-summary">
      <PullRequestAssessmentFailuresContext.Provider value={panel.failedRepositories}>
        <PullRequestChecksContext.Provider value={panel.pullRequestChecks}>
          <Frame
            variant="default"
            spacing="sm"
            stacked
            className={stageBoard ? STAGE_PANEL : "[--frame-radius:var(--radius-lg)]"}
          >
            <FrameHeader>
              <PanelStatusTitle status={outcome.status} label={outcome.statusLabel} />
              {panel.showsStrip ? null : (
                <FrameDescription className="text-[12.5px]">{outcome.headline}</FrameDescription>
              )}
            </FrameHeader>
            <SummaryDecisionStrip
              hasDecision={panel.hasDecision}
              panelReview={panelReview}
              decisionClassName={decisionStripClassName(stageBoard, fixture.footer, panel.decisionClassName)}
              isLive={panel.isLive}
              liveStage={panel.liveStage}
              footer={fixture.footer}
              actionBusy={actionBusy}
              onStop={onStopLiveRun}
            />
            <StageReviewConfidence
              pullRequests={panel.reviewedPullRequests}
              showRepository={panel.showsPullRequestRepository}
            />
            <PanelPullRequests
              pullRequests={panel.panelPullRequests}
              checks={fixture.checks}
              showRepository={panel.showsPullRequestRepository}
            />
            {panel.showsMergeChecks ? (
              <FramePanel className="py-3">
                <ConsoleCheckRows
                  checks={panel.mergeChecks}
                  groupByRepository
                  summary={panel.mergeAssessmentFailed ? "Assessment failed" : undefined}
                />
              </FramePanel>
            ) : null}
            {panel.otherChecks.length > 0 ? (
              <FramePanel className="py-3">
                <ConsoleCheckRows
                  checks={panel.otherChecks}
                  title="Checks"
                  testId="redesign-console-other-checks"
                  defaultOpen
                />
              </FramePanel>
            ) : null}
            {panel.panelArtifacts.length > 0 ? (
              <FramePanel className="flex flex-col gap-2 py-3" data-testid="redesign-console-artifacts">
                <span className="text-[12px] font-medium text-muted-foreground">Artifacts</span>
                {panel.panelArtifacts.map((artifact) => (
                  <WorkOrderArtifactInline
                    key={artifact.id}
                    artifact={{ id: artifact.id, type: artifact.type ?? "", data: toArtifactDataRecord(artifact.data) }}
                  />
                ))}
              </FramePanel>
            ) : null}
            <ConsoleSummaryContext
              fixture={fixture}
              duration={panel.duration}
              spend={spend}
              organizationId={organizationId}
              assigneeIds={shownAssigneeIds}
              owner={shownOwner}
              canEditOwner={canEditOwner}
              ownerBusy={ownerBusy}
              onOwnerSave={onOwnerSave}
            />
          </Frame>
        </PullRequestChecksContext.Provider>
      </PullRequestAssessmentFailuresContext.Provider>
    </aside>
  );
}

function PanelPullRequests({
  pullRequests,
  ...row
}: {
  pullRequests: FactoriesFactoryPullRequest[];
  checks: SplitRunFixture["checks"];
  showRepository: boolean;
}) {
  if (pullRequests.length === 0) return null;
  return (
    <FramePanel className="flex flex-col gap-2.5 py-3" data-testid="redesign-console-pull-requests">
      <span className="text-[12px] font-medium text-muted-foreground">
        {pullRequests.length === 1 ? "Pull request" : "Pull requests"}
      </span>
      {pullRequests.map((pullRequest, index) => (
        <PanelPullRequest key={pullRequest.id ?? pullRequest.url ?? index} pullRequest={pullRequest} {...row} />
      ))}
    </FramePanel>
  );
}

function consolePanelFacts({
  fixture,
  outcome,
  stages,
  pullRequests,
  artifacts,
  source,
  panelReview,
}: {
  fixture: SplitRunFixture;
  outcome: ReturnType<typeof outcomeSummary>;
  stages: AutomationStage[];
  pullRequests?: FactoriesFactoryPullRequest[];
  artifacts?: FactoriesWorkOrderArtifact[];
  source?: SplitRunSource;
  panelReview?: ReactNode;
}) {
  const hasDecision = Boolean(fixture.footer.attentionCard && fixture.footer.note);
  const liveStage = stages.find((stage) => stage.status === "running");
  const isLive = fixture.footer.kind === "running" || Boolean(liveStage);
  const taskPullRequests = pullRequests?.length ? pullRequests : outcome.pullRequests;
  const repositories = mergeConfidencePanelFacts(fixture.checks, taskPullRequests);
  const reviewedHrefs = panelReview ? reviewStripPullRequestHrefs(fixture, repositories.reviewPullRequests) : [];
  const panelPullRequests = withoutPullRequests(taskPullRequests, reviewedHrefs);
  const hasPullRequest = panelPullRequests.length > 0 || reviewedHrefs.length > 0;
  const taskArtifacts = artifacts ?? [];
  const taskArtifactIds = new Set(taskArtifacts.map((artifact) => artifact.id).filter(Boolean));
  const stageArtifacts = stages
    .flatMap((stage) => stage.outputs.artifacts)
    .filter((artifact) => !artifact.id || !taskArtifactIds.has(artifact.id));
  const panelArtifacts = splitRunPanelArtifacts([...taskArtifacts, ...stageArtifacts], source).filter(
    (artifact) => !(hasPullRequest && isBranchArtifact(artifact)),
  );
  return {
    hasDecision,
    liveStage,
    isLive,
    showsStrip: hasDecision ? Boolean(panelReview) : true,
    decisionClassName: hasDecision
      ? attentionToneClassName(
          isPullRequestReviewFooter(fixture.footer) ? "done" : splitRunDecisionTone(fixture.footer),
        )
      : undefined,
    panelPullRequests,
    reviewedPullRequests: onlyPullRequests(taskPullRequests, reviewedHrefs),
    showsPullRequestRepository: repositories.showsPullRequestRepository,
    panelArtifacts,
    // Each pull request row shows its own merge checks. The list keeps the
    // rest. Other non-planning checks stay reachable here when no verify
    // card copied them.
    pullRequestChecks: repositories.mergeChecks.byRepository,
    failedRepositories: repositories.failedRepositories,
    mergeAssessmentFailed: repositories.assessmentFailed,
    showsMergeChecks: showsTaskMergeChecks(repositories),
    mergeChecks: repositories.mergeChecks.unattached,
    otherChecks: fixture.checks.filter(
      (check) =>
        !isMergeConfidenceMetric(check) &&
        !isPlanningReviewMetric(check) &&
        !isScoreCheckName(check.name) &&
        check.key !== CONFIDENCE_CHECK_KEY &&
        check.name !== CONFIDENCE_CHECK_NAME,
    ),
    duration: /\d/.test(outcome.duration) ? outcome.duration : undefined,
  };
}

/**
 * The task list shows merge checks that belong to no pull request row. A
 * failed assessment without scores shows here only when no pull request row
 * owns merge checks, so multi-repo tasks report it on each pull request.
 */
function showsTaskMergeChecks(repositories: ReturnType<typeof mergeConfidencePanelFacts>): boolean {
  if (repositories.mergeChecks.unattached.length > 0) return true;
  return repositories.assessmentFailed && repositories.mergeChecks.byRepository == null;
}

function SummaryDecisionStrip({
  hasDecision,
  panelReview,
  decisionClassName,
  isLive,
  liveStage,
  footer,
  actionBusy,
  onStop,
}: {
  hasDecision: boolean;
  panelReview?: ReactNode;
  decisionClassName?: string;
  isLive: boolean;
  liveStage?: AutomationStage;
  footer: SplitRunFixture["footer"];
  actionBusy: boolean;
  onStop?: () => void;
}) {
  if (hasDecision) {
    return panelReview ? <FramePanel className={decisionClassName}>{panelReview}</FramePanel> : null;
  }
  if (isLive) {
    return <ConsoleLiveNote stage={liveStage} footer={footer} actionBusy={actionBusy} onStop={onStop} />;
  }
  return <ConsoleWaitingNote />;
}

/** The stage board review note brings its own green card, so its section stays untinted. */
function decisionStripClassName(
  stageBoard: boolean,
  footer: SplitRunFixture["footer"],
  toneClassName?: string,
): string | undefined {
  if (stageBoard && isPullRequestReviewFooter(footer)) return "px-2 py-1.5";
  return cn("py-3", toneClassName, stageBoard && "mx-2 !rounded-[4px]");
}

/** The strip fills its panel section: the tint sits on the panel, the alert stays flat. */
const FLAT_ALERT_CLASSNAME = "rounded-none border-0 bg-transparent p-0";

/**
 * Strip while an automation works: which automation, on what, and Stop.
 * The card glyph already spins, so this note stays static. Blue, as the
 * Running status everywhere else.
 */
function ConsoleLiveNote({
  stage,
  footer,
  actionBusy,
  onStop,
}: {
  stage?: AutomationStage;
  footer: SplitRunFixture["footer"];
  actionBusy: boolean;
  onStop?: () => void;
}) {
  // A footer note describes the live run only while the footer itself is
  // running; on a follow-up run (kind "waiting") it can be stale.
  const note = footer.kind === "running" ? footer.note : undefined;
  // The automation name, as on the card. A stage name can be an activity title.
  const stageName = stage ? stage.componentName.trim() || stage.name : undefined;
  const headline = note?.headline ?? (stageName ? `${stageName} in progress` : "Automation in progress");
  const text = note?.text ?? "View the log for live progress.";
  return (
    <FramePanel
      className="border-[color:var(--status-running-border)] bg-[color:var(--status-running-bg)] py-3"
      data-testid="redesign-console-live-note"
    >
      <Alert className={FLAT_ALERT_CLASSNAME}>
        <AlertTitle>{headline}</AlertTitle>
        <AlertDescription>{text}</AlertDescription>
        {onStop && !actionBusy ? (
          <AlertAction>
            <Button type="button" variant="outline" size="sm" onClick={onStop} data-testid="redesign-console-stop-run">
              Stop
            </Button>
          </AlertAction>
        ) : null}
      </Alert>
    </FramePanel>
  );
}

/** Strip for an open task with no decision and no live run. */
function ConsoleWaitingNote() {
  return (
    <FramePanel className="py-3" data-testid="redesign-console-waiting-note">
      <Alert className={FLAT_ALERT_CLASSNAME}>
        <AlertTitle>This task is waiting</AlertTitle>
        <AlertDescription>No automation is running. Review the run output to decide the next step.</AlertDescription>
      </Alert>
    </FramePanel>
  );
}

/** The pull requests the decision strip already shows. The panel lists each only once. */
function reviewStripPullRequestHrefs(fixture: SplitRunFixture, pullRequests: FactoriesFactoryPullRequest[]): string[] {
  if (!fixture.footer.note || !isPullRequestReviewFooter(fixture.footer)) {
    return [];
  }
  const open = openReviewPullRequests(pullRequests);
  if (open.length > 1) {
    return open.map((pullRequest) => pullRequest.url ?? "");
  }
  const href = pullRequestReviewNote(fixture.footer.note)?.href;
  return href ? [href] : [];
}

function withoutPullRequests(
  pullRequests: FactoriesFactoryPullRequest[],
  hrefs: string[],
): FactoriesFactoryPullRequest[] {
  if (hrefs.length === 0) {
    return pullRequests;
  }
  const shown = new Set(hrefs.map(normalizedPullRequestUrl));
  return pullRequests.filter((pullRequest) => !shown.has(normalizedPullRequestUrl(pullRequest.url ?? "")));
}

function onlyPullRequests(pullRequests: FactoriesFactoryPullRequest[], hrefs: string[]): FactoriesFactoryPullRequest[] {
  const shown = new Set(hrefs.map(normalizedPullRequestUrl));
  return pullRequests.filter((pullRequest) => shown.has(normalizedPullRequestUrl(pullRequest.url ?? "")));
}

function normalizedPullRequestUrl(url: string): string {
  return url.replace(/\/$/, "");
}

/** The pull request supersedes its branch, so a listed branch would repeat it. */
function isBranchArtifact(artifact: FactoriesWorkOrderArtifact): boolean {
  return (artifact.type ?? "").replace(/^TYPE_/i, "").toLowerCase() === "branch";
}

/**
 * One pull request, first-class: the title links to the provider, the
 * chips below carry state and mergeability, as on the board card.
 */
function PanelPullRequest({
  pullRequest,
  checks,
  showRepository,
}: {
  pullRequest: FactoriesFactoryPullRequest;
  checks: SplitRunFixture["checks"];
  showRepository: boolean;
}) {
  const href = safeExternalUrl(pullRequest.url);
  const title = pullRequest.title?.trim() || pullRequestLabel(pullRequest);
  const stageRunDesign = useStageRunDesign();
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      {showRepository ? (
        <span className="truncate text-[12px] leading-4 text-muted-foreground">
          {pullRequestRepositoryLabel(pullRequest)}
        </span>
      ) : null}
      {href ? (
        <a
          href={href}
          target="_blank"
          rel="noopener noreferrer"
          className="line-clamp-2 min-w-0 text-[13px] font-medium leading-5 text-foreground hover:underline"
        >
          {title}
        </a>
      ) : (
        <span className="line-clamp-2 min-w-0 text-[13px] font-medium leading-5 text-foreground">{title}</span>
      )}
      <div className="flex flex-wrap items-center gap-1.5">
        <WorkOrderPullRequestChip pullRequest={pullRequest} stageRunDesign={stageRunDesign} />
        {workOrderCardPullRequestShowsMergeable(pullRequest, checksForRepository(checks, pullRequest.repository)) ? (
          <WorkOrderMergeableChip stageRunDesign={stageRunDesign} />
        ) : null}
      </div>
      <PullRequestConfidence repository={pullRequest.repository} />
    </div>
  );
}
