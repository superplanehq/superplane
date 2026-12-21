import { ArrowUpRight } from "lucide-react";

import { Button } from "@/components/ui/button";

import { STAGE_REVIEW_BUTTON } from "./redesign/stageBoardTone";

export function ReviewNoteCopy({ copy }: { copy: { headline: string; closing: string } }) {
  return (
    <>
      <h3 className="text-[15px] leading-5 font-semibold text-foreground">{copy.headline}</h3>
      <p className="mt-1 text-[13px] leading-5 text-muted-foreground">{copy.closing}</p>
    </>
  );
}

/** The review link. The stage board shows it as a full-width green bar. */
export function ReviewLinkButton({ href, label, ariaLabel }: { href: string; label: string; ariaLabel?: string }) {
  return (
    <Button asChild size="sm" className={STAGE_REVIEW_BUTTON}>
      <a href={href} target="_blank" rel="noreferrer" aria-label={ariaLabel} data-testid="split-run-pull-request-cta">
        {label}
        <ArrowUpRight className="size-3.5" aria-hidden />
      </a>
    </Button>
  );
}
