import type { FactoriesFactoryPullRequest } from "@/api-client";
import { FramePanel } from "@/components/reui/frame";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { Check, ChevronDown, ChevronRight, Minus, TriangleAlert, X, type LucideIcon } from "lucide-react";
import { useContext, useId, useState, type ReactNode } from "react";

import { MERGE_CONFIDENCE_SCORE_NAME, pullRequestChecksKey } from "../../../lib/mergeConfidenceScore";
import {
  workOrderCheckDisplayName,
  workOrderCheckLevelLabel,
  type WorkOrderCheckLevel,
  type WorkOrderCheckPresentation,
} from "../../../lib/workOrderChecks";
import { pullRequestRepositoryLabel } from "../../../lib/workOrderPullRequest";
import { CheckStatusBars } from "../../../workOrders/ConfidenceMeter";
import { CheckStatusIcon } from "../../../workOrders/CheckStatusIcon";
import { useStageBoardLayout } from "../taskRuns/taskRunsContext";
import { PullRequestAssessmentFailuresContext, usePullRequestMergeChecks } from "./pullRequestChecksContext";
import { STAGE_CHECK_SQUARE, STAGE_TONE } from "./stageBoardTone";

/** Each header bar represents one check. Expanded rows show status and evidence. */
export function ConsoleCheckRows({
  checks,
  title = MERGE_CONFIDENCE_SCORE_NAME,
  testId = "redesign-console-checks",
  defaultOpen = false,
  groupByRepository = false,
  summary,
}: {
  checks: WorkOrderCheckPresentation[];
  title?: string;
  testId?: string;
  defaultOpen?: boolean;
  /** Multi-repo tasks list the checks of each repository apart. */
  groupByRepository?: boolean;
  summary?: string;
}) {
  const [open, setOpen] = useState(defaultOpen);
  const stageBoard = useStageBoardLayout();
  if (stageBoard && (checks.length > 0 || summary)) {
    return (
      <StageConfidenceSection
        title={title}
        checks={checks}
        summary={summary ?? checksSummary(checks)}
        testId={testId}
        defaultOpen={defaultOpen}
      >
        <CheckList checks={checks} groupByRepository={groupByRepository} />
      </StageConfidenceSection>
    );
  }
  if (checks.length === 0) {
    // A failed assessment can end before it saves a score. Show its state only.
    return summary ? (
      <div data-testid={testId}>
        <span className="block truncate text-[14px] font-semibold leading-5 text-foreground">{title}</span>
        <span className="block text-[12px] leading-4 text-muted-foreground">{summary}</span>
      </div>
    ) : null;
  }
  return (
    <div data-testid={testId}>
      <button
        type="button"
        aria-expanded={open}
        aria-label={title}
        onClick={() => setOpen((current) => !current)}
        className="flex w-full items-center gap-2.5 text-left"
      >
        <span className="min-w-0 flex-1">
          <span className="block truncate text-[14px] font-semibold leading-5 text-foreground">{title}</span>
          <span className="block text-[12px] leading-4 text-muted-foreground">{summary ?? checksSummary(checks)}</span>
        </span>
        <CheckStatusBars checks={checks} testId={`${testId}-meter`} className="shrink-0" />
        <ChevronDown
          className={cn("size-4 shrink-0 text-muted-foreground transition-transform", open ? "" : "-rotate-90")}
          aria-hidden
        />
      </button>
      {open ? <CheckList checks={checks} groupByRepository={groupByRepository} /> : null}
    </div>
  );
}

type PullRequestConfidenceProps = {
  repository: string | null | undefined;
  className?: string;
  /** On the stage board: a titled panel section instead of one inline line. */
  section?: boolean;
  /** Names the repository when the task has pull requests in several. */
  label?: string;
};

/** Merge confidence of one pull request, collapsed until the user opens it. */
export function PullRequestConfidence({ section = false, ...props }: PullRequestConfidenceProps) {
  const stageBoard = useStageBoardLayout();
  if (stageBoard && section) return <StagePullRequestConfidence {...props} />;
  return <InlinePullRequestConfidence {...props} stageBoard={stageBoard} />;
}

function usePullRequestConfidence(repository: string | null | undefined) {
  const checks = usePullRequestMergeChecks(repository);
  const assessmentFailed = useContext(PullRequestAssessmentFailuresContext).has(pullRequestChecksKey(repository));
  return { checks, assessmentFailed };
}

function StagePullRequestConfidence({ repository, className, label }: PullRequestConfidenceProps) {
  const { checks, assessmentFailed } = usePullRequestConfidence(repository);
  if (checks.length === 0 && !assessmentFailed) return null;
  const summary = assessmentFailed ? "Assessment failed" : checksSummary(checks);
  return (
    <StageConfidenceSection
      title={MERGE_CONFIDENCE_SCORE_NAME}
      checks={checks}
      summary={summary}
      label={label}
      testId="redesign-console-pull-request-checks"
      repository={repository ?? ""}
      className={className}
    >
      <CheckRowList checks={checks} className="mt-1" />
    </StageConfidenceSection>
  );
}

