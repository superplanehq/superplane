import type { Meta, StoryObj } from "@storybook/react-vite";

import startingCredits, { CreditsPreview } from "./FirstRunCredits.stories";

const meta = {
  title: "Factories/Pages/First run payment",
  parameters: startingCredits.parameters,
} satisfies Meta;
export default meta;
type Story = StoryObj<typeof meta>;

export const AddCard: Story = { render: () => <CreditsPreview initial="card" /> };
export const CardSaved: Story = { render: () => <CreditsPreview initial="card" initialCardState="saved" /> };
export const FinishingSetup: Story = {
  render: () => <CreditsPreview initial="card" initialCardState="finishing" />,
};
export const FinishSetupError: Story = {
  render: () => (
    <CreditsPreview initial="card" error="Your subscription is not active yet. Wait a moment, then try again." />
  ),
};
export const CardError: Story = {
  render: () => <CreditsPreview initial="card" error="Could not open card setup. Try again." />,
};

export const NoSignupCredit: Story = { render: () => <CreditsPreview initial="card" eligible={0} /> };
