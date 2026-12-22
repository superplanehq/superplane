import { Button } from "@/components/ui/button";
import { LoadingButton } from "@/components/ui/loading-button";
import { cn } from "@/lib/utils";
import { Gift } from "lucide-react";

import { FIRST_RUN_COPY } from "./firstRunCopy";
import { FirstRunCardLayout, type CardPresentation } from "./FirstRunCardLayout";
import { FirstRunHeading } from "./FirstRunShell";
import type { FirstRunSphereProps } from "./FirstRunSpherePane";
import { creditPrimaryButton } from "./FirstRunStartingCredits";
import type { FirstRunChrome } from "./firstRunTypes";

const copy = FIRST_RUN_COPY.card;

export function FirstRunCardScreen({
  cardSaved = false,
  available = true,
  payAsYouGo,
  memberLimit,
  welcomeCreditCents,
  error,
  busy = false,
  chrome,
  sphere,
  onContinue,
  onRetry,
  ...presentation
}: CardPresentation & {
  cardSaved?: boolean;
  available?: boolean;
  payAsYouGo: boolean;
  memberLimit?: number;
  welcomeCreditCents?: number;
  error?: string;
  busy?: boolean;
  chrome?: FirstRunChrome;
  sphere?: FirstRunSphereProps;
  onContinue: () => void;
  onRetry?: () => void;
}) {
  const unavailable = !available && !busy;
  const message = error || (unavailable ? copy.unavailable : undefined);
  const actionClassName = cn({ [creditPrimaryButton]: presentation.inline });
  return (
    <FirstRunCardLayout
      {...presentation}
      testId="first-run-card"
      chrome={chrome}
      busy={busy}
      sphere={sphere}
      intro={
        <>
          <FirstRunHeading headline={cardSaved ? copy.savedHeading : copy.heading}>
            {payAsYouGo && <p>{copy.payAsYouGo(memberLimit)}</p>}
          </FirstRunHeading>
          <SignupCreditBanner remainingCents={welcomeCreditCents} />
        </>
      }
    >
      <div className="mt-5 space-y-3">
        {message && (
          <p role="alert" className="text-sm text-destructive">
            {message}
          </p>
        )}
        {unavailable ? (
          <Button className={actionClassName} onClick={onRetry}>
            {copy.retry}
          </Button>
        ) : (
          <LoadingButton
            type="button"
            className={cn("w-full", actionClassName)}
            loading={busy}
            loadingText={cardSaved ? copy.finishing : copy.opening}
            onClick={onContinue}
            data-testid={cardSaved ? "first-run-card-continue" : "first-run-add-card"}
          >
            {cardSaved ? copy.continue : error ? copy.retry : copy.heading}
          </LoadingButton>
        )}
      </div>
    </FirstRunCardLayout>
  );
}

export function SignupCreditBanner({ remainingCents = 0 }: { remainingCents?: number }) {
  if (!(remainingCents >= 1000)) return null;
  return (
    <div className="mt-5 flex items-start gap-3 rounded-lg border border-[#c5ebc3]/20 bg-[#c5ebc3]/[0.04] px-4 py-3.5">
      <Gift className="mt-0.5 size-4 shrink-0 text-[#c5ebc3]" aria-hidden />
      <div>
        <p className="text-[13px] font-medium text-[#c5ebc3]">{copy.credit}</p>
        <p className="mt-1 text-[12px] leading-5 text-muted-foreground">{copy.creditBody}</p>
      </div>
    </div>
  );
}
