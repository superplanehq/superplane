import { ArrowUpRight, ExternalLink } from "lucide-react";

import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

import { STAGE_REVIEW_BUTTON } from "./redesign/stageBoardTone";
import { useStageBoardLayout } from "./taskRuns/taskRunsContext";

export function ReviewNoteCopy({
  copy,
  stageBoard,
}: {
  copy: { headline: string; closing: string };
  stageBoard: boolean;
}) {
  return (
    <>
      <h3 className={cn("font-semibold leading-5 text-foreground", stageBoard ? "text-[15px]" : "text-[14px]")}>
        {copy.headline}
      </h3>
      <p
        className={cn(
          "mt-1",
          stageBoard ? "text-[13px] leading-5 text-muted-foreground" : "text-[12px] leading-4 text-foreground/70",
        )}
      >
        {copy.closing}
      </p>
    </>
  );
}

/** The review link. The stage board shows it as a full-width green bar. */
export function ReviewLinkButton({ href, label, ariaLabel }: { href: string; label: string; ariaLabel?: string }) {
  const stageBoard = useStageBoardLayout();
  const Icon = stageBoard ? ArrowUpRight : ExternalLink;
  return (
    <Button
      asChild
      size="sm"
      className={
        stageBoard ? STAGE_REVIEW_BUTTON : "bg-emerald-600 font-semibold text-white shadow-sm hover:bg-emerald-700"
      }
    >
      <a href={href} target="_blank" rel="noreferrer" aria-label={ariaLabel} data-testid="split-run-pull-request-cta">
        {label}
        <Icon className="size-3.5" aria-hidden />
      </a>
    </Button>
  );
}
