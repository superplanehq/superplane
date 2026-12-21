import { useAccount } from "@/contexts/useAccount";
import {
  onboardingAttemptParams,
  readOnboardingCreditPurchase,
  type OnboardingCreditPurchase,
} from "./onboardingStepPath";
import { useOnboardingEntryPath } from "./useOnboardingEntryPath";
import { useCallback, useState } from "react";
import { useLocation, useNavigate } from "react-router";
import { Button } from "@/components/ui/button";
import { getApiErrorMessage } from "@/lib/errors";
import { useCreateHostedCreditCheckout } from "@/hooks/useLLMModelAllowlists";
import { FirstRunStartingCredits } from "./first-run/FirstRunStartingCredits";
import { FirstRunCreditPurchase } from "./first-run/FirstRunCreditPurchase";
import { FirstRunCardScreenHost } from "./FirstRunCardScreenHost";
import type { OnboardingCardStep } from "./useOnboardingCardStep";
import type { FirstRunSetupFlow } from "./useFirstRunSetupFlow";
import type { FirstRunChrome } from "./first-run/firstRunTypes";
import { FirstRunHeading, FirstRunShell } from "./first-run/FirstRunShell";

export function FirstRunStartingCreditHost({
  organizationId,
  flow,
  onChoose,
  onBusyChange,
  resumeCard = false,
  chrome,
}: {
  organizationId: string;
  flow: Pick<FirstRunSetupFlow, "screen" | "busy" | "finishSetup"> & {
    cardStep: OnboardingCardStep;
    goToScreen?: FirstRunSetupFlow["goToScreen"];
  };
  onChoose: () => void;
  onBusyChange?: (busy: boolean) => void;
  resumeCard?: boolean;
  chrome: FirstRunChrome;
}) {
  const { cardStep, goToScreen, screen } = flow;
  const location = useLocation();
  const entryPath = useOnboardingEntryPath();
  const selected = goToScreen ? readOnboardingCreditPurchase(location.search) : undefined;
  const panel = useInlineCardPanel(chrome, resumeCard || screen === "credit-card", selected, onBusyChange);
  const { account } = useAccount();
  const checkout = useCreateHostedCreditCheckout(organizationId);
  if (!cardStep.ready) return <CreditLoading cardStep={cardStep} chrome={chrome} />;
  const { availableSignup, anticipatedGrant, ...credit } = startingCreditBalance(
    cardStep,
    account?.available_signup_credit_cents,
  );
  const canChoosePack = goToScreen != null && canChooseCreditPack(cardStep);
  const continueWithoutPurchase = () => {
    onChoose();
    if (cardStep.required) panel.open();
    else void flow.finishSetup();
  };
  const openCheckout = async (purchase: OnboardingCreditPurchase) => {
    const params = onboardingAttemptParams(entryPath ?? location.pathname + location.search);
    params.set("step", "complete");
    const url = await checkout.mutateAsync({ ...purchase, returnPath: `${location.pathname}?${params}` });
    window.location.assign(url);
  };
  const purchase = panel.purchase;
  const cardContent = panel.active && (
    <FirstRunCardScreenHost
      inline
      onBusyChange={panel.setBusy}
      organizationId={organizationId}
      chrome={panel.chrome}
      flow={{
        ...flow,
        reviewedPurchase: purchase,
        finishSetup: async () => {
          if (!purchase) return flow.finishSetup();
          try {
            await openCheckout(purchase);
          } catch {
            goToScreen?.("credit-packs", purchase);
          }
        },
      }}
    />
  );
  const choosingPack = panel.active ? Boolean(purchase) : screen === "credit-packs" || Boolean(selected);
  if (choosingPack && canChoosePack) {
    return (
      <FirstRunCreditPurchase
        key={location.search}
        organizationId={organizationId}
        signup={credit.signup + anticipatedGrant}
        balance={credit.balance + anticipatedGrant}
        memberLimit={credit.memberLimit}
        chrome={panel.chrome}
        cardContent={cardContent}
        initialReview={purchase ?? selected}
        needsCard={cardStep.required}
        checkoutError={
          checkout.isError
            ? getApiErrorMessage(checkout.error, "Could not open checkout. Review the subtotal and try again.")
            : undefined
        }
        onBack={() => goToScreen("credits")}
        onContinue={continueWithoutPurchase}
        onCheckout={async (purchase) => {
          if (cardStep.required) panel.open(purchase);
          else await openCheckout(purchase);
        }}
      />
    );
  }
  return (
    <FirstRunStartingCredits
      {...credit}
      chrome={panel.chrome}
      cardContent={cardContent}
      availableSignup={availableSignup}
      needsCard={!cardStep.hasPaymentMethod}
      onContinue={continueWithoutPurchase}
      onAdd={canChoosePack ? () => goToScreen("credit-packs") : undefined}
    />
  );
}

// History state restores the panel and the reviewed amount on refresh while
// the address continues to identify the credit screen.
function useInlineCardPanel(
  chrome: FirstRunChrome,
  resume: boolean,
  selected?: OnboardingCreditPurchase,
  onBusyChange?: (busy: boolean) => void,
) {
  const { pathname, search, hash, state } = useLocation();
  const navigate = useNavigate();
  const [busy, setBusy] = useState(false);
  const updateBusy = useCallback(
    (pending: boolean) => {
      setBusy(pending);
      onBusyChange?.(pending);
    },
    [onBusyChange],
  );
  const panel: { purchase?: OnboardingCreditPurchase } | false =
    state?.startingCreditCard ?? (resume && { purchase: selected });
  function setPanel(next: typeof panel) {
    void navigate(
      { pathname, search, hash },
      {
        replace: true,
        preventScrollReset: true,
        state: { ...state, startingCreditCard: next },
      },
    );
  }
  return {
    active: Boolean(panel),
    purchase: panel ? panel.purchase : undefined,
    setBusy: updateBusy,
    open: (purchase?: OnboardingCreditPurchase) => setPanel({ purchase }),
    chrome: panel
      ? {
          ...chrome,
          stepIndex: (chrome.stepCount ?? chrome.stepIndex + 1) - 1,
          busy: chrome.busy || busy,
          onBack: () => setPanel(false),
        }
      : chrome,
  };
}

function CreditLoading({ cardStep, chrome }: { cardStep: OnboardingCardStep; chrome: FirstRunChrome }) {
  return (
    <FirstRunShell testId="first-run-credit-loading" chrome={chrome}>
      <FirstRunHeading headline="Starting credits">
        <p role={cardStep.failed ? "alert" : "status"}>
          {cardStep.failed ? "SuperPlane could not load your billing details." : "Loading your billing details…"}
        </p>
      </FirstRunHeading>
      {cardStep.failed && <Button onClick={() => void cardStep.refetch()}>Try again</Button>}
    </FirstRunShell>
  );
}

function canChooseCreditPack(card: OnboardingCardStep) {
  return card.available && (card.creditPurchaseAllowed || (card.required && card.payAsYouGo));
}

function startingCreditBalance(card: OnboardingCardStep, signupOffer = 0) {
  const availableSignup = card.planActive ? 0 : signupOffer;
  return {
    availableSignup,
    anticipatedGrant: card.welcomeCreditCents ? 0 : availableSignup,
    signup: card.welcomeCreditCents ?? 0,
    balance: card.remainingCreditCents ?? 0,
    memberLimit: card.payAsYouGo?.seatMaximum,
  };
}
