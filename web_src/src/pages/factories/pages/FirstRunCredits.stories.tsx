import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, userEvent, within } from "storybook/test";
import { http, HttpResponse } from "msw";
import { useState } from "react";
import { LockKeyhole } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { FirstRunStartingCredits, creditPrimaryButton } from "./onboarding/first-run/FirstRunStartingCredits";
import { FirstRunCreditPurchase } from "./onboarding/first-run/FirstRunCreditPurchase";
import { FirstRunCardScreen } from "./onboarding/first-run/FirstRunCardScreen";
import { FirstRunCardReturnScreen } from "./onboarding/first-run/FirstRunCardReturnScreen";
import { FirstRunBoardExit } from "./onboarding/first-run/FirstRunBoardExit";
import { FIRST_RUN_STEP_COUNT } from "./onboarding/first-run/FirstRunShell";
import { firstRunStoryChrome } from "./onboarding/first-run/firstRunMocks";

const organizationId = "starting-credit-preview";
const amounts = [1000, 2500, 5000];
const fees = [106, 185, 316];
const catalog = http.get("*/api/v1/organizations/:id/hosted-credit-products", () =>
  HttpResponse.json({
    billingEnabled: true,
    products: amounts.map((amount) => ({ id: `pack-${amount}`, amountCents: String(amount) })),
  }),
);
const quote = http.get("*/api/v1/organizations/:id/hosted-credit-checkout-quote", ({ request }) => {
  const amount = Number(new URL(request.url).searchParams.get("creditAmountCents"));
  const index = amounts.indexOf(amount);
  if (index < 0) return new HttpResponse(null, { status: 400 });
  const fee = fees[index];
  return HttpResponse.json({
    creditAmountCents: String(amount),
    processingFeeCents: String(fee),
    subtotalCents: String(amount + fee),
    currency: "usd",
    fixedFeeCents: "0",
    percentageFeeBps: 500,
    percentageFeeCents: String(fee),
  });
});

function SampleCardForm({ onConnect }: { onConnect: () => void }) {
  const fieldStyle =
    "mt-1.5 h-11 rounded-md border-[#45463e] bg-[#1d1e19] font-mono text-[15px] text-[#eeede9] dark:border-[#45463e] dark:bg-[#1d1e19]";
  return (
    <form
      aria-label="Card details"
      className="space-y-4"
      onSubmit={(event) => {
        event.preventDefault();
        onConnect();
      }}
    >
      <div className="flex items-center gap-2 text-sm font-medium">
        <LockKeyhole className="size-4 text-[#b5b8ab]" aria-hidden />
        Card details
      </div>
      <div className="grid grid-cols-2 gap-3 text-sm text-[#c9cbc1]">
        <label className="col-span-2" htmlFor="preview-card-number">
          Card number
          <Input
            id="preview-card-number"
            className={fieldStyle}
            value="4242 4242 4242 4242"
            readOnly
            autoComplete="off"
          />
        </label>
        <label htmlFor="preview-card-expiration">
          Expiration date
          <Input id="preview-card-expiration" className={fieldStyle} value="12 / 30" readOnly autoComplete="off" />
        </label>
        <label htmlFor="preview-card-security-code">
          Security code
          <Input id="preview-card-security-code" className={fieldStyle} value="•••" readOnly autoComplete="off" />
        </label>
      </div>
      <Button type="submit" className={creditPrimaryButton}>
        Connect test card
      </Button>
    </form>
  );
}

export function CreditsPreview({
  initial = "credits",
  eligible = 1000,
  initialCardState = "form",
  error,
}: {
  initial?: "credits" | "purchase" | "card";
  eligible?: number;
  initialCardState?: "form" | "saved" | "finishing";
  error?: string;
}) {
  const [step, setStep] = useState<"credits" | "purchase" | "workspace">(
    initial === "purchase" ? "purchase" : "credits",
  );
  const [cardOpen, setCardOpen] = useState(initial === "card");
  const [cardError, setCardError] = useState(error);
  const [cardState, setCardState] = useState(initialCardState);
  const chrome = {
    ...firstRunStoryChrome(FIRST_RUN_STEP_COUNT - (cardOpen ? 1 : 2)),
    onBack: cardOpen ? () => setCardOpen(false) : undefined,
  };
  if (step === "workspace") return <FirstRunBoardExit />;
  const finish = () => setStep("workspace");
  const cardContent =
    cardError || cardState === "finishing" ? (
      <FirstRunCardReturnScreen
        inline
        chrome={chrome}
        busy={!cardError}
        error={cardError}
        onRetry={() => setCardError(undefined)}
        onBack={() => setCardError(undefined)}
      />
    ) : cardState === "saved" ? (
      <FirstRunCardScreen inline payAsYouGo cardSaved onContinue={finish} />
    ) : (
      <SampleCardForm onConnect={() => (step === "purchase" ? setCardState("saved") : finish())} />
    );
  if (step === "purchase") {
    return (
      <FirstRunCreditPurchase
        organizationId={organizationId}
        signup={eligible}
        balance={eligible}
        memberLimit={10}
        chrome={chrome}
        cardContent={cardOpen ? cardContent : undefined}
        needsCard
        onBack={() => {
          setStep("credits");
          setCardOpen(false);
        }}
        onContinue={() => {
          setStep("credits");
          setCardOpen(true);
        }}
        onCheckout={async () => setCardOpen(true)}
      />
    );
  }
  return (
    <FirstRunStartingCredits
      availableSignup={eligible}
      signup={0}
      balance={0}
      memberLimit={10}
      chrome={chrome}
      cardContent={cardOpen ? cardContent : undefined}
      onAdd={() => setStep("purchase")}
      onContinue={() => setCardOpen(true)}
    />
  );
}
const meta = {
  title: "Factories/Onboarding/Starting credits",
  excludeStories: ["CreditsPreview"],
  parameters: { layout: "fullscreen", msw: { handlers: [catalog, quote] } },
} satisfies Meta;
export default meta;
type Story = StoryObj<typeof meta>;
export const Welcome: Story = { name: "Starting credits", render: () => <CreditsPreview /> };
export const InlineCard: Story = { name: "Inline card setup", render: () => <CreditsPreview initial="card" /> };
export const PreviouslyClaimed: Story = { render: () => <CreditsPreview eligible={0} /> };
export const AddCredits: Story = { render: () => <CreditsPreview initial="purchase" /> };
export const ReviewPurchase: Story = {
  render: () => <CreditsPreview initial="purchase" />,
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await canvas.findByRole("button", { name: "$25" });
    await userEvent.click(canvas.getByRole("button", { name: "Review purchase" }));
    await expect(await canvas.findByText("$26.85")).toBeVisible();
  },
};
