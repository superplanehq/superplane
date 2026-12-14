import type { FirstRunChrome } from "./firstRunTypes";
import { useState, type ReactNode } from "react";
import { ArrowRight, Check } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { useHostedCreditCheckoutQuote, useHostedCreditProducts } from "@/hooks/useLLMModelAllowlists";
import type { OrganizationsQuoteHostedCreditCheckoutResponse } from "@/api-client";
import type { OnboardingCreditPurchase } from "../onboardingStepPath";
import { getApiErrorMessage } from "@/lib/errors";
import { cn } from "@/lib/utils";
import { formatUsdCents } from "../../../lib/workOrderUsage";
import {
  creditQuoteInput,
  fixedHostedCreditPackCents,
  hasCustomHostedCreditPack,
  hostedCreditPackButtonLabel as money,
  validQuote,
} from "../../organizationSettings/hostedCreditPacks";
import { CreditActions, StartingCreditLayout, creditPrimaryButton, creditQuietButton } from "./FirstRunStartingCredits";

type PurchaseProps = {
  chrome?: FirstRunChrome;
  organizationId: string;
  signup: number;
  balance: number;
  memberLimit?: number;
  needsCard?: boolean;
  initialReview?: QuoteInput;
  checkoutError?: string;
  cardContent?: ReactNode;
  onBack: () => void;
  onContinue: () => void;
  onCheckout: (purchase: OnboardingCreditPurchase) => Promise<void>;
};
type CreditChoice = number | "custom";
type QuoteInput = NonNullable<ReturnType<typeof creditQuoteInput>>;

function selectedCreditAmount(options: CreditChoice[], choice: CreditChoice | null) {
  if (choice !== null && options.includes(choice)) return choice;
  if (options.includes(2500)) return 2500;
  return options[0] ?? null;
}

export function FirstRunCreditPurchase({
  organizationId,
  onBack,
  onContinue,
  onCheckout,
  initialReview,
  needsCard,
  checkoutError,
  cardContent,
  ...balance
}: PurchaseProps) {
  const products = useHostedCreditProducts(organizationId, true);
  const packs = products.data?.products ?? [];
  const options: CreditChoice[] = fixedHostedCreditPackCents(packs);
  if (hasCustomHostedCreditPack(packs)) options.push("custom");
  const [choice, setChoice] = useState<CreditChoice | null>(null);
  const [dollars, setDollars] = useState("");
  const [reviewed, setReviewed] = useState<QuoteInput | undefined>(
    () =>
      initialReview && {
        productId: initialReview.productId,
        creditAmountCents: initialReview.creditAmountCents,
      },
  );
  const selected = selectedCreditAmount(options, choice);
  const input = creditQuoteInput(packs, selected, dollars);
  if (reviewed)
    return (
      <PurchaseReview
        {...balance}
        organizationId={organizationId}
        input={reviewed}
        needsCard={needsCard}
        checkoutError={checkoutError}
        cardContent={cardContent}
        onBack={cardContent && balance.chrome?.onBack ? balance.chrome.onBack : () => setReviewed(undefined)}
        onContinue={onContinue}
        onCheckout={onCheckout}
        refreshProducts={products.refetch}
      />
    );
  return (
    <StartingCreditLayout
      {...balance}
      added={Number(input?.creditAmountCents ?? 0)}
      headline="Add more credits"
      description="Choose a one-time amount to add to your credit balance."
      onBack={onBack}
    >
      <AmountPicker
        options={options}
        selected={selected}
        onChoose={setChoice}
        customDollars={dollars}
        onCustomChange={setDollars}
        invalidAmount={Boolean(dollars && !input)}
        loading={products.isLoading}
        empty={products.isSuccess && !options.length}
      />
      {products.isError && (
        <RetryMessage error="Could not load credit amounts. Try again." onRetry={() => void products.refetch()} />
      )}
      <CheckoutButtons
        onNext={() => setReviewed(input)}
        onContinue={onContinue}
        disabled={!input || products.isError}
        label="Review purchase"
      />
    </StartingCreditLayout>
  );
}
function AmountPicker({
  options,
  selected,
  onChoose,
  customDollars,
  onCustomChange,
  invalidAmount,
  loading,
  empty,
}: {
  options: CreditChoice[];
  selected: CreditChoice | null;
  onChoose: (amount: CreditChoice) => void;
  customDollars: string;
  onCustomChange: (amount: string) => void;
  invalidAmount: boolean;
  loading: boolean;
  empty: boolean;
}) {
  return (
    <fieldset className="mt-7">
      <legend className="mb-2 text-sm font-medium">Additional credits</legend>
      {loading && <p role="status">Loading credit amounts…</p>}
      {empty && (
        <p role="status">Credit purchases are currently unavailable. You can continue setting up your workspace.</p>
      )}
      <div className="flex flex-wrap gap-2">
        {options.map((amount) => (
          <Button
            key={amount}
            type="button"
            variant="outline"
            aria-pressed={selected === amount}
            onClick={() => onChoose(amount)}
            className={cn(
              "h-12 min-w-20 flex-1 rounded-md border-[#414239] bg-[#1c1d18] text-[#eeede9] hover:bg-[#262720] hover:text-white",
              selected === amount && "border-[#c5ebc3] bg-[#253427] text-[#d3efce]",
            )}
          >
            {amount === "custom" ? "Custom" : money(amount)}
            {selected === amount && <Check aria-hidden />}
          </Button>
        ))}
      </div>
      {selected === "custom" && (
        <div className="mt-4 space-y-2">
          <Label htmlFor="starting-credit-amount">Credit amount (USD)</Label>
          <Input
            id="starting-credit-amount"
            inputMode="decimal"
            placeholder="0.00"
            value={customDollars}
            onChange={(event) => onCustomChange(event.target.value)}
          />
          {invalidAmount && <p role="alert">Enter a positive amount with up to two decimal places.</p>}
        </div>
      )}
    </fieldset>
  );
}

