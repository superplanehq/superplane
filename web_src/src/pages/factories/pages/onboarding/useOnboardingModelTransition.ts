import { useCallback, useEffect, useState } from "react";
import type { FactoriesWorkspaceModelSources } from "@/api-client";
import { allowsStartingCredits, isStartingCreditScreen } from "./firstRunScreens";
import { showErrorToast } from "@/lib/toast";
import { useOnboardingCardStep, type OnboardingCardStep } from "./useOnboardingCardStep";
import type { FirstRunScreen, OnboardingPageModel } from "./useFirstRunSetupFlow";

export function useOnboardingModelTransition(
  model: Pick<OnboardingPageModel, "saving" | "finish" | "saveAgent" | "modelAccess">,
  navigation: { screen: FirstRunScreen; goToScreen: (next: FirstRunScreen) => void },
  organizationId: string,
  initialWorkspace = false,
) {
  const access = model.modelAccess;
  const cardStep = useOnboardingCardStep(organizationId);
  const [ticketsSaved, setTicketsSaved] = useState(false);
  const [pending, setPending] = useState(false);
  const [agentBillingFailed, setAgentBillingFailed] = useState(false);
  // The step count stays stable after the card step was shown, even once the
  // plan is active and the step is no longer required.
  const [cardStepShown, setCardStepShown] = useState(false);
  const hasStartingCreditStep = initialWorkspace && allowsStartingCredits(cardStep);
  const openCreditsOrFinish = useCallback(
    async (verifiedSources?: FactoriesWorkspaceModelSources) => {
      if (hasStartingCreditStep) {
        navigation.goToScreen("credits");
        return;
      }
      await model.finish(undefined, verifiedSources);
    },
    [hasStartingCreditStep, model, navigation],
  );
  const openAgentOrContinue = useCallback(async () => {
    if (!cardStep.ready) return;
    try {
      const sources = await access.verify();
      if (sources.showConnectAgent) {
        navigation.goToScreen("agent");
        return;
      }
      await openCreditsOrFinish(sources);
    } catch (error) {
      showErrorToast(error instanceof Error ? error.message : "SuperPlane could not verify model access. Try again.");
    }
  }, [access, navigation, openCreditsOrFinish, cardStep.ready]);
  useEffect(() => {
    if (!ticketsSaved || model.saving || !cardStep.ready) return;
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
    model.saving,
    cardStep.ready,
    cardStep.required,
    cardStep.requiresAdmin,
    navigation,
    hasStartingCreditStep,
    openAgentOrContinue,
  ]);
  const agentOffered = access.showConnectAgent;
  const waitingForAgentBilling = navigation.screen === "agent" && !cardStep.ready;
  // A retry with no cached data resets the query error before billing answers.
  const recoveringAgentBilling = waitingForAgentBilling && (cardStep.failed || agentBillingFailed);
  if (recoveringAgentBilling !== agentBillingFailed) setAgentBillingFailed(recoveringAgentBilling);
  const screen = recoveringAgentBilling
    ? "complete"
    : screenWithOnboardingAccess(navigation.screen, cardStep, access, hasStartingCreditStep);
  useEffect(() => {
    if (screen !== "card" && screen !== "credit-card") return;
    // A legacy card link can show the credit offer after payment setup is complete.
    if (cardStep.ready && (!hasStartingCreditStep || cardStep.required)) setCardStepShown(true);
  }, [screen, cardStep.ready, cardStep.required, hasStartingCreditStep]);
  useEffect(() => {
    if (!waitingForAgentBilling && screen !== navigation.screen) navigation.goToScreen(screen);
  }, [waitingForAgentBilling, screen, navigation]);
  return {
    screen,
    pending: pending || (["agent", "complete"].includes(navigation.screen) && !cardStep.ready && !cardStep.failed),
    skipAgentScreen: !agentOffered,
    hasCardStep: cardStep.required || cardStepShown,
    hasStartingCreditStep,
    cardStep,
    recoveringAgentBilling,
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
      if (!cardStep.ready) return;
      if (hasStartingCreditStep) return model.finish();
      await openAgentOrContinue();
    },
  };
}

function screenWithOnboardingAccess(
  screen: FirstRunScreen,
  cardStep: OnboardingCardStep,
  access: OnboardingPageModel["modelAccess"],
  hasStartingCreditStep: boolean,
): FirstRunScreen {
  if (isStartingCreditScreen(screen)) return cardStep.ready && !hasStartingCreditStep ? "host" : screen;
  if (screen === "card") return cardStep.ready && !cardStep.available ? "complete" : screen;
  if (screen !== "agent" && screen !== "complete") return screen;
  return modelSetupScreen(screen, cardStep, access, hasStartingCreditStep);
}

function modelSetupScreen(
  screen: "agent" | "complete",
  cardStep: OnboardingCardStep,
  access: OnboardingPageModel["modelAccess"],
  hasStartingCreditStep: boolean,
): FirstRunScreen {
  if (cardStep.failed || cardStep.requiresAdmin) return "complete";
  if (cardStep.required && !hasStartingCreditStep) return "card";
  if (screen === "complete") return cardStep.required ? "credits" : "complete";
  if (cardStep.ready && access.ready && !access.showConnectAgent) return hasStartingCreditStep ? "credits" : "complete";
  return screen;
}
