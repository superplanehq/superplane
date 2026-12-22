import type { Meta, StoryObj } from "@storybook/react-vite";
import { WorkspaceFirstApply } from "./WorkspaceFirstApply";

const meta = {
  title: "Factories/Pages/Setup/Workspace first apply",
  component: WorkspaceFirstApply,
  parameters: { layout: "fullscreen" },
} satisfies Meta<typeof WorkspaceFirstApply>;

export default meta;
type Story = StoryObj<typeof meta>;

export const AwaitingFirstApply: Story = {
  args: {
    factory: {
      name: "Storefront maintenance",
      key: "storefront-maintenance",
      awaitingFirstApply: true,
      onboarding: { appRepository: "acme/storefront" },
    },
  },
};