function InlinePullRequestConfidence({
  repository,
  className,
  stageBoard,
}: PullRequestConfidenceProps & { stageBoard: boolean }) {
  const { checks, assessmentFailed } = usePullRequestConfidence(repository);
  const [open, setOpen] = useState(false);
  const summaryId = useId();
  if (checks.length === 0) {
    return assessmentFailed ? (
      <p
        className={cn("min-w-0 truncate text-[12px] leading-4", className)}
        data-testid="redesign-console-pull-request-checks"
        data-repository={repository ?? ""}
      >
        <span className="font-medium text-foreground">{MERGE_CONFIDENCE_SCORE_NAME}</span>
        <span className="text-muted-foreground">{" · "}Assessment failed</span>
      </p>
    ) : null;
  }
  const attention = needsReview(checks);
  return (
    <div
      className={cn("min-w-0", className)}
      data-testid="redesign-console-pull-request-checks"
      data-repository={repository ?? ""}
    >
      <Button
        type="button"
        variant="ghost"
        aria-expanded={open}
        aria-label={MERGE_CONFIDENCE_SCORE_NAME}
        aria-describedby={summaryId}
        onClick={() => setOpen((current) => !current)}
        className="h-auto w-full min-w-0 justify-start gap-2 rounded-md p-0 text-left font-normal hover:bg-transparent dark:hover:bg-transparent"
      >
        <CheckStatusBars checks={checks} className="shrink-0" {...(stageBoard ? STAGE_SQUARES : {})} />
        <span className="min-w-0 flex-1 truncate text-[12px] leading-4">
          <span className="font-medium text-foreground">{MERGE_CONFIDENCE_SCORE_NAME}</span>
          <span id={summaryId} className={attention ? attentionClassName(stageBoard) : "text-muted-foreground"}>
            {" · "}
            {assessmentFailed ? "Assessment failed" : checksSummary(checks)}
          </span>
        </span>
        <ChevronDown
          className={cn("size-4 shrink-0 text-muted-foreground transition-transform", open ? "" : "-rotate-90")}
          aria-hidden
        />
      </Button>
      {open ? <CheckRowList checks={checks} className="mt-1" /> : null}
    </div>
  );
}

/**
 * Stage board: the merge confidence of each reviewed pull request, as its
 * own panel section under the review card. Several repositories get one
 * section each, named in the summary line.
 */
export function StageReviewConfidence({
  pullRequests,
  showRepository,
}: {
  pullRequests: FactoriesFactoryPullRequest[];
  showRepository: boolean;
}) {
  const stageBoard = useStageBoardLayout();
  if (!stageBoard || pullRequests.length === 0) return null;
  return (
    <FramePanel className="flex flex-col gap-4 py-1.5" data-testid="redesign-console-review-confidence">
      {pullRequests.map((pullRequest, index) => (
        <PullRequestConfidence
          key={pullRequest.id ?? pullRequest.url ?? index}
          repository={pullRequest.repository}
          label={showRepository || pullRequests.length > 1 ? pullRequestRepositoryLabel(pullRequest) : undefined}
          section
        />
      ))}
    </FramePanel>
  );
}

function attentionClassName(stageBoard: boolean): string {
  return stageBoard ? STAGE_TONE.waiting : "text-amber-700 dark:text-amber-400";
}

const STAGE_SQUARES = {
  barClassName: "size-[9px] rounded-[1px]",
  tone: STAGE_CHECK_SQUARE,
  className: "shrink-0 gap-[2.5px]",
};

/** The chevron takes the tone of the overall result, as the squares do. */
function stageChevronTone(checks: WorkOrderCheckPresentation[]): string {
  if (checks.length === 0) return "text-muted-foreground";
  if (needsReview(checks)) return STAGE_TONE.waiting;
  if (checks.every((check) => check.level === "positive")) return STAGE_TONE.passedIcon;
  return "text-muted-foreground";
}

