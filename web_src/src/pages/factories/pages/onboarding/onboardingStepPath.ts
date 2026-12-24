import type { WizardStepId } from "./onboardingFixtures";

export type OnboardingCreditPurchase = {
  productId: string;
  creditAmountCents: string;
  expectedSubtotalCents: string;
};

export function readOnboardingCreditPurchase(search: string): OnboardingCreditPurchase | undefined {
  const params = new URLSearchParams(search);
  const productId = params.get("credit_product");
  const creditAmountCents = params.get("credit_amount") ?? "";
  const expectedSubtotalCents = params.get("credit_subtotal") ?? "";
  if (!productId || !/^[1-9]\d*$/.test(creditAmountCents) || !/^[1-9]\d*$/.test(expectedSubtotalCents)) return;
  return { productId, creditAmountCents, expectedSubtotalCents };
}

export function setOnboardingCreditPurchase(params: URLSearchParams, purchase?: OnboardingCreditPurchase) {
  params.delete("credit_resume");
  params.delete("credit_product");
  params.delete("credit_amount");
  params.delete("credit_subtotal");
  if (purchase) {
    params.set("credit_product", purchase.productId);
    params.set("credit_amount", purchase.creditAmountCents);
    params.set("credit_subtotal", purchase.expectedSubtotalCents);
  }
}

export function onboardingStepPath(basePath: string, step: WizardStepId): string {
  const [pathname, search = ""] = basePath.split("?");
  const searchParams = new URLSearchParams(search);
  searchParams.set("step", step);

  searchParams.delete("pick");
  searchParams.delete("githubSetup");
  searchParams.delete("githubOrg");
  searchParams.delete("githubIntegrationId");

  return `${pathname}?${searchParams.toString()}`;
}

// The account onboarding endpoint resolves the workspace by attempt. Other
// query fields belong to an earlier payment, integration, or wizard step.
export function onboardingAttemptParams(entryPath: string | null): URLSearchParams {
  const attempt = entryPath ? new URL(entryPath, window.location.origin).searchParams.get("attempt") : null;
  return new URLSearchParams(attempt ? { attempt } : undefined);
}
