import type { FactoriesFactoryPullRequest } from "@/api-client";
import { safeExternalUrl } from "@/lib/safeExternalUrl";
import { cn } from "@/lib/utils";

import { WORK_ORDER_CHIP_CLASSNAME, WORK_ORDER_CHIP_TONE } from "../lib/workOrderAttention";
import {
  workOrderCardPullRequestAriaLabel,
  workOrderCardPullRequestVisibleLabel,
} from "../lib/workOrderCardPullRequest";
import { pullRequestState, type FactoryPullRequestState } from "../lib/workOrderPullRequest";

const PR_CHIP_CLASSNAME: Record<FactoryPullRequestState, string> = {
  open: WORK_ORDER_CHIP_TONE.amber,
  draft: WORK_ORDER_CHIP_TONE.slate,
  merged: WORK_ORDER_CHIP_TONE.purple,
  closed: WORK_ORDER_CHIP_TONE.red,
};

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
  const className = cn(WORK_ORDER_CHIP_CLASSNAME, PR_CHIP_CLASSNAME[state]);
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
      Mergeable
    </span>
  );
}
