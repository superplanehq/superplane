import { Ellipsis, ExternalLink, GitPullRequest } from "lucide-react";
import type { ReactNode } from "react";

import type { FactoriesFactoryPullRequest } from "@/api-client";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/ui/dropdownMenu";

import { ReviewLinkButton, ReviewNoteCopy } from "./pullRequestReviewParts";
import { STAGE_REVIEW_CARD_BY_TONE } from "./redesign/stageBoardTone";
import { ContinueFixesButton, MultiPullRequestReviewNote } from "./SplitRunMultiPullRequestReview";
import { SplitRunPullRequestStatus } from "./SplitRunPullRequestStatus";
import type { SplitRunDecisionTone, SplitRunFooterAction, SplitRunFooterNote } from "./splitRunFooter";
import {
  openReviewPullRequests,
  PULL_REQUEST_REVIEW_COPY,
  pullRequestForReviewHref,
  pullRequestReviewNote,
  type PullRequestReviewCopy,
  type PullRequestReviewTarget,
  type PullRequestReviewTone,
} from "./splitRunPullRequestReview";
import { usePullRequestReviewStatus } from "./usePullRequestReviewStatus";

const MARK_CLASSNAME = "flex shrink-0 items-center justify-center rounded-full text-white";

const STANDARD_TONE: Record<PullRequestReviewTone, { container: string; mark: string; button: string }> = {
  ready: {
    container: "border-[color:var(--status-completed-border)] bg-[color:var(--status-completed-bg)]",
    mark: "bg-emerald-600",
    button: "bg-emerald-600 text-white hover:bg-emerald-700",
  },
  waiting: {
    container: "border-[color:var(--status-waiting-border)] bg-[color:var(--status-waiting-bg)]",
    mark: "bg-amber-600",
    button: "bg-amber-600 text-white hover:bg-amber-700",
  },
  failed: {
    container: "border-[color:var(--status-failed-border)] bg-[color:var(--status-failed-bg)]",
    mark: "bg-red-600",
    button: "bg-red-600 text-white hover:bg-red-700",
  },
};

/**
 * Decision strip for a task whose pull request is open. One message (the
 * pull request is ready), one large call to action (review it), and a
 * three-step guide. The automation-authored headline and body are not
 * shown here; the steps say the same thing in a scannable form. Close
 * actions stay available behind More so they do not compete with review.
 */
export function SplitRunPullRequestReviewNote({
  ctaLabel,
  pullRequest,
  trackedPullRequest,
  organizationId,
  factoryId,
  compact = false,
  ctaOnly = false,
  continueFixes,
  actionBusy = false,
  children,
}: {
  ctaLabel: string;
  pullRequest: PullRequestReviewTarget;
  trackedPullRequest?: FactoriesFactoryPullRequest;
  organizationId?: string;
  factoryId?: string;
  /** Resumes paused automatic fixes. Set only while fixes are paused. */
  continueFixes?: () => void;
  actionBusy?: boolean;
  compact?: boolean;
  /** Pull request title, then scores, then the review action. The closing line stays off. */
  ctaOnly?: boolean;
  children?: ReactNode;
}) {
  const { copy, tone } = usePullRequestReviewStatus(organizationId, factoryId, trackedPullRequest);
  if (ctaOnly) {
    return (
      <div
        className="flex flex-col gap-3"
        data-testid="split-run-attention-note"
        data-variant="pull-request"
        data-tone={tone}
      >
        <h3 className="text-[14px] font-semibold leading-5 text-foreground">{copy.headline}</h3>
        {children}
        <ReviewCallToAction
          ctaLabel={ctaLabel}
          pullRequest={pullRequest}
          trackedPullRequest={trackedPullRequest}
          organizationId={organizationId}
          factoryId={factoryId}
          tone={tone}
          continueFixes={continueFixes}
          actionBusy={actionBusy}
        />
      </div>
    );
  }
  if (compact) {
    return (
      <CompactPullRequestReviewNote
        ctaLabel={ctaLabel}
        pullRequest={pullRequest}
        trackedPullRequest={trackedPullRequest}
        organizationId={organizationId}
        factoryId={factoryId}
        copy={copy}
        tone={tone}
        continueFixes={continueFixes}
        actionBusy={actionBusy}
      />
    );
  }

  const standardTone = STANDARD_TONE[tone];
  return (
    <div
      className={cn("border-t px-5 py-5", standardTone.container)}
      data-testid="split-run-attention-note"
      data-variant="pull-request"
      data-tone={tone}
    >
      <div className="flex items-start gap-3.5">
        <span className={cn(MARK_CLASSNAME, standardTone.mark, "size-10")} aria-hidden>
          <GitPullRequest className="size-5" />
        </span>

        <div className="min-w-0 flex-1">
          <h3 className="text-[18px] font-semibold leading-6 tracking-[-0.02em] text-foreground">{copy.headline}</h3>
          <div className="mt-4 flex flex-wrap items-center gap-x-4 gap-y-2">
            <Button
              asChild
              size="lg"
              className={cn("h-11 px-6 text-[15px] font-semibold shadow-sm", standardTone.button)}
            >
              <a
                href={pullRequest.href}
                target="_blank"
                rel="noreferrer"
                data-testid="split-run-pull-request-cta"
                data-tone={tone}
              >
                <GitPullRequest className="size-[18px]" aria-hidden />
                {ctaLabel}
                <ExternalLink className="size-4" aria-hidden />
              </a>
            </Button>
            <ContinueFixesButton onContinue={continueFixes} disabled={actionBusy} size="lg" />
            <SplitRunPullRequestStatus
              organizationId={organizationId}
              factoryId={factoryId}
              pullRequest={trackedPullRequest}
            />
            <p className="text-[13px] leading-5 text-foreground/70">{copy.closing}</p>
          </div>
        </div>
      </div>
    </div>
  );
}

