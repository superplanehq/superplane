import { ArrowUpRight } from "lucide-react";

import { Button } from "@/components/ui/button";

import { STAGE_REVIEW_BUTTON_BY_TONE } from "./redesign/stageBoardTone";
import type { PullRequestReviewTone } from "./splitRunPullRequestReview";

export function ReviewNoteCopy({ copy }: { copy: { headline: string; closing: string } }) {
  return (
    <>
      <h3 className="text-[15px] leading-5 font-semibold text-foreground">{copy.headline}</h3>
      <p className="mt-1 text-[13px] leading-5 text-muted-foreground">{copy.closing}</p>
    </>
  );
}

/** The review link. The stage board shows it as a full-width tinted bar matching the review tone. */
export function ReviewLinkButton({
  href,
  label,
  ariaLabel,
  tone = "ready",
}: {
  href: string;
  label: string;
  ariaLabel?: string;
  tone?: PullRequestReviewTone;
}) {
  return (
    <Button asChild size="sm" className={STAGE_REVIEW_BUTTON_BY_TONE[tone]}>
      <a
        href={href}
        target="_blank"
        rel="noreferrer"
        aria-label={ariaLabel}
        data-testid="split-run-pull-request-cta"
        data-tone={tone}
      >
        {label}
        <ArrowUpRight className="size-3.5" aria-hidden />
      </a>
    </Button>
  );
}
