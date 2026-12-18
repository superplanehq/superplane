import { useCallback, useEffect, useState } from "react";
import type { FactoriesWorkspaceModelSources } from "@/api-client";
import { allowsStartingCredits, isStartingCreditScreen } from "./firstRunScreens";
import { showErrorToast } from "@/lib/toast";
import { useOnboardingCardStep, type OnboardingCardStep } from "./useOnboardingCardStep";
import type { FirstRunScreen, OnboardingPageModel } from "./useFirstRunSetupFlow";

export function useOnboardingModelTransition(
  model: Pick<OnboardingPageModel, "saving" | "finish" | "saveAgent" | "modelAccess"> &
    Partial<Pick<OnboardingPageModel, "subscription" | "agentCredentialChoice" | "agentLoading">>,
  navigation: { screen: FirstRunScreen; goToScreen: (next: FirstRunScreen) => void },
  organizationId: string,
  initialWorkspace = false,
) {
  const access = model.modelAccess;
  const checkingModelAccess = !access.ready && !access.error;
  const cursorSelected = model.agentCredentialChoice === "cursor-subscription";
  const checkingCursorOwner = cursorSelected && model.agentLoading === true;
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
    pending:
      pending ||
      waitsForSetupDependencies(
        navigation.screen,
        screen,
        cardStep,
        ticketsSaved && checkingModelAccess,
        checkingCursorOwner,
      ),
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

function waitsForSetupDependencies(
  requestedScreen: FirstRunScreen,
  screen: FirstRunScreen,
  cardStep: OnboardingCardStep,
  checkingModelAccess: boolean,
  checkingCursorOwner: boolean,
) {
  if (checkingModelAccess) return true;
  const completingSetup = screen === "complete" || screen === "card" || isStartingCreditScreen(screen);
  if (completingSetup && checkingCursorOwner) return true;
  return (requestedScreen === "agent" || requestedScreen === "complete") && !cardStep.ready && !cardStep.failed;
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
