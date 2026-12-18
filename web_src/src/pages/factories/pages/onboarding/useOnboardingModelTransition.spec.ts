import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "bun:test";
import { useOnboardingModelTransition } from "./useOnboardingModelTransition";
import type { FirstRunScreen } from "./firstRunScreens";
import type { OnboardingCardStep } from "./useOnboardingCardStep";

const verify = vi.fn(async () => ({ showConnectAgent: true }));
const toast = vi.fn();
vi.mock("@/lib/toast", () => ({ showErrorToast: toast }));
const cardStep: OnboardingCardStep = {
  ready: true,
  failed: false,
  available: false,
  required: false,
  requiresAdmin: false,
  subscriptionNeedsRecovery: false,
  planActive: false,
  hasPaymentMethod: false,
  refetch: async () => undefined,
};
vi.mock("./useOnboardingCardStep", () => ({ useOnboardingCardStep: () => ({ ...cardStep }) }));
beforeEach(() => {
  verify.mockReset().mockResolvedValue({ showConnectAgent: true });
  toast.mockClear();
  Object.assign(cardStep, {
    ready: true,
    failed: false,
    available: false,
    required: false,
    planActive: false,
    payAsYouGo: undefined,
    activePlanKey: undefined,
    requiresAdmin: false,
  });
});
function mount(
  saving = false,
  screen: FirstRunScreen = "tickets",
  initialWorkspace = false,
  accessError: Error | null = null,
  accessReady = !accessError,
) {
  const finish = vi.fn(async () => {});
  const saveAgent = vi.fn(async () => true);
  const goToScreen = vi.fn();
  const hook = renderHook(
    ({ saving, modelsReady }) =>
      useOnboardingModelTransition(
        {
          saving,
          finish,
          saveAgent,
          modelAccess: { showConnectAgent: modelsReady, ready: modelsReady, error: accessError, verify },
        },
        { screen, goToScreen },
        "org",
        initialWorkspace,
      ),
    { initialProps: { saving, modelsReady: accessReady } },
  );
  return { ...hook, finish, saveAgent, goToScreen };
}

it.each([true, false])("continues Trial setup after verifying model access: %s", async (allowed) => {
  verify.mockResolvedValue({ showConnectAgent: allowed });
  const { result, finish, goToScreen } = mount();
  await act(async () => result.current.afterTickets());
  await waitFor(() => expect(verify).toHaveBeenCalledTimes(1));
  if (allowed) {
    await waitFor(() => expect(goToScreen).toHaveBeenCalledWith("agent"));
    expect(finish).not.toHaveBeenCalled();
  } else {
    await waitFor(() => expect(finish).toHaveBeenCalledTimes(1));
    expect(goToScreen).not.toHaveBeenCalled();
  }
});

it("waits for saved ticket state before completing setup", async () => {
  verify.mockResolvedValue({ showConnectAgent: false });
  const { result, rerender, finish } = mount(true);
  await act(async () => result.current.afterTickets());
  expect(finish).not.toHaveBeenCalled();
  rerender({ saving: false, modelsReady: true });
  await waitFor(() => expect(finish).toHaveBeenCalledTimes(1));
});

it("keeps setup open when model access cannot be verified", async () => {
  verify.mockRejectedValue(new Error("Could not verify permissions"));
  const { result, finish, goToScreen } = mount();
  await act(async () => result.current.afterTickets());
  await waitFor(() => expect(toast).toHaveBeenCalled());
  expect(finish).not.toHaveBeenCalled();
  expect(goToScreen).not.toHaveBeenCalled();
});

it("opens the required card step for a subsequent workspace", async () => {
  Object.assign(cardStep, {
    available: true,
    required: true,
    payAsYouGo: { key: "pay_as_you_go", name: "Pay-as-you-go" },
  });
  const { result, finish, goToScreen } = mount();
  expect(result.current.hasCardStep).toBe(true);
  await act(async () => result.current.afterTickets());
  await waitFor(() => expect(goToScreen).toHaveBeenCalledWith("card"));
  expect(verify).not.toHaveBeenCalled();
  expect(finish).not.toHaveBeenCalled();
});

it.each([true, false])(
  "opens starting credits after optional agent setup on initial Pay-as-you-go: %s",
  async (needsCard) => {
    Object.assign(cardStep, {
      available: true,
      required: needsCard,
      planActive: !needsCard,
      activePlanKey: needsCard ? undefined : "pay_as_you_go",
      payAsYouGo: { key: "pay_as_you_go" },
    });
    const { result, goToScreen, finish, saveAgent } = mount(false, "tickets", true);
    await act(async () => result.current.afterTickets());
    await waitFor(() => expect(goToScreen).toHaveBeenCalledWith("agent"));
    saveAgent.mockResolvedValueOnce(false);
    await act(async () => result.current.afterAgent());
    expect(goToScreen).toHaveBeenLastCalledWith("agent");
    await act(async () => result.current.afterAgent());
    expect(goToScreen).toHaveBeenLastCalledWith("credits");
    await act(async () => result.current.continueAfterModelAccess());
    expect(finish).toHaveBeenCalledTimes(1);
  },
);

it("opens starting credits directly after intake when the first workspace uses hosted models", async () => {
  Object.assign(cardStep, { available: true, required: true, payAsYouGo: { key: "pay_as_you_go" } });
  verify.mockResolvedValue({ showConnectAgent: false });
  const { result, goToScreen, finish, saveAgent } = mount(false, "tickets", true);
  await act(async () => result.current.afterTickets());
  await waitFor(() => expect(goToScreen).toHaveBeenCalledWith("credits"));
  expect(saveAgent).not.toHaveBeenCalled();
  expect(finish).not.toHaveBeenCalled();
});

