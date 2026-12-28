import type { Meta, StoryObj } from "@storybook/react-vite";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { delay, http, HttpResponse } from "msw";
import { useState, type ReactNode } from "react";
import { FirstRunCreditPurchase } from "./FirstRunCreditPurchase";
import { FirstRunCardScreen } from "./FirstRunCardScreen";
import { firstRunStoryChrome } from "./firstRunMocks";
import { FIRST_RUN_STEP_COUNT } from "./FirstRunShell";

const organizationId = "credit-purchase-preview";
const productsUrl = `*/api/v1/organizations/${organizationId}/hosted-credit-products`;
const quoteUrl = `*/api/v1/organizations/${organizationId}/hosted-credit-checkout-quote`;
const products = [
  ...[1000, 2500, 5000].map((amount) => ({ id: `pack-${amount}`, amountCents: String(amount) })),
  { id: "pack-custom", amountCents: "0" },
];

function PurchaseQueries({ children }: { children: ReactNode }) {
  // Keep successful quotes and failed requests from leaking between stories.
  const [client] = useState(() => new QueryClient({ defaultOptions: { queries: { retry: false } } }));
  return <QueryClientProvider client={client}>{children}</QueryClientProvider>;
}

const meta = {
  title: "Factories/Onboarding/Credit purchase",
  component: FirstRunCreditPurchase,
  decorators: [
    (Story, { id }) => (
      <PurchaseQueries key={id}>
        <Story />
      </PurchaseQueries>
    ),
  ],
  parameters: {
    layout: "fullscreen",
    msw: {
      handlers: {
        products: http.get(productsUrl, () => HttpResponse.json({ billingEnabled: true, products })),
        quote: http.get(quoteUrl, ({ request }) => {
          const amount = Number(new URL(request.url).searchParams.get("creditAmountCents"));
          const fixedFee = 55;
          const percentageFee = Math.round(amount * 0.052);
          return HttpResponse.json({
            creditAmountCents: String(amount),
            processingFeeCents: String(fixedFee + percentageFee),
            subtotalCents: String(amount + fixedFee + percentageFee),
            currency: "usd",
            fixedFeeCents: String(fixedFee),
            percentageFeeBps: 520,
            percentageFeeCents: String(percentageFee),
          });
        }),
      },
    },
  },
  args: {
    organizationId,
    signup: 1000,
    balance: 1000,
    memberLimit: 10,
    chrome: firstRunStoryChrome(FIRST_RUN_STEP_COUNT - 2),
    onBack: () => console.log("Back to starting credits"),
    onContinue: () => console.log("Continue without buying credits"),
    onCheckout: async (purchase) => console.log("Continue to checkout", purchase),
  },
} satisfies Meta<typeof FirstRunCreditPurchase>;

export default meta;
type Story = StoryObj<typeof meta>;

const initialReview = { productId: "pack-2500", creditAmountCents: "2500" };

export const ChooseCredits: Story = {};
export const LoadingCreditAmounts: Story = {
  parameters: { msw: { handlers: { products: http.get(productsUrl, () => delay("infinite")) } } },
};
export const NoCreditAmounts: Story = {
  parameters: {
    msw: {
      handlers: { products: http.get(productsUrl, () => HttpResponse.json({ billingEnabled: true, products: [] })) },
    },
  },
};
export const CreditAmountsError: Story = {
  parameters: { msw: { handlers: { products: http.get(productsUrl, () => HttpResponse.error()) } } },
};
export const ReviewPurchase: Story = { args: { initialReview } };
export const CalculatingSubtotal: Story = {
  args: { initialReview },
  parameters: { msw: { handlers: { quote: http.get(quoteUrl, () => delay("infinite")) } } },
};
export const SubtotalError: Story = {
  args: { initialReview },
  parameters: { msw: { handlers: { quote: http.get(quoteUrl, () => HttpResponse.error()) } } },
};
export const CardRequiredForPurchase: Story = {
  args: { initialReview, needsCard: true },
  render: function CardRequiredForPurchase(args) {
    const [cardOpen, setCardOpen] = useState(false);
    const [cardSaved, setCardSaved] = useState(false);
    return (
      <FirstRunCreditPurchase
        {...args}
        needsCard={!cardSaved}
        chrome={{
          ...args.chrome,
          onBack: () => {
            console.log("Back to purchase review");
            setCardOpen(false);
          },
        }}
        cardContent={
          cardOpen && (
            <FirstRunCardScreen
              inline
              payAsYouGo
              onContinue={() => {
                console.log("Connect test card");
                setCardSaved(true);
                setCardOpen(false);
              }}
            />
          )
        }
        onCheckout={async (purchase) => {
          if (cardSaved) return args.onCheckout(purchase);
          console.log("Continue to card setup", purchase);
          setCardOpen(true);
        }}
      />
    );
  },
};
export const CheckoutError: Story = {
  args: { initialReview, checkoutError: "Could not open checkout. Review the subtotal and try again." },
};
