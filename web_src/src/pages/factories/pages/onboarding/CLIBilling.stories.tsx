import type { Meta, StoryObj } from "@storybook/react-vite";
import { FirstRunCardForm } from "./first-run/FirstRunCardForm";
import { fn, within } from "storybook/test";
import { repositorySphereFor } from "./first-run/firstRunSphereFor";
import { FirstRunCardScreen } from "./first-run/FirstRunCardScreen";
import { FirstRunCardReturnScreen } from "./first-run/FirstRunCardReturnScreen";

const meta = {
  title: "Factories/Onboarding/CLI Billing",
  parameters: { layout: "fullscreen" },
} satisfies Meta;

export default meta;
type Story = StoryObj<typeof meta>;

const plan = {
  chrome: { stepIndex: 1, stepCount: 2 },
  sphere: repositorySphereFor("acme/payments"),
  payAsYouGo: true,
  memberLimit: 10,
  welcomeCreditCents: 1000,
  onContinue: fn(),
  onRetry: fn(),
};

export const OpeningCardForm: Story = { render: () => <FirstRunCardScreen {...plan} busy /> };
export const SavedCard: Story = { render: () => <FirstRunCardScreen {...plan} cardSaved /> };
export const PlanUnavailable: Story = {
  render: () => <FirstRunCardScreen {...plan} available={false} welcomeCreditCents={0} />,
};
export const CheckoutReturn: Story = {
  render: () => (
    <FirstRunCardReturnScreen chrome={plan.chrome} sphere={plan.sphere} busy onRetry={fn()} onBack={fn()} />
  ),
};
export const CheckoutFailed: Story = {
  render: () => (
    <FirstRunCardReturnScreen
      chrome={plan.chrome}
      sphere={plan.sphere}
      busy={false}
      error="Your subscription is not active yet."
      onRetry={fn()}
      onBack={fn()}
    />
  ),
};

// Keep the payment preview local. It does not accept or send card details.
export const PaymentForm: Story = {
  play: async ({ canvasElement }) => {
    const frame = await within(canvasElement).findByTitle("Secure card setup");
    if (!(frame instanceof HTMLIFrameElement)) throw new Error("Payment frame unavailable");
    frame.srcdoc = `
          <style>
            body { margin: 0; font: 15px system-ui; color: #eeede9; }
            div { margin-top: 8px; padding: 14px; border-radius: 10px; border: 1px solid #cecec4; background: #201f1a; }
          </style>
          Card number<div>•••• •••• •••• 4242</div>
          <script>
            const send = (event) => parent.postMessage({type: "POLAR_PAYMENT_METHOD", ...event}, parent.location.origin);
            send({event:"loaded"});
            send({event:"resize", height:document.body.offsetHeight});
          </script>
        `;
  },
  render: () => (
    <FirstRunCardForm
      chrome={plan.chrome}
      sphere={plan.sphere}
      payAsYouGo
      memberLimit={10}
      welcomeCreditCents={1000}
      session={{ origin: window.location.origin, token: "preview" }}
      onSaved={fn()}
      onRetry={fn()}
    />
  ),
};