/** Stage board panel section: title and squares over a rule, then the summary. Opens the check list. */
function StageConfidenceSection({
  title,
  checks,
  summary,
  label,
  testId,
  repository,
  defaultOpen = false,
  className,
  children,
}: {
  title: string;
  checks: WorkOrderCheckPresentation[];
  summary: string;
  /** Repository of the section. Stays muted when the summary is tinted. */
  label?: string;
  testId: string;
  repository?: string;
  defaultOpen?: boolean;
  className?: string;
  children: ReactNode;
}) {
  const [open, setOpen] = useState(defaultOpen);
  const summaryId = useId();
  const expandable = checks.length > 0;
  return (
    <div className={cn("min-w-0", className)} data-testid={testId} data-repository={repository}>
      <button
        type="button"
        aria-expanded={expandable ? open : undefined}
        aria-label={title}
        aria-describedby={summaryId}
        disabled={!expandable}
        onClick={() => setOpen((current) => !current)}
        className="flex w-full min-w-0 cursor-pointer items-center gap-2 border-b border-border pb-3 text-left outline-none focus-visible:ring-2 focus-visible:ring-ring/50 disabled:cursor-default dark:border-[#353A3D]"
      >
        <span className="min-w-0 flex-1 truncate text-[15px] font-semibold leading-5 text-foreground">{title}</span>
        <CheckStatusBars checks={checks} testId={`${testId}-meter`} {...STAGE_SQUARES} />
        {expandable ? (
          <ChevronRight
            className={cn("size-4 shrink-0 transition-transform", open && "rotate-90", stageChevronTone(checks))}
            aria-hidden
          />
        ) : null}
      </button>
      <p id={summaryId} className="pt-3 text-[13px] leading-5 text-muted-foreground">
        {label ? `${label} · ` : null}
        <span className={needsReview(checks) ? STAGE_TONE.waiting : undefined}>{summary}</span>
      </p>
      {open ? children : null}
    </div>
  );
}

/** Merge confidence scores each pull request repository on its own. Several repositories get one labeled list each. */
function CheckList({
  checks,
  groupByRepository,
}: {
  checks: WorkOrderCheckPresentation[];
  groupByRepository: boolean;
}) {
  const groups = groupByRepository ? checksByRepository(checks) : [];
  if (groups.length <= 1) {
    return <CheckRowList checks={checks} className="mt-3 border-t border-border/70" />;
  }
  return (
    <div className="mt-3 flex flex-col gap-3 border-t border-border/70 pt-3">
      {groups.map((group) => (
        <section key={group.repository} aria-label={group.repository || "Task"}>
          <p className="truncate text-[12px] leading-4 text-muted-foreground">{group.repository || "Task"}</p>
          <CheckRowList checks={group.checks} />
        </section>
      ))}
    </div>
  );
}

function CheckRowList({ checks, className }: { checks: WorkOrderCheckPresentation[]; className?: string }) {
  return (
    <ul className={cn("flex flex-col", className)}>
      {checks.map((check) => (
        <li key={check.id} className="border-b border-border/60 last:border-b-0">
          <ConsoleCheckRow check={check} />
        </li>
      ))}
    </ul>
  );
}

function checksByRepository(
  checks: WorkOrderCheckPresentation[],
): Array<{ repository: string; checks: WorkOrderCheckPresentation[] }> {
  const groups = new Map<string, WorkOrderCheckPresentation[]>();
  for (const check of checks) {
    const repository = check.repository ?? "";
    groups.set(repository, [...(groups.get(repository) ?? []), check]);
  }
  return [...groups].map(([repository, grouped]) => ({ repository, checks: grouped }));
}

function needsReview(checks: WorkOrderCheckPresentation[]): boolean {
  return checks.some(checkNeedsReview);
}

function checkNeedsReview(check: WorkOrderCheckPresentation): boolean {
  return check.level === "critical" || check.level === "caution";
}

function checksSummary(checks: WorkOrderCheckPresentation[]): string {
  const attention = checks.filter(checkNeedsReview).length;
  if (attention > 0) {
    return attention === 1 ? "1 check needs review" : `${attention} checks need review`;
  }
  if (checks.some((check) => check.level === "neutral")) {
    return "Checks not fully assessed";
  }
  return "All checks passed";
}

const STAGE_CHECK_GLYPH: Record<WorkOrderCheckLevel, { Icon: LucideIcon; className: string }> = {
  positive: { Icon: Check, className: STAGE_TONE.passedIcon },
  neutral: { Icon: Minus, className: "text-muted-foreground" },
  caution: { Icon: TriangleAlert, className: STAGE_TONE.waiting },
  critical: { Icon: X, className: STAGE_TONE.failed },
};

/** The stage board marks checks with plain glyphs in the status tones, as its run rows do. */
function CheckLevelIcon({ level }: { level: WorkOrderCheckLevel }) {
  const label = workOrderCheckLevelLabel(level);
  if (!useStageBoardLayout()) return <CheckStatusIcon level={level} label={label} className="mt-0.5" />;
  const { Icon, className } = STAGE_CHECK_GLYPH[level];
  return (
    <span className="mt-0.5 flex size-4 shrink-0 items-center justify-center" role="img" aria-label={label}>
      <Icon className={cn("size-3.5 stroke-[2.25]", className)} aria-hidden />
    </span>
  );
}

function ConsoleCheckRow({ check }: { check: WorkOrderCheckPresentation }) {
  return (
    <div data-testid={`split-run-check-${check.id}`} className="flex min-w-0 gap-2.5 py-3">
      <CheckLevelIcon level={check.level} />
      <div className="min-w-0 flex-1">
        <p className="text-[13px] font-medium text-foreground">{workOrderCheckDisplayName(check)}</p>
        {check.summary ? <p className="mt-0.5 text-[12px] leading-4 text-muted-foreground">{check.summary}</p> : null}
      </div>
    </div>
  );
}