function cursorSubscription(ready: boolean) {
  return {
    codex: undefined,
    claude: undefined,
    cursor: {
      factoryId: "factory",
      ownerId: "owner",
      setOwnerId: vi.fn(),
      ready,
      automations: undefined,
    },
  };
}

it("waits to check model access before it opens the agent step", async () => {
  const { result, rerender, finish, goToScreen } = mount(false, "tickets", false, null, false);
  await act(async () => result.current.afterTickets());
  expect(result.current.pending).toBe(true);
  expect(verify).not.toHaveBeenCalled();
  rerender({ saving: false, modelsReady: true });
  await waitFor(() => expect(goToScreen).toHaveBeenCalledWith("agent"));
  expect(finish).not.toHaveBeenCalled();
});

it.each([false, true])("waits for the saved Grok Build owner after checkout, eligible %s", async (eligible) => {
  Object.assign(cardStep, {
    available: true,
    planActive: true,
    activePlanKey: "pay_as_you_go",
    hasPaymentMethod: true,
  });
  const finish = vi.fn(async () => {});
  const goToScreen = vi.fn();
  const { result, rerender } = renderHook(
    ({ loading }) => {
      const model = {
        saving: false,
        finish,
        saveAgent: async () => true,
        modelAccess: { showConnectAgent: true, ready: true, error: null, verify },
        agentCredentialChoice: "cursor-subscription" as const,
        agentLoading: loading,
        subscription: cursorSubscription(!loading && eligible),
      };
      return useOnboardingModelTransition(model, { screen: "complete", goToScreen }, "org", true);
    },
    { initialProps: { loading: true } },
  );
  expect(result.current.pending).toBe(true);
  rerender({ loading: false });
  expect(result.current.pending).toBe(false);
  await act(async () => result.current.continueAfterModelAccess());
  if (eligible) {
    expect(finish).toHaveBeenCalledTimes(1);
    return;
  }
  expect(finish).not.toHaveBeenCalled();
  expect(goToScreen).toHaveBeenCalledWith("agent");
});

it("skips the card step for an organization that already has a paid plan", async () => {
  Object.assign(cardStep, { available: true, required: false, planActive: true });
  const { result, goToScreen } = mount();
  expect(result.current.hasCardStep).toBe(false);
  await act(async () => result.current.afterTickets());
  await waitFor(() => expect(goToScreen).toHaveBeenCalledWith("agent"));
});

it("sends a restored card URL to the complete screen when the step is not available", async () => {
  const { result, goToScreen } = mount(false, "card");
  expect(result.current.screen).toBe("complete");
  await waitFor(() => expect(goToScreen).toHaveBeenCalledWith("complete"));
});

it.each(["agent", "complete"] as const)("resumes unpaid setup at payment setup instead of %s", async (screen) => {
  Object.assign(cardStep, { available: true, required: true });
  const { result, goToScreen, finish } = mount(false, screen);
  expect(result.current.screen).toBe("card");
  await waitFor(() => expect(goToScreen).toHaveBeenCalledWith("card"));
  expect(finish).not.toHaveBeenCalled();
});

it("shows the billing retry without leaving a restored agent step", () => {
  Object.assign(cardStep, { ready: false, failed: true });
  const { result, goToScreen, rerender, finish } = mount(false, "agent", true, null, false);
  expect(result.current.pending).toBe(false);
  expect(result.current.screen).toBe("complete");
  expect(goToScreen).not.toHaveBeenCalled();

  Object.assign(cardStep, {
    ready: true,
    failed: false,
    available: true,
    required: true,
    payAsYouGo: { key: "pay_as_you_go" },
  });
  rerender({ saving: false, modelsReady: true });
  expect(result.current.hasStartingCreditStep).toBe(true);
  expect(result.current.screen).toBe("agent");
  expect(goToScreen).not.toHaveBeenCalled();
  expect(finish).not.toHaveBeenCalled();
});

it.each([
  [{ required: true }, "card"],
  [{ requiresAdmin: true }, "complete"],
] as const)("honors billing state %j even when model access fails on the agent route", async (billing, screen) => {
  Object.assign(cardStep, { available: true }, billing);
  const { result, goToScreen } = mount(false, "agent", false, new Error("Model lookup failed"));
  expect(result.current.screen).toBe(screen);
  await waitFor(() => expect(goToScreen).toHaveBeenCalledWith(screen));
});

it("keeps waiting while the billing lookup runs", () => {
  Object.assign(cardStep, { ready: false, failed: false });
  const { result } = mount(false, "complete");
  expect(result.current.pending).toBe(true);
});

it.each(["credits", "credit-card", "credit-packs"] as const)(
  "restores %s only for organizations starting on Pay-as-you-go",
  async (screen) => {
    Object.assign(cardStep, { available: true, planActive: true, activePlanKey: "team" });
    const { result, rerender } = mount(false, screen, true);
    expect(result.current.screen).toBe("host");
    Object.assign(cardStep, { available: false, planActive: false });
    rerender({ saving: false, modelsReady: true });
    expect(result.current.screen).toBe("host");
    Object.assign(cardStep, { available: true, planActive: true, activePlanKey: "pay_as_you_go" });
    rerender({ saving: false, modelsReady: true });
    expect(result.current.screen).toBe(screen);
  },
);
