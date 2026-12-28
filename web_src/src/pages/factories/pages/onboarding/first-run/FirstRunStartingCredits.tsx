import { FirstRunPreviewFooter } from "./FirstRunShell";
import type { FirstRunChrome } from "./firstRunTypes";
import { useEffect, useRef, type ReactNode } from "react";
import { ArrowLeft, ArrowRight, ChevronRight, CirclePlus, Gift, type LucideIcon } from "lucide-react";
import mark from "@/assets/superplane-mark.svg";
import wordmark from "@/assets/superplane-wordmark.svg";
import { Button } from "@/components/ui/button";
import { hostedCreditPackButtonLabel as money } from "../../organizationSettings/hostedCreditPacks";

export const creditPrimaryButton = "h-12 w-full rounded-md bg-[#eeede9] text-base text-[#151713] hover:bg-white";
export const creditQuietButton = "h-11 w-full rounded-md text-[#c7c8c0] hover:bg-white/5 hover:text-white";

type CreditBalance = { signup: number; balance: number; added: number; memberLimit?: number; chrome?: FirstRunChrome };
type BillingLayoutProps = {
  headline: string;
  description: string;
  onBack?: () => void;
  chrome?: FirstRunChrome;
  children: ReactNode;
};
export function FirstRunBillingPreview({
  label,
  heading,
  children,
  footer,
}: {
  label: string;
  heading: string;
  children: ReactNode;
  footer: ReactNode;
}) {
  return (
    <aside
      aria-label={label}
      className="relative isolate flex items-center justify-center overflow-hidden bg-[#bfdbbb] px-6 py-10 text-[#203324] sm:py-14 lg:sticky lg:top-0 lg:h-screen lg:self-start lg:px-12"
    >
      <div
        aria-hidden
        className="pointer-events-none absolute inset-0 -z-10 opacity-30 [background-image:radial-gradient(#6e906e_0.8px,transparent_0.8px)] [background-size:12px_12px]"
      />
      <section className="relative w-full max-w-[380px] rounded-xl border border-[#203324]/15 bg-[#f8f9ef] shadow-[0_12px_32px_-18px_#314f36]">
        <div className="px-6 py-6 sm:px-8 sm:py-8">
          <div className="flex items-center justify-between">
            <h2 className="font-mono text-xs tracking-[0.09em] uppercase">{heading}</h2>
            <img src={mark} alt="" className="h-7 w-auto opacity-85" />
          </div>
          {children}
        </div>
        <div className="relative flex items-center justify-between border-t border-dashed border-[#829682]/65 px-6 py-4 text-sm sm:px-8 sm:py-5">
          {footer}
        </div>
      </section>
    </aside>
  );
}

function BalancePreview({ signup, balance, added, memberLimit }: CreditBalance) {
  return (
    <FirstRunBillingPreview
      label="Credit balance preview"
      heading="Starting balance"
      footer={
        <>
          <span>Starting plan</span>
          <div className="text-right">
            <strong className="font-medium">Pay-as-you-go</strong>
            <p className="mt-0.5 text-xs text-[#556956]">{memberLimit != null && `Up to ${memberLimit} members`}</p>
          </div>
        </>
      }
    >
      <p aria-live="polite" aria-atomic="true" className="mt-4 flex items-baseline gap-2 sm:mt-9">
        <span className="text-[54px] leading-none font-medium tracking-[-0.075em] tabular-nums sm:text-[72px]">
          {money(balance + added)}
        </span>
        <span className="font-mono text-xs text-[#556956]">USD</span>
      </p>
      <dl className="mt-5 space-y-2 text-sm sm:mt-8">
        <div className="flex justify-between">
          <dt>Signup credit</dt>
          <dd className="tabular-nums">{money(signup)}</dd>
        </div>
        <div className="flex justify-between">
          <dt>Additional credits</dt>
          <dd className="tabular-nums">{money(added)}</dd>
        </div>
        {balance !== signup && (
          <div className="flex justify-between">
            <dt>Other credit</dt>
            <dd className="tabular-nums">{money(balance - signup)}</dd>
          </div>
        )}
      </dl>
    </FirstRunBillingPreview>
  );
}

export function StartingCreditLayout({
  children,
  signup,
  balance,
  added,
  memberLimit,
  ...layout
}: CreditBalance & BillingLayoutProps) {
  return (
    <FirstRunBillingLayout
      {...layout}
      preview={<BalancePreview signup={signup} balance={balance} added={added} memberLimit={memberLimit} />}
    >
      {children}
    </FirstRunBillingLayout>
  );
}

