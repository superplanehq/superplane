import type { Meta, StoryObj } from "@storybook/react-vite";

import type { MeCursorConnection, MeDescribeCursorUsageResponse } from "@/api-client";
import { FactoriesHarness } from "../../__fixtures__/FactoriesHarness";
import { defaultFactoriesFixture, PRIMARY_FACTORY_KEY } from "../../__fixtures__/factoryPageResponses";
import { FactorySettingsAccountCursorPage } from "./FactorySettingsAccountCursorPage";

const meta = {
  title: "Pages/Factories/Settings/Account/Grok Build",
  component: FactorySettingsAccountCursorPage,
  parameters: { layout: "fullscreen" },
} satisfies Meta<typeof FactorySettingsAccountCursorPage>;
export default meta;
type Story = StoryObj<typeof meta>;

function renderConnection(
  cursorConnection: MeCursorConnection,
  cursorConnectionReadError = false,
  cursorUsage?: MeDescribeCursorUsageResponse,
) {
  return (
    <FactoriesHarness
      mode="app"
      experimentalFeatures={["cursor"]}
      pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/settings/account/cursor`}
      factoriesFixture={{ ...defaultFactoriesFixture, cursorConnection, cursorConnectionReadError, cursorUsage }}
    />
  );
}

export const Disconnected: Story = { render: () => renderConnection({ status: "disconnected", available: true }) };
export const Pending: Story = {
  render: () =>
    renderConnection({
      status: "pending",
      available: true,
      attemptId: "storybook-attempt",
      loginUrl: "https://example.com/cursor-sign-in",
    }),
};
const ready = { status: "ready", available: true };
const plan = {
  planUsedPercent: 27.5,
  planPeriodEnd: new Date(Date.now() + 7 * 86400000).toISOString(),
};
export const Connected: Story = {
  render: () => renderConnection(ready, false, { ...plan, grokModelsUsedPercent: 2, otherModelsUsedPercent: 1 }),
};
export const PlanUnavailable: Story = { render: () => renderConnection(ready) };
export const LimitReached: Story = {
  render: () => renderConnection(ready, false, { ...plan, planUsedPercent: 100, lastFailureReason: "cursor_quota" }),
};
export const ReconnectRequired: Story = {
  render: () => renderConnection({ status: "reconnect_required", available: true }),
};
export const Unavailable: Story = { render: () => renderConnection({ status: "ready", available: false }) };
export const ReadError: Story = { render: () => renderConnection({ status: "disconnected" }, true) };
