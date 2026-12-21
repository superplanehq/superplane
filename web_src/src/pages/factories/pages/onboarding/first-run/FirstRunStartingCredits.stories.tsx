import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { FirstRunCardReturnScreen } from "./FirstRunCardReturnScreen";
import { FirstRunCardScreen } from "./FirstRunCardScreen";
import { FirstRunStartingCredits, creditPrimaryButton } from "./FirstRunStartingCredits";
import { firstRunStoryChrome } from "./firstRunMocks";
import { FIRST_RUN_STEP_COUNT } from "./FirstRunShell";

const meta = {
  title: "Factories/Onboarding/Starting credits",
  component: FirstRunStartingCredits,
  parameters: { layout: "fullscreen" },
  args: {
    availableSignup: 1000,
    signup: 0,
    balance: 0,
    memberLimit: 10,
    chrome: firstRunStoryChrome(FIRST_RUN_STEP_COUNT - 2),
    onAdd: () => console.log("Add more credits"),
    onContinue: () => console.log("Continue setup"),
  },
} satisfies Meta<typeof FirstRunStartingCredits>;

export default meta;
type Story = StoryObj<typeof meta>;
type CardPhase = "add" | "opening" | "error" | "form" | "saved" | "finishing" | "finish-error";

function SampleCardForm({ onConnect }: { onConnect: () => void }) {
  return (
    <div className="dark space-y-4">
      <div className="space-y-2">
        <Label htmlFor="preview-card-number">Test card number</Label>
        <Input id="preview-card-number" value="4242 4242 4242 4242" readOnly />
      </div>
      <div className="grid grid-cols-2 gap-4">
        <div className="space-y-2">
          <Label htmlFor="preview-expiration">Expiration date</Label>
          <Input id="preview-expiration" value="12 / 30" readOnly />
        </div>
        <div className="space-y-2">
          <Label htmlFor="preview-security-code">Security code</Label>
          <Input id="preview-security-code" value="•••" readOnly />
        </div>
      </div>
      <Button type="button" className={creditPrimaryButton} onClick={onConnect}>
        Connect test card
      </Button>
    </div>
  );
}

function InlineCardPreview({ args, initialPhase }: { args: typeof meta.args; initialPhase?: CardPhase }) {
  const [phase, setPhase] = useState(initialPhase);
  const busy = phase === "opening" || phase === "finishing";
  const cardSaved = phase === "saved" || phase === "finishing" || phase === "finish-error";
  const close = () => {
    console.log("Back to starting credits");
    setPhase(undefined);
  };
  const chrome = phase ? { ...firstRunStoryChrome(FIRST_RUN_STEP_COUNT - 1), busy, onBack: close } : args.chrome;
  const cardContent =
    phase === "finishing" || phase === "finish-error" ? (
      <FirstRunCardReturnScreen
        inline
        chrome={chrome}
        busy={busy}
        error={phase === "finish-error" ? "SuperPlane could not verify billing. Try again." : undefined}
        onBack={() => {
          console.log("Back to card setup");
          setPhase("add");
        }}
        onRetry={() => {
          console.log("Retry setup");
          setPhase("saved");
        }}
      />
    ) : phase === "form" ? (
      <SampleCardForm
        onConnect={() => {
          console.log("Connect test card");
          setPhase("saved");
        }}
      />
    ) : phase ? (
      <FirstRunCardScreen
        inline
        payAsYouGo
        busy={busy}
        cardSaved={cardSaved}
        error={phase === "error" ? "Could not open card setup. Try again." : undefined}
        onContinue={() => {
          console.log(phase === "saved" ? "Finish setup" : "Open test card form");
          setPhase(phase === "saved" ? "finishing" : "form");
        }}
      />
    ) : undefined;

  return (
    <FirstRunStartingCredits
      {...args}
      chrome={chrome}
      cardContent={cardContent}
      needsCard={!cardSaved}
      onContinue={() => {
        args.onContinue();
        setPhase("add");
      }}
    />
  );
}

export const SignupCredit: Story = { render: (args) => <InlineCardPreview args={args} /> };
export const NoSignupCredit: Story = {
  args: { availableSignup: 0 },
  render: (args) => <InlineCardPreview args={args} />,
};
export const CardAlreadyConnected: Story = {
  args: { availableSignup: 0, signup: 1000, balance: 1000, needsCard: false },
};
export const InlineCardSetup: Story = { render: (args) => <InlineCardPreview args={args} initialPhase="form" /> };
export const OpeningCardSetup: Story = { render: (args) => <InlineCardPreview args={args} initialPhase="opening" /> };
export const CardSetupError: Story = { render: (args) => <InlineCardPreview args={args} initialPhase="error" /> };
export const CardSaved: Story = { render: (args) => <InlineCardPreview args={args} initialPhase="saved" /> };
export const FinishingSetup: Story = { render: (args) => <InlineCardPreview args={args} initialPhase="finishing" /> };
export const FinishSetupError: Story = {
  render: (args) => <InlineCardPreview args={args} initialPhase="finish-error" />,
};
