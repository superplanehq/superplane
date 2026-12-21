import type { Meta, StoryObj } from "@storybook/react-vite";
import { userEvent, within } from "storybook/test";

import { ComponentStoryShell } from "../__fixtures__/ComponentStoryShell";
import { withFactoriesTheme } from "../__fixtures__/factoriesStoryTheme";
import { FACTORIES_ORGANIZATION_ID } from "../__fixtures__/factoryPageResponses";
import { SubscriptionUsageIcons } from "./SidebarSubscriptionUsage";

const meta = {
  title: "Factories/Layout/SidebarSubscriptionUsage",
  component: SubscriptionUsageIcons,
  parameters: { layout: "padded" },
  decorators: [
    (Story) => (
      <ComponentStoryShell className="flex min-h-[360px] w-14 flex-col justify-end border-r border-sidebar-border bg-sidebar">
        <Story />
      </ComponentStoryShell>
    ),
    withFactoriesTheme,
  ],
  args: { organizationId: FACTORIES_ORGANIZATION_ID, factoryKey: "RF" },
} satisfies Meta<typeof SubscriptionUsageIcons>;

export default meta;

type Story = StoryObj<typeof meta>;

const inHours = (hours: number) => new Date(Date.now() + hours * 3_600_000).toISOString();

const claudeUsage = [
  { id: "five_hour", usedPercent: 35, resetsAt: inHours(3) },
  { id: "seven_day", usedPercent: 60, resetsAt: inHours(70) },
];

const codexConnections = [
  {
    id: "connection-1",
    accountLabel: "ada@example.com",
    status: "ready",
    limits: [
      {
        limitId: "codex",
        secondary: { usedPercent: 31, windowDurationMins: "10080", resetsAt: inHours(48) },
      },
    ],
  },
];

const openClaudePanel: Story["play"] = async ({ canvasElement }) => {
  await userEvent.click(await within(canvasElement).findByRole("button", { name: "Claude usage" }));
};

export const NoProviders: Story = {};

export const OneProvider: Story = {
  args: { claudeUsage },
  play: openClaudePanel,
};

export const TwoProviders: Story = {
  args: { claudeUsage, codexUsage: { connections: codexConnections } },
};

export const GrokBuild: Story = {
  args: {
    claudeUsage,
    codexUsage: { connections: codexConnections },
    cursorUsage: { grokModelsUsedPercent: 2, otherModelsUsedPercent: 1, planPeriodEnd: inHours(48) },
  },
  play: async ({ canvasElement }) => {
    await userEvent.click(await within(canvasElement).findByRole("button", { name: "Grok Build usage" }));
  },
};

export const GrokBuildPartialUsage: Story = {
  args: {
    cursorUsage: { planUsedPercent: 100, grokModelsUsedPercent: 20, planPeriodEnd: inHours(48) },
  },
  play: GrokBuild.play,
};

export const UsageUnavailable: Story = {
  args: { claudeUsage: [] },
  play: openClaudePanel,
};

export const UpdateNeeded: Story = {
  args: { claudeUsage: [{ id: "five_hour", usedPercent: 35, resetsAt: inHours(-1) }] },
  play: openClaudePanel,
};
