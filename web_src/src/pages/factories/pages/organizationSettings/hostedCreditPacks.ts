import type { OrganizationsHostedCreditProduct, OrganizationsQuoteHostedCreditCheckoutResponse } from "@/api-client";

import { formatUsdCents } from "../../lib/workOrderUsage";

export function hostedCreditPackCents(pack: OrganizationsHostedCreditProduct): number | null {
  if (!pack.id) return null;
  const cents = Number(pack.amountCents ?? 0);
  if (!Number.isSafeInteger(cents) || cents < 0) return null;
  return cents;
}

export function fixedHostedCreditPackCents(packs: OrganizationsHostedCreditProduct[]): number[] {
  const amounts = new Set<number>();
  for (const pack of packs) {
    const cents = hostedCreditPackCents(pack);
    if (cents !== null && cents > 0) amounts.add(cents);
  }
  return [...amounts].sort((left, right) => left - right);
}

export function hasCustomHostedCreditPack(packs: OrganizationsHostedCreditProduct[]): boolean {
  return packs.some((pack) => hostedCreditPackCents(pack) === 0);
}

export function hasPurchasableHostedCreditPack(packs: OrganizationsHostedCreditProduct[]): boolean {
  return packs.some((pack) => hostedCreditPackCents(pack) !== null);
}

export function hostedCreditPackButtonLabel(cents: number): string {
  return cents % 100 === 0 ? `$${cents / 100}` : formatUsdCents(cents);
}

export function creditQuoteInput(
  packs: OrganizationsHostedCreditProduct[],
  selection: number | "custom" | null,
  dollars: string,
) {
  const custom = selection === "custom";
  const product = packs.find((pack) => {
    const cents = hostedCreditPackCents(pack);
    return cents !== null && (custom ? cents === 0 : cents === selection);
  });
  const creditCents = custom ? parseCreditAmount(dollars) : selection;
  if (!product?.id || creditCents === null || creditCents <= 0) return undefined;
  return { productId: product.id, creditAmountCents: String(creditCents) };
}

export function validQuote(quote: OrganizationsQuoteHostedCreditCheckoutResponse, creditAmountCents: string) {
  const fee = Number(quote.processingFeeCents);
  const fixedFee = Number(quote.fixedFeeCents);
  const percentageFee = Number(quote.percentageFeeCents);
  const percentageBps = Number(quote.percentageFeeBps);
  const subtotal = Number(quote.subtotalCents);
  return (
    quote.creditAmountCents === creditAmountCents &&
    Number.isSafeInteger(fee) &&
    fee >= 0 &&
    Number.isSafeInteger(fixedFee) &&
    fixedFee >= 0 &&
    Number.isSafeInteger(percentageFee) &&
    percentageFee >= 0 &&
    fixedFee + percentageFee === fee &&
    Number.isSafeInteger(percentageBps) &&
    percentageBps >= 0 &&
    percentageBps < 10000 &&
    Number.isSafeInteger(subtotal) &&
    subtotal === Number(creditAmountCents) + fee &&
    quote.currency?.toLowerCase() === "usd"
  );
}

export function parseCreditAmount(value: string): number | null {
  const match = /^(\d+)(?:\.(\d{1,2}))?$/.exec(value.trim());
  if (!match) return null;
  const cents = Number(match[1]) * 100 + Number((match[2] ?? "").padEnd(2, "0"));
  return Number.isSafeInteger(cents) && cents > 0 ? cents : null;
}