export function FirstRunBillingLayout({
  headline,
  description,
  onBack,
  children,
  chrome,
  preview,
  icon: Icon = Gift,
}: BillingLayoutProps & { preview: ReactNode; icon?: LucideIcon }) {
  return (
    <div className="grid min-h-screen bg-[#11110e] font-inter text-[#eeede9] lg:grid-cols-[1.05fr_1fr]">
      <div className="flex flex-col px-6 py-6 sm:px-12 sm:py-9 lg:min-h-screen lg:px-[clamp(3rem,5vw,6rem)]">
        <img src={wordmark} alt="SuperPlane" className="h-[23px] w-auto self-start" />
        <div className="flex-1 py-10 sm:py-16 lg:pt-[clamp(3rem,calc((100dvh-32rem)/2),14rem)]">
          <div className="mx-auto w-full max-w-[480px]">
            {!onBack ? (
              <span className="mb-5 inline-flex size-11 items-center justify-center rounded-xl border border-[#bddcba]/25 bg-[#bddcba]/10 text-[#c5ebc3]">
                <Icon className="size-5" aria-hidden />
              </span>
            ) : (
              <Button
                variant="ghost"
                className="mb-4 -ml-2 h-8 rounded-md px-2 text-[#c1c2b8] hover:bg-white/5 hover:text-white"
                onClick={onBack}
                disabled={chrome?.busy}
              >
                <ArrowLeft aria-hidden /> Back
              </Button>
            )}
            <h1 className="text-[clamp(2rem,3.6vw,3.25rem)] leading-[1.07] font-medium tracking-[-0.055em]">
              {headline}
            </h1>
            <p className="mt-4 max-w-[440px] text-base leading-relaxed text-[#babbb2]">{description}</p>

            {children}
          </div>
        </div>
        {chrome && (
          <FirstRunPreviewFooter
            chrome={onBack ? { ...chrome, onBack: undefined } : chrome}
            controlsDisabled={chrome.busy}
          />
        )}
      </div>
      {preview}
    </div>
  );
}

export function FirstRunStartingCredits({
  signup,
  balance,
  memberLimit,
  chrome,
  availableSignup,
  needsCard = true,
  cardContent,
  onContinue,
  onAdd,
}: Omit<CreditBalance, "added"> & {
  availableSignup: number;
  needsCard?: boolean;
  cardContent?: ReactNode;
  onContinue: () => void;
  onAdd?: () => void;
}) {
  const anticipatedGrant = signup > 0 ? 0 : availableSignup;
  const startingBalance = balance + anticipatedGrant;
  const headline =
    anticipatedGrant > 0
      ? `Your first ${money(anticipatedGrant)} is on us.`
      : signup > 0
        ? `You have ${money(signup)} in signup credit`
        : "Your workspace is almost ready.";
  const nextAction = needsCard ? "Connect your card" : "Finish setup";
  const nextStep =
    anticipatedGrant > 0
      ? `${nextAction} and we’ll add ${money(anticipatedGrant)} in credits for your first tasks.`
      : needsCard
        ? "Connect your card to finish setup."
        : "Your card is connected.";
  return (
    <StartingCreditLayout
      chrome={chrome}
      headline={headline}
      description={`You’re all set on Pay-as-you-go. ${nextStep}`}
      signup={signup + anticipatedGrant}
      balance={startingBalance}
      added={0}
      memberLimit={memberLimit}
    >
      <CreditActions cardContent={cardContent}>
        {onAdd && (
          <Button
            variant="ghost"
            className="mt-8 h-auto w-full justify-start gap-3 rounded-lg border border-[#414239] bg-[#1c1d18] p-4 text-left text-[#eeede9] hover:bg-[#262720] hover:text-white"
            onClick={onAdd}
            disabled={chrome?.busy}
          >
            <CirclePlus className="size-5 text-[#bbd7b7]" aria-hidden />
            <span className="flex flex-1 flex-col items-start gap-0.5">
              <span className="text-[15px] font-medium">Add more credits</span>
              <span className="text-[13px] font-normal text-[#b0b2a7]">
                Choose a one-time amount to add to your balance.
              </span>
            </span>
            <ChevronRight aria-hidden className="text-[#b0b2a7]" />
          </Button>
        )}
        <Button
          data-card-continue
          className={creditPrimaryButton + " mt-5"}
          onClick={onContinue}
          disabled={chrome?.busy}
        >
          {needsCard ? "Continue to card setup" : "Continue setup"}
          <ArrowRight aria-hidden />
        </Button>
        <p className="mt-4 text-center text-sm leading-5 text-balance text-[#acada4]">
          You can buy more credits or upgrade your plan later.
        </p>
      </CreditActions>
    </StartingCreditLayout>
  );
}

export function CreditActions({ cardContent, children }: { cardContent?: ReactNode; children: ReactNode }) {
  const container = useRef<HTMLDivElement>(null);
  const cardOpen = Boolean(cardContent);
  const wasOpen = useRef(false);
  useEffect(() => {
    if (cardOpen || wasOpen.current) {
      const selector = cardOpen ? '[role="region"]' : "[data-card-continue]";
      container.current?.querySelector<HTMLElement>(selector)?.focus({ preventScroll: true });
    }
    wasOpen.current = cardOpen;
  }, [cardOpen]);
  return (
    <div ref={container}>
      {cardOpen ? (
        <section
          role="region"
          aria-label="Card setup"
          tabIndex={-1}
          className="mt-6 outline-none motion-safe:animate-in motion-safe:fade-in motion-safe:duration-200"
        >
          {cardContent}
        </section>
      ) : (
        children
      )}
    </div>
  );
}
