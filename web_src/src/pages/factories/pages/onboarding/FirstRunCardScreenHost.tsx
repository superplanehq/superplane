import type { CardPresentation } from "./first-run/FirstRunCardLayout";
import { FirstRunCardForm } from "./first-run/FirstRunCardForm";
import { FirstRunCardScreen } from "./first-run/FirstRunCardScreen";
import { FirstRunCardReturnScreen } from "./first-run/FirstRunCardReturnScreen";
import type { FirstRunSphereProps } from "./first-run/FirstRunSpherePane";
import type { FirstRunChrome } from "./first-run/firstRunTypes";
import { useOnboardingCardFlow, type CardStepFlow } from "./useOnboardingCardFlow";

export function FirstRunCardScreenHost({
  organizationId,
  flow,
  chrome,
  sphere,
  ...presentation
}: CardPresentation & {
  organizationId: string;
  flow: CardStepFlow;
  chrome: FirstRunChrome;
  sphere?: FirstRunSphereProps;
}) {
  const { cardStep } = flow;
  const { session, returned, error, working, planKey, continueSetup, cardSaved, backToCardSetup, retryCard } =
    useOnboardingCardFlow(organizationId, flow);
  const payAsYouGo = !cardStep.planActive || planKey === "pay_as_you_go";
  const memberLimit = cardStep.payAsYouGo?.seatMaximum;
  const busy = flow.busy || (!cardStep.failed && (working || !cardStep.ready));
  const billingError = cardStep.failed ? "SuperPlane could not verify billing. Try again." : error;
  if (session)
    return (
      <FirstRunCardForm
        {...presentation}
        busy={busy}
        key={session.token}
        session={session}
        chrome={chrome}
        sphere={sphere}
        onSaved={cardSaved}
        onBack={chrome.onBack}
        onRetry={retryCard}
        payAsYouGo={payAsYouGo}
        memberLimit={memberLimit}
        welcomeCreditCents={cardStep.welcomeCreditCents}
      />
    );

  if (returned) {
    return (
      <FirstRunCardReturnScreen
        {...presentation}
        chrome={chrome}
        sphere={sphere}
        busy={busy}
        error={billingError}
        onRetry={() => void (cardStep.failed ? cardStep.refetch() : continueSetup(true))}
        onBack={backToCardSetup}
      />
    );
  }

  return (
    <FirstRunCardScreen
      {...presentation}
      available={Boolean(planKey) && !cardStep.failed}
      cardSaved={cardStep.hasPaymentMethod}
      payAsYouGo={payAsYouGo}
      memberLimit={memberLimit}
      welcomeCreditCents={cardStep.welcomeCreditCents}
      error={billingError}
      busy={busy}
      chrome={chrome}
      sphere={sphere}
      onContinue={() => void continueSetup(false)}
      onRetry={() => void cardStep.refetch()}
    />
  );
}
