import type { FactoriesFactoryPullRequest } from "@/api-client";
import { cn } from "@/lib/utils";

import { STAGE_TONE } from "./redesign/stageBoardTone";
import { PULL_REQUEST_REVIEW_COPY, type PullRequestReviewTone } from "./splitRunPullRequestReview";
import { usePullRequestReviewStatus } from "./usePullRequestReviewStatus";

const STATUS_TONE_CLASSNAME: Record<PullRequestReviewTone, string> = {
  ready: "text-foreground/70",
  waiting: STAGE_TONE.waiting,
  failed: STAGE_TONE.failed,
};

export function SplitRunPullRequestStatus({
  organizationId,
  factoryId,
  pullRequest,
  compact = false,
}: {
  organizationId?: string;
  factoryId?: string;
  pullRequest?: FactoriesFactoryPullRequest;
  compact?: boolean;
}) {
  const { merged, mergeability, tone } = usePullRequestReviewStatus(organizationId, factoryId, pullRequest);
  const message = merged
    ? PULL_REQUEST_REVIEW_COPY.merged
    : mergeability && !mergeability.canMerge
      ? mergeability.message
      : undefined;
  if (!message) {
    return null;
  }
  return (
    <p
      className={cn(compact ? "text-[12px] leading-4" : "text-[13px] leading-5", STATUS_TONE_CLASSNAME[tone])}
      data-testid={merged ? "split-run-pr-merged" : "split-run-pr-status"}
      data-tone={tone}
    >
      {message}
    </p>
  );
}