function CompactPullRequestReviewNote({
  ctaLabel,
  pullRequest,
  trackedPullRequest,
  organizationId,
  factoryId,
  copy,
  tone,
  continueFixes,
  actionBusy,
}: {
  ctaLabel: string;
  pullRequest: PullRequestReviewTarget;
  trackedPullRequest?: FactoriesFactoryPullRequest;
  organizationId?: string;
  factoryId?: string;
  copy: PullRequestReviewCopy;
  tone: PullRequestReviewTone;
  continueFixes?: () => void;
  actionBusy: boolean;
}) {
  return (
    <div
      className={STAGE_REVIEW_CARD_BY_TONE[tone]}
      data-testid="split-run-attention-note"
      data-variant="pull-request"
      data-tone={tone}
    >
      <div className="min-w-0">
        <ReviewNoteCopy copy={copy} />
        <div className="mt-3">
          <ReviewCallToAction
            ctaLabel={ctaLabel}
            pullRequest={pullRequest}
            trackedPullRequest={trackedPullRequest}
            organizationId={organizationId}
            factoryId={factoryId}
            tone={tone}
            continueFixes={continueFixes}
            actionBusy={actionBusy}
          />
        </div>
      </div>
    </div>
  );
}

function ReviewCallToAction({
  ctaLabel,
  pullRequest,
  trackedPullRequest,
  organizationId,
  factoryId,
  tone,
  continueFixes,
  actionBusy,
}: {
  ctaLabel: string;
  pullRequest: PullRequestReviewTarget;
  trackedPullRequest?: FactoriesFactoryPullRequest;
  organizationId?: string;
  factoryId?: string;
  tone: PullRequestReviewTone;
  continueFixes?: () => void;
  actionBusy: boolean;
}) {
  return (
    <div className="flex flex-wrap items-center gap-2">
      <ReviewLinkButton href={pullRequest.href} label={ctaLabel} tone={tone} />
      <ContinueFixesButton onContinue={continueFixes} disabled={actionBusy} />
      <SplitRunPullRequestStatus
        organizationId={organizationId}
        factoryId={factoryId}
        pullRequest={trackedPullRequest}
        compact
      />
    </div>
  );
}

function MoreActionsMenu({
  actions,
  disabled,
  onAction,
}: {
  actions: SplitRunFooterAction[];
  disabled: boolean;
  onAction?: (action: SplitRunFooterAction) => void;
}) {
  if (actions.length === 0) {
    return null;
  }
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          className="flex h-6 w-6 shrink-0 items-center justify-center rounded-full text-foreground/70 hover:bg-slate-950/5 dark:hover:bg-white/10"
          aria-label={PULL_REQUEST_REVIEW_COPY.moreActions}
          disabled={disabled}
          data-testid="split-run-more-actions"
        >
          <Ellipsis className="size-4" aria-hidden />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="min-w-40">
        {actions.map((action) => (
          <DropdownMenuItem
            key={action.id}
            onSelect={() => onAction?.(action)}
            data-testid={`split-run-footer-${action.id}`}
          >
            {action.label}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

export function WaitingPullRequestReview({
  note,
  tone,
  actions,
  actionBusy,
  compact = false,
  actionsOnly = false,
  ctaOnly = false,
  organizationId,
  factoryId,
  pullRequests,
  onAction,
  children,
}: {
  note: SplitRunFooterNote;
  tone: SplitRunDecisionTone;
  actions: SplitRunFooterAction[];
  actionBusy: boolean;
  compact?: boolean;
  actionsOnly?: boolean;
  /** Pull request title, then scores, then the review action. */
  ctaOnly?: boolean;
  organizationId?: string;
  factoryId?: string;
  pullRequests?: FactoriesFactoryPullRequest[];
  onAction?: (action: SplitRunFooterAction) => void;
  children?: ReactNode;
}) {
  const pullRequest = tone === "waiting" && note.cta ? pullRequestReviewNote(note) : undefined;
  if (!pullRequest || !note.cta) {
    return null;
  }
  const continueAction = actions.find((action) => action.kind === "continue-fixes");
  if (actionsOnly) {
    return <MoreActionsMenu actions={actions} disabled={actionBusy} onAction={onAction} />;
  }
  const openPullRequests = openReviewPullRequests(pullRequests);
  if (openPullRequests.length > 1) {
    return (
      <MultiPullRequestReviewNote
        pullRequests={openPullRequests}
        organizationId={organizationId}
        factoryId={factoryId}
        continueFixes={continueAction ? () => onAction?.(continueAction) : undefined}
        actionBusy={actionBusy}
      />
    );
  }
  return (
    <SplitRunPullRequestReviewNote
      ctaLabel={note.cta.label}
      pullRequest={pullRequest}
      trackedPullRequest={pullRequestForReviewHref(pullRequests, pullRequest.href)}
      organizationId={organizationId}
      factoryId={factoryId}
      compact={compact}
      ctaOnly={ctaOnly}
      continueFixes={continueAction ? () => onAction?.(continueAction) : undefined}
      actionBusy={actionBusy}
    >
      {children}
    </SplitRunPullRequestReviewNote>
  );
}
