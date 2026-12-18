import type { FactoriesFactoryPullRequest } from "@/api-client";
import { safeExternalUrl } from "@/lib/safeExternalUrl";
import { cn } from "@/lib/utils";

import { WORK_ORDER_CHIP_CLASSNAME, WORK_ORDER_CHIP_TONE } from "../lib/workOrderAttention";
import {
  workOrderCardPullRequestAriaLabel,
  workOrderCardPullRequestVisibleLabel,
} from "../lib/workOrderCardPullRequest";
import { pullRequestState, type FactoryPullRequestState } from "../lib/workOrderPullRequest";

const PR_CHIP_TONE = {
  open: "amber",
  draft: "slate",
  merged: "purple",
  closed: "red",
} as const satisfies Record<FactoryPullRequestState, string>;

/**
 * Compact pill for a pull request attached to a task. Open requests use
 * Review plus the number. The pill opens the pull request and does not
 * open the task card.
 */
export function WorkOrderPullRequestChip({
  pullRequest,
  extraCount = 0,
}: {
  pullRequest: FactoriesFactoryPullRequest;
  extraCount?: number;
}) {
  const state = pullRequestState(pullRequest.state);
  const visible = workOrderCardPullRequestVisibleLabel(pullRequest, extraCount);
  const ariaLabel = workOrderCardPullRequestAriaLabel(pullRequest, extraCount);
  const title = pullRequest.title?.trim() || ariaLabel;
  const href = safeExternalUrl(pullRequest.url);
  const tone = state === "merged" && pullRequest.provider === "PROVIDER_BITBUCKET" ? "green" : PR_CHIP_TONE[state];
  const className = cn(WORK_ORDER_CHIP_CLASSNAME, WORK_ORDER_CHIP_TONE[tone]);
  const body = <span className="truncate">{visible}</span>;

  return (
    <div className="pointer-events-auto relative z-10 max-w-full" onClick={(event) => event.stopPropagation()}>
      {href ? (
        <a
          href={href}
          target="_blank"
          rel="noopener noreferrer"
          className={className}
          aria-label={ariaLabel}
          title={title}
        >
          {body}
        </a>
      ) : (
        <span className={className} title={title}>
          {body}
        </span>
      )}
    </div>
  );
}

export function WorkOrderMergeableChip() {
  return (
    <span className={cn(WORK_ORDER_CHIP_CLASSNAME, WORK_ORDER_CHIP_TONE.green)} data-testid="work-order-mergeable-chip">
      <span>Mergeable</span>
    </span>
  );
}
