import { useCallback, useEffect, useRef, useState } from "react";
import { useAccount } from "@/contexts/useAccount";
import { getApiErrorMessage } from "@/lib/errors";
import {
  activateOnboardingPlan,
  createOnboardingCardSession,
  resumeOnboardingPlan,
  type OnboardingCardSession,
} from "./onboardingCardPlan";
import type { OnboardingCardStep } from "./useOnboardingCardStep";
import { setOnboardingCreditPurchase, type OnboardingCreditPurchase } from "./onboardingStepPath";

export type CardStepFlow = {
  busy: boolean;
  cardStep: OnboardingCardStep;
  finishSetup: () => Promise<unknown>;
  reviewedPurchase?: OnboardingCreditPurchase;
};

export function useOnboardingCardFlow(organizationId: string, flow: CardStepFlow) {
  const [returnParams] = useState(() => new URLSearchParams(window.location.search));
  const [returned, setReturned] = useState(
    () => returnParams.has("card_setup") || returnParams.get("subscribed") === "1",
  );
  const [working, setWorking] = useState(returned);
  const [error, setError] = useState("");
  const [session, setSession] = useState<OnboardingCardSession>();
  const autoStarted = useRef(false);
  const checkoutReturn = useRef(returnParams.get("subscribed") === "1");
  const inFlight = useRef(false);
  const { cardStep } = flow;
  const { refreshAccount } = useAccount();
  const planKey = cardStep.planActive ? (cardStep.activePlanKey ?? "pay_as_you_go") : cardStep.payAsYouGo?.key;
  const needsCard = Boolean(planKey && !cardStep.hasPaymentMethod);

  const continueSetup = useCallback(
    async (resume: boolean) => {
      if (inFlight.current || flow.busy || !cardStep.ready || !cardStep.available) return;
      inFlight.current = true;
      setWorking(true);
      setError("");
      try {
        // In-progress checkouts still return with the original subscription plan.
        const key = resume && checkoutReturn.current ? returnParams.get("plan") : planKey;
        if (!key) throw new Error("Pay-as-you-go is unavailable. Try again or contact your organization admin.");
        const returnPath = onboardingCardReturnPath(key, flow.reviewedPurchase);
        if (resume) {
          if (await resumeOnboardingPlan(organizationId, key, returnPath, checkoutReturn.current)) return;
        } else if (needsCard) {
          setSession(await createOnboardingCardSession(organizationId));
          return;
        } else if (!cardStep.planActive) {
          if (await activateOnboardingPlan(organizationId, key, { returnPath })) return;
        }
        await cardStep.refetch();
        // Activation can consume this account’s one-time signup credit.
        void refreshAccount().catch(() => undefined);
        await flow.finishSetup();
      } catch (cause) {
        setError(getApiErrorMessage(cause, "SuperPlane could not finish setup. Try again."));
      } finally {
        inFlight.current = false;
        setWorking(false);
      }
    },
    [planKey, needsCard, organizationId, cardStep, flow, returnParams, refreshAccount],
  );

  useEffect(() => {
    if ((!returned && !needsCard) || flow.busy || !cardStep.ready || !cardStep.available || autoStarted.current) return;
    autoStarted.current = true;
    void continueSetup(returned);
  }, [returned, needsCard, flow.busy, cardStep.ready, cardStep.available, continueSetup]);

  const cardSaved = useCallback(() => {
    autoStarted.current = false;
    checkoutReturn.current = false;
    setSession(undefined);
    setWorking(true);
    setReturned(true);
  }, []);

  return {
    session,
    returned,
    error,
    working,
    planKey,
    continueSetup,
    cardSaved,
    backToCardSetup: () => {
      setSession(undefined);
      setReturned(false);
      setError("");
    },
    retryCard: () => {
      setSession(undefined);
      void continueSetup(false);
    },
  };
}

function onboardingCardReturnPath(planKey: string, purchase?: OnboardingCreditPurchase): string {
  const url = new URL(window.location.href);
  if (purchase) {
    setOnboardingCreditPurchase(url.searchParams, purchase);
    url.searchParams.set("step", "credit-card");
  } else if (url.searchParams.get("step") !== "credit-card") {
    url.searchParams.set("step", "card");
  }
  url.searchParams.set("plan", planKey);
  url.searchParams.set("card_setup", "1");
  url.searchParams.delete("subscribed");
  url.searchParams.delete("checkout_id");
  return url.pathname + url.search;
}
