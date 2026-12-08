import type { FactoriesFactoryPullRequest, FactoriesFactoryPullRequestMergeability } from "@/api-client";

import { selectWorkOrderCardPullRequest } from "../../lib/workOrderCardPullRequest";
import { pullRequestLabel, pullRequestState } from "../../lib/workOrderPullRequest";

import type { SplitRunFooter, SplitRunFooterNote } from "./splitRunFooter";

/**
 * `https://github.com/<owner>/<repo>/pull/<number>` or
 * `https://bitbucket.org/<workspace>/<repo>/pull-requests/<number>`,
 * each with an optional tail.
 */
const PULL_REQUEST_URL = /^https?:\/\/[^/]+\/[^/]+\/[^/]+\/(?:pull\/(\d+)|pull-requests\/(\d+))(?:[/?#]|$)/;

export interface PullRequestReviewTarget {
  href: string;
  number: number;
}

/**
 * A status note whose call to action opens a pull request. The Implement
 * line sets one when it opens or updates the pull request for a task.
 * The popup renders such a note as the pull-request review strip.
 */
export function pullRequestReviewNote(note: SplitRunFooterNote): PullRequestReviewTarget | undefined {
  const href = note.cta?.href;
  if (!href) {
    return undefined;
  }
  const match = PULL_REQUEST_URL.exec(href);
  if (!match) {
    return undefined;
  }
  return { href, number: Number(match[1] ?? match[2]) };
}

export function isPullRequestReviewFooter(footer: SplitRunFooter): boolean {
  return Boolean(
    footer.kind === "waiting" && footer.attentionCard && footer.note && pullRequestReviewNote(footer.note),
  );
}

export function trackedPullRequestReviewNote(
  pullRequests: FactoriesFactoryPullRequest[] | undefined,
  workOrderId: string | undefined,
): SplitRunFooterNote | undefined {
  const pullRequest = selectWorkOrderCardPullRequest(pullRequests, workOrderId ?? "")?.pullRequest;
  const href = pullRequest?.url?.trim();
  if (!pullRequest || pullRequestState(pullRequest.state) !== "open" || !href) {
    return undefined;
  }

  return {
    headline: PULL_REQUEST_REVIEW_COPY.headline,
    text: PULL_REQUEST_REVIEW_COPY.closing,
    cta: {
      label: `Review PR ${pullRequestLabel(pullRequest)}`,
      href,
    },
  };
}

/** Tracked pull requests that wait for review: open, with a link. */
export function openReviewPullRequests(
  pullRequests: FactoriesFactoryPullRequest[] | undefined,
): FactoriesFactoryPullRequest[] {
  return (pullRequests ?? []).filter(
    (pullRequest) => pullRequestState(pullRequest.state) === "open" && Boolean(pullRequest.url?.trim()),
  );
}

export function multiplePullRequestReviewCopy(count: number): PullRequestReviewCopy {
  return {
    headline: `${count} pull requests are ready for review`,
    closing: "This task closes when all pull requests are merged or closed.",
  };
}

export function pullRequestForReviewHref(
  pullRequests: FactoriesFactoryPullRequest[] | undefined,
  href: string,
): FactoriesFactoryPullRequest | undefined {
  const normalized = href.replace(/\/$/, "");
  return pullRequests?.find((pullRequest) => (pullRequest.url ?? "").replace(/\/$/, "") === normalized);
}

/** Pull requests with status support: GitHub and Bitbucket. */
export function supportsPullRequestStatus(pullRequest: FactoriesFactoryPullRequest | undefined): boolean {
  switch (pullRequest?.provider ?? "PROVIDER_GITHUB") {
    case "PROVIDER_GITHUB":
    case "PROVIDER_BITBUCKET":
      return true;
    default:
      return false;
  }
}

export function isMergedPullRequest(pullRequest: FactoriesFactoryPullRequest | undefined): boolean {
  return pullRequestState(pullRequest?.state) === "merged";
}

export interface PullRequestReviewCopy {
  headline: string;
  closing: string;
}

export type PullRequestReviewTone = "ready" | "waiting" | "failed";

/**
 * Visual tone for the pull-request review strip. Failed checks and conflicts
 * read as failed; pending checks or other blockers read as waiting; ready or
 * unknown status stays green.
 */
export function pullRequestReviewTone(mergeability?: FactoriesFactoryPullRequestMergeability): PullRequestReviewTone {
  switch (mergeability?.blockedReason) {
    case "BLOCKED_REASON_CHECK_FAILED":
    case "BLOCKED_REASON_CONFLICTING":
      return "failed";
    case "BLOCKED_REASON_CHECKS_UNFINISHED":
    case "BLOCKED_REASON_UNAVAILABLE":
    case "BLOCKED_REASON_DRAFT":
    case "BLOCKED_REASON_ACTIVE_RUN":
    case "BLOCKED_REASON_MISSING_INTEGRATION":
      return "waiting";
    default:
      return mergeability?.canMerge === false ? "waiting" : "ready";
  }
}

/**
 * Headline and closing line for the review strip. The merge gate knows the
 * checks state, so while checks run or fail the strip says that instead of
 * calling the pull request ready.
 */
export function pullRequestReviewCopy(mergeability?: FactoriesFactoryPullRequestMergeability): PullRequestReviewCopy {
  if (mergeability?.blockedReason === "BLOCKED_REASON_UNAVAILABLE") {
    return {
      headline: "Merge status is unavailable right now.",
      closing: PULL_REQUEST_REVIEW_COPY.closing,
    };
  }
  if (mergeability?.blockedReason === "BLOCKED_REASON_CHECKS_UNFINISHED") {
    return {
      headline: "The pull request waits for checks",
      closing: "You can review it now. This task closes when the pull request is merged or closed.",
    };
  }
  if (mergeability?.blockedReason === "BLOCKED_REASON_CHECK_FAILED") {
    return {
      headline: "A pull request check failed",
      closing: "Review the failed check on the pull request.",
    };
  }
  if (mergeability?.blockedReason === "BLOCKED_REASON_CONFLICTING") {
    return {
      headline: "The pull request has conflicts",
      closing: "Resolve the conflicts on the pull request before merge.",
    };
  }
  return { headline: PULL_REQUEST_REVIEW_COPY.headline, closing: PULL_REQUEST_REVIEW_COPY.closing };
}

export const PULL_REQUEST_REVIEW_COPY = {
  headline: "The pull request is ready for review",
  closing: "This task closes when the pull request is merged or closed.",
  moreActions: "More actions",
  merged: "The pull request is merged.",
} as const;
