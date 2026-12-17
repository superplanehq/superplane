import { useCallback, useEffect, useState } from "react";
import { allowsStartingCredits, isStartingCreditScreen } from "./firstRunScreens";
import { useBYOKAccess } from "@/hooks/useBYOKAccess";
import { showErrorToast } from "@/lib/toast";
import { useOnboardingCardStep, type OnboardingCardStep } from "./useOnboardingCardStep";
import type { FirstRunScreen, OnboardingPageModel } from "./useFirstRunSetupFlow";

export function useOnboardingModelTransition(
  model: Pick<OnboardingPageModel, "saving" | "finish" | "saveAgent"> &
    Partial<Pick<OnboardingPageModel, "subscription" | "agentCredentialChoice" | "agentLoading">>,
  navigation: { screen: FirstRunScreen; goToScreen: (next: FirstRunScreen) => void },
  organizationId: string,
  initialWorkspace = false,
) {
  const access = useBYOKAccess(organizationId);
  const cursorSelected = model.agentCredentialChoice === "cursor-subscription";
  const cursorOffered = cursorSelected || Boolean(model.subscription?.cursor);
  const cardStep = useOnboardingCardStep(organizationId);
  const [ticketsSaved, setTicketsSaved] = useState(false);
  const [pending, setPending] = useState(false);
  // The BYOK check reads the same organization flags as Grok Build.
  const checkingModelAccess = !cursorOffered && access.isLoading;
  // The step count stays stable after the card step was shown, even once the
  // plan is active and the step is no longer required.
  const [cardStepShown, setCardStepShown] = useState(false);
  const hasStartingCreditStep = initialWorkspace && allowsStartingCredits(cardStep);
  const openCreditsOrFinish = useCallback(async () => {
    if (hasStartingCreditStep) {
      navigation.goToScreen("credits");
      return;
    }
    await model.finish();
  }, [hasStartingCreditStep, model, navigation]);
  const openAgentOrContinue = useCallback(async () => {
    if (!cardStep.ready) return;
    try {
      if (cursorOffered || (await access.verify())) {
        navigation.goToScreen("agent");
        return;
      }
      await openCreditsOrFinish();
    } catch (error) {
      showErrorToast(error instanceof Error ? error.message : "SuperPlane could not verify model access. Try again.");
    }
  }, [access, cursorOffered, navigation, openCreditsOrFinish, cardStep.ready]);
  useEffect(() => {
    if (!ticketsSaved || model.saving || !cardStep.ready || checkingModelAccess) return;
    setTicketsSaved(false);
    if (cardStep.required && !hasStartingCreditStep) {
      navigation.goToScreen("card");
      return;
    }
    if (cardStep.requiresAdmin) {
      navigation.goToScreen("complete");
      return;
    }
    setPending(true);
    void openAgentOrContinue().finally(() => setPending(false));
  }, [
    ticketsSaved,
    checkingModelAccess,
    model.saving,
    cardStep.ready,
    cardStep.required,
    cardStep.requiresAdmin,
    navigation,
    hasStartingCreditStep,
    openAgentOrContinue,
  ]);
  const agentOffered = access.allowed || cursorOffered || checkingModelAccess;
  const screen = screenWithOnboardingAccess(navigation.screen, cardStep, agentOffered, hasStartingCreditStep);
  const checkingCursorOwner = cursorSelected && model.agentLoading === true;
  const completingSetup = screen === "complete" || screen === "card" || isStartingCreditScreen(screen);
  const checkingAccess = waitingForAccess(navigation.screen, ticketsSaved, cardStep, checkingModelAccess);
  useEffect(() => {
    if (screen !== "card" && screen !== "credit-card") return;
    // A legacy card link can show the credit offer after payment setup is complete.
    if (cardStep.ready && (!hasStartingCreditStep || cardStep.required)) setCardStepShown(true);
  }, [screen, cardStep.ready, cardStep.required, hasStartingCreditStep]);
  useEffect(() => {
    if (access.ready && screen !== navigation.screen) navigation.goToScreen(screen);
  }, [access.ready, screen, navigation]);
  return {
    screen,
    pending: pending || (completingSetup && checkingCursorOwner) || checkingAccess,
    skipAgentScreen: !agentOffered,
    hasCardStep: cardStep.required || cardStepShown,
    hasStartingCreditStep,
    cardStep,
    accessError: access.error,
    afterTickets: async () => {
      setTicketsSaved(true);
    },
    afterAgent: async () => {
      if (hasStartingCreditStep && !(await model.saveAgent())) return;
      await openCreditsOrFinish();
    },
    // On initial Pay-as-you-go setup the agent step precedes billing.
    continueAfterModelAccess: async () => {
      if (!cardStep.ready || checkingCursorOwner) return;
      // A checkout redirect can resume before the saved subscription is available.
      // An unresolved owner must never authorize a switch to hosted models.
      if (cursorSelected && !model.subscription?.cursor?.ready) {
        navigation.goToScreen("agent");
        return;
      }
      if (hasStartingCreditStep) return model.finish();
      await openAgentOrContinue();
    },
  };
}

function waitingForAccess(
  screen: FirstRunScreen,
  ticketsSaved: boolean,
  cardStep: OnboardingCardStep,
  checkingModelAccess: boolean,
) {
  if (ticketsSaved && checkingModelAccess) return true;
  if (screen !== "agent" && screen !== "complete") return false;
  return !cardStep.failed && (!cardStep.ready || checkingModelAccess);
}

function screenWithOnboardingAccess(
  screen: FirstRunScreen,
  cardStep: OnboardingCardStep,
  agentOffered: boolean,
  hasStartingCreditStep: boolean,
): FirstRunScreen {
  if (isStartingCreditScreen(screen)) return cardStep.ready && !hasStartingCreditStep ? "host" : screen;
  if (screen === "card") return cardStep.ready && !cardStep.available ? "complete" : screen;
  if (screen !== "agent" && screen !== "complete") return screen;
  return modelSetupScreen(screen, cardStep, agentOffered, hasStartingCreditStep);
}

function modelSetupScreen(
  screen: "agent" | "complete",
  cardStep: OnboardingCardStep,
  agentOffered: boolean,
  hasStartingCreditStep: boolean,
): FirstRunScreen {
  if (cardStep.failed || cardStep.requiresAdmin) return "complete";
  if (cardStep.required && !hasStartingCreditStep) return "card";
  if (screen === "complete") return cardStep.required ? "credits" : "complete";
  if (!agentOffered) return hasStartingCreditStep ? "credits" : "complete";
  return screen;
}
