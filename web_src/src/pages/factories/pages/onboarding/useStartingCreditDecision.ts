import { useState } from "react";
import { useLocation } from "react-router";
import { showStartingCredits, type FirstRunScreen } from "./firstRunScreens";
import type { OnboardingCardStep } from "./useOnboardingCardStep";

export function useStartingCreditDecision(factoryId: string, accountId?: string) {
  const { pathname, search } = useLocation();
  const key = `starting-credit-choice:${accountId ?? ""}:${factoryId}`;
  const [acceptedKey, setAcceptedKey] = useState("");
  const accept = () => {
    setAcceptedKey(key);
    try {
      localStorage.setItem(key, "yes");
    } catch {
      /* Keep the choice in memory when storage is unavailable. */
    }
  };
  const params = new URLSearchParams(search);
  const paymentReturn = params.has("card_setup") || params.get("subscribed") === "1";
  const show = (screen: FirstRunScreen, initial: boolean, card: OnboardingCardStep) => {
    if (screen === "card" && paymentReturn && params.get("plan") !== "pay_as_you_go") return false;
    return showStartingCredits(screen, initial || pathname === "/onboarding", card);
  };
  return { accept, show, resumeCard: paymentReturn || acceptedKey === key || alreadyChoseCredits(key) };
}
function alreadyChoseCredits(key: string) {
  try {
    return localStorage.getItem(key) === "yes";
  } catch {
    return false;
  }
}
