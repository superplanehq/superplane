import type { FactoriesFactoryPullRequest } from "@/api-client";
import { safeExternalUrl } from "@/lib/safeExternalUrl";
import { cn } from "@/lib/utils";
import { GitMerge, GitPullRequest, GitPullRequestClosed, GitPullRequestDraft, type LucideIcon } from "lucide-react";

import { workOrderChipStyle } from "../lib/workOrderAttention";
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

const PR_CHIP_ICON: Record<FactoryPullRequestState, LucideIcon> = {
  open: GitPullRequest,
  draft: GitPullRequestDraft,
  merged: GitMerge,
  closed: GitPullRequestClosed,
};

/**
 * Compact pill for a pull request attached to a task. Open requests use
 * Review plus the number. The pill opens the pull request and does not
 * open the task card.
 */
export function WorkOrderPullRequestChip({
  pullRequest,
  extraCount = 0,
  stageRunDesign = false,
}: {
  pullRequest: FactoriesFactoryPullRequest;
  extraCount?: number;
  stageRunDesign?: boolean;
}) {
  const chip = workOrderChipStyle(stageRunDesign);
  const state = pullRequestState(pullRequest.state);
  const Icon = PR_CHIP_ICON[state];
  const visible = workOrderCardPullRequestVisibleLabel(pullRequest, extraCount);
  const ariaLabel = workOrderCardPullRequestAriaLabel(pullRequest, extraCount);
  const title = pullRequest.title?.trim() || ariaLabel;
  const href = safeExternalUrl(pullRequest.url);
  const className = cn(chip.base, chip.tone[PR_CHIP_TONE[state]]);
  const body = (
    <>
      {stageRunDesign ? null : <Icon className="size-3 shrink-0" aria-hidden />}
      <span className="truncate">{visible}</span>
    </>
  );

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

export function WorkOrderMergeableChip({ stageRunDesign = false }: { stageRunDesign?: boolean }) {
  const chip = workOrderChipStyle(stageRunDesign);
  return (
    <span className={cn(chip.base, chip.tone.green)} data-testid="work-order-mergeable-chip">
      {stageRunDesign ? null : <GitMerge className="size-3 shrink-0" aria-hidden />}
      <span>Mergeable</span>
    </span>
  );
}