function PurchaseReview({
  organizationId,
  input,
  refreshProducts,
  onBack,
  onContinue,
  onCheckout,
  needsCard,
  checkoutError: previousError,
  cardContent,
  ...balance
}: PurchaseProps & { input: QuoteInput; refreshProducts: () => Promise<unknown> }) {
  const quote = useHostedCreditCheckoutQuote(organizationId, input);
  const [opening, setOpening] = useState(false);
  const [checkoutError, setCheckoutError] = useState(previousError);
  const reviewed = quote.data && validQuote(quote.data, input.creditAmountCents) ? quote.data : undefined;
  const subtotal = reviewed?.subtotalCents;
  const unavailable = !subtotal || quote.isFetching || opening || quote.isError;
  const error =
    quote.isError || (quote.isSuccess && !reviewed)
      ? "Could not verify the current subtotal. Try again."
      : checkoutError;
  const retry = () => Promise.all([refreshProducts(), quote.refetch()]);
  const buy = async () => {
    if (unavailable) return;
    setOpening(true);
    setCheckoutError("");
    try {
      await onCheckout({ ...input, expectedSubtotalCents: subtotal });
    } catch (err) {
      setCheckoutError(getApiErrorMessage(err, "Could not open checkout. Review the subtotal and try again."));
      await retry();
    } finally {
      setOpening(false);
    }
  };
  return (
    <StartingCreditLayout
      {...balance}
      added={Number(input.creditAmountCents)}
      onBack={opening ? undefined : onBack}
      headline="Review your purchase"
      description={
        needsCard
          ? "Next, connect your card. You will confirm this one-time purchase and any tax at checkout."
          : "This is a one-time credit purchase. Polar calculates any tax at checkout."
      }
    >
      <QuoteSummary pending={quote.isFetching} quote={reviewed} />
      {error && <RetryMessage error={error} onRetry={() => void retry()} />}
      <CreditActions cardContent={cardContent}>
        <CheckoutButtons
          label={needsCard ? "Continue to card setup" : opening ? "Opening checkout…" : "Continue to checkout"}
          disabled={unavailable}
          opening={opening}
          onNext={() => void buy()}
          onContinue={onContinue}
        />
      </CreditActions>
    </StartingCreditLayout>
  );
}
function QuoteSummary({
  quote,
  pending,
}: {
  quote?: OrganizationsQuoteHostedCreditCheckoutResponse;
  pending: boolean;
}) {
  if (pending)
    return (
      <p role="status" className="mt-5">
        Calculating subtotal…
      </p>
    );
  if (!quote) return null;
  return (
    <dl className="mt-7 space-y-3 rounded-lg border border-[#414239] bg-[#1c1d18] p-4 text-sm">
      <div className="flex justify-between">
        <dt>Additional credits</dt>
        <dd>{money(Number(quote.creditAmountCents))}</dd>
      </div>
      <div className="flex justify-between">
        <dt>Processing fee</dt>
        <dd>{formatUsdCents(Number(quote.processingFeeCents))}</dd>
      </div>
      <div className="flex justify-between border-t border-[#414239] pt-3 font-medium">
        <dt>Subtotal before tax</dt>
        <dd>{formatUsdCents(Number(quote.subtotalCents))}</dd>
      </div>
    </dl>
  );
}
function RetryMessage({ error, onRetry }: { error: string; onRetry: () => void }) {
  return (
    <div className="mt-4">
      <p role="alert">{error}</p>
      <Button variant="ghost" onClick={onRetry}>
        Try again
      </Button>
    </div>
  );
}
function CheckoutButtons({
  label,
  disabled,
  opening = false,
  onNext,
  onContinue,
}: {
  label: string;
  disabled: boolean;
  opening?: boolean;
  onNext: () => void;
  onContinue: () => void;
}) {
  return (
    <div className="mt-5 space-y-1">
      <Button data-card-continue className={creditPrimaryButton} disabled={disabled} onClick={onNext}>
        {label}
        <ArrowRight aria-hidden />
      </Button>
      <Button disabled={opening} variant="ghost" className={creditQuietButton} onClick={onContinue}>
        Continue without buying credits
      </Button>
    </div>
  );
}
