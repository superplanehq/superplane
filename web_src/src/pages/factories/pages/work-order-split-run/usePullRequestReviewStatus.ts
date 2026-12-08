import type { FactoriesFactoryPullRequest, FactoriesFactoryPullRequestMergeability } from "@/api-client";
import { useExperimentalFeature } from "@/hooks/useExperimentalFeature";
import { useFactoryPullRequestMergeability } from "@/hooks/useFactoryPullRequestMergeability";
import { FEATURE_FACTORY_PULL_REQUEST_MERGE } from "@/lib/experimentalFeatures";

import {
  isMergedPullRequest,
  pullRequestReviewCopy,
  pullRequestReviewTone,
  supportsPullRequestStatus,
  type PullRequestReviewCopy,
  type PullRequestReviewTone,
} from "./splitRunPullRequestReview";

export interface PullRequestReviewStatus {
  merged: boolean;
  mergeability?: FactoriesFactoryPullRequestMergeability;
  copy: PullRequestReviewCopy;
  tone: PullRequestReviewTone;
}

/**
 * Resolves the merge status, review copy, and visual tone for a tracked pull
 * request. Without the status feature flag, the gate is not fetched and the
 * review strip stays in the default ready state.
 */
export function usePullRequestReviewStatus(
  organizationId: string | undefined,
  factoryId: string | undefined,
  pullRequest: FactoriesFactoryPullRequest | undefined,
): PullRequestReviewStatus {
  const { has } = useExperimentalFeature(organizationId);
  const supported = supportsPullRequestStatus(pullRequest) && Boolean(pullRequest?.id);
  const merged = supported && isMergedPullRequest(pullRequest);
  const enabled = Boolean(
    supported && !merged && organizationId && factoryId && has(FEATURE_FACTORY_PULL_REQUEST_MERGE),
  );
  const mergeabilityQuery = useFactoryPullRequestMergeability(
    organizationId ?? "",
    factoryId ?? "",
    pullRequest?.id ?? "",
    { enabled },
  );
  const mergeability = enabled ? mergeabilityQuery.data : undefined;
  return {
    merged,
    mergeability,
    copy: pullRequestReviewCopy(mergeability),
    tone: merged ? "ready" : pullRequestReviewTone(mergeability),
  };
}
