import type { Meta, StoryObj } from "@storybook/react-vite";
import { userEvent, within } from "storybook/test";
import { MemoryRouter } from "react-router";
import { WorkspaceSubscriptionBadge } from "./WorkspaceSubscriptionBadge";

const meta = {
  title: "Factories/Components/WorkspaceSubscriptionBadge",
  component: WorkspaceSubscriptionBadge,
  parameters: { layout: "padded" },
  decorators: [
    (Story) => (
      <MemoryRouter>
        <Story />
      </MemoryRouter>
    ),
  ],
  args: {
    modelsUrl: "/acme/workspaces/platform/settings/workspace/models",
    onboarding: { codexSubscription: true, subscriptionProvider: "codex" },
  },
} satisfies Meta<typeof WorkspaceSubscriptionBadge>;

export default meta;
type Story = StoryObj<typeof meta>;

export const ChatGPTClosed: Story = {};

export const ChatGPTHoverOpen: Story = {
  play: async ({ canvasElement }) => {
    await userEvent.hover(within(canvasElement).getByRole("button", { name: "ChatGPT subscription" }));
  },
};

export const ClaudeClickOpen: Story = {
  args: { onboarding: { codexSubscription: true, subscriptionProvider: "claude" } },
  play: async ({ canvasElement }) => {
    await userEvent.click(within(canvasElement).getByRole("button", { name: "Claude subscription" }));
  },
};

export const SubscriptionsDisabled: Story = {
  args: { onboarding: { codexSubscription: false } },
};
