import type { FactoriesFactoryPullRequest } from "@/api-client";
import { Button } from "@/components/ui/button";
import { safeExternalUrl } from "@/lib/safeExternalUrl";

import { pullRequestRepositoryLabel } from "../../lib/workOrderPullRequest";
import { PullRequestConfidence } from "./redesign/consoleCheckRows";
import { ReviewLinkButton, ReviewNoteCopy } from "./pullRequestReviewParts";
import { reviewNoteBoxClassName } from "./splitRunNoteActionStyle";
import { useStageBoardLayout } from "./taskRuns/taskRunsContext";
import { SplitRunPullRequestStatus } from "./SplitRunPullRequestStatus";
import { multiplePullRequestReviewCopy } from "./splitRunPullRequestReview";

/**
 * A task with pull requests in several repositories: one compact row per
 * pull request, each with its repository, title, status, and review link.
 * Numbers repeat across repositories, so the row names the repository.
 */
export function MultiPullRequestReviewNote({
  pullRequests,
  organizationId,
  factoryId,
  stacked,
  continueFixes,
  actionBusy,
}: {
  pullRequests: FactoriesFactoryPullRequest[];
  organizationId?: string;
  factoryId?: string;
  stacked: boolean;
  continueFixes?: () => void;
  actionBusy: boolean;
}) {
  const copy = multiplePullRequestReviewCopy(pullRequests.length);
  const stageBoard = useStageBoardLayout();
  return (
    <div
      className={reviewNoteBoxClassName(stacked, stageBoard)}
      data-testid="split-run-attention-note"
      data-variant="pull-request"
    >
      <ReviewNoteCopy copy={copy} stageBoard={stageBoard} />
      <ul aria-label="Pull requests" className="mt-3 flex flex-col divide-y divide-foreground/10">
        {pullRequests.map((pullRequest, index) => (
          <li key={pullRequest.id ?? pullRequest.url ?? index} className="py-2.5 first:pt-0 last:pb-0">
            <ReviewPullRequestRow pullRequest={pullRequest} organizationId={organizationId} factoryId={factoryId} />
          </li>
        ))}
      </ul>
      {continueFixes ? (
        <div className="mt-3">
          <ContinueFixesButton onContinue={continueFixes} disabled={actionBusy} />
        </div>
      ) : null}
    </div>
  );
}

function ReviewPullRequestRow({
  pullRequest,
  organizationId,
  factoryId,
}: {
  pullRequest: FactoriesFactoryPullRequest;
  organizationId?: string;
  factoryId?: string;
}) {
  const href = safeExternalUrl(pullRequest.url);
  const label = pullRequestRepositoryLabel(pullRequest);
  const title = pullRequest.title?.trim();
  const stageBoard = useStageBoardLayout();
  return (
    <div className="flex min-w-0 flex-col gap-2" data-testid="split-run-review-pull-request">
      <div className="min-w-0">
        <p className="truncate text-[12px] leading-4 text-muted-foreground">{label}</p>
        {title ? <p className="line-clamp-2 text-[13px] font-medium leading-5 text-foreground">{title}</p> : null}
      </div>
      {stageBoard ? null : <PullRequestConfidence repository={pullRequest.repository} />}
      <div className="flex flex-wrap items-center gap-2">
        {href ? <ReviewLinkButton href={href} label="Review" ariaLabel={`Review ${label}`} /> : null}
        <SplitRunPullRequestStatus
          organizationId={organizationId}
          factoryId={factoryId}
          pullRequest={pullRequest}
          compact
        />
      </div>
    </div>
  );
}

/** Resumes paused automatic fixes. Renders nothing when fixes are not paused. */
export function ContinueFixesButton({
  onContinue,
  disabled,
  size = "sm",
}: {
  onContinue?: () => void;
  disabled: boolean;
  size?: "sm" | "lg";
}) {
  if (!onContinue) {
    return null;
  }
  return (
    <Button
      type="button"
      size={size}
      disabled={disabled}
      onClick={onContinue}
      data-testid="split-run-footer-continue-fixes"
    >
      Continue fixes
    </Button>
  );
}
