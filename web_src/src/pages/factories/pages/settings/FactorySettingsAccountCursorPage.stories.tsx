import type { Meta, StoryObj } from "@storybook/react-vite";

import type { MeCursorConnection } from "@/api-client";
import { FactoriesHarness } from "../../__fixtures__/FactoriesHarness";
import { defaultFactoriesFixture, PRIMARY_FACTORY_KEY } from "../../__fixtures__/factoryPageResponses";
import { FactorySettingsAccountCursorPage } from "./FactorySettingsAccountCursorPage";

const meta = {
  title: "Pages/Factories/Settings/Account/Cursor",
  component: FactorySettingsAccountCursorPage,
  parameters: { layout: "fullscreen" },
} satisfies Meta<typeof FactorySettingsAccountCursorPage>;
export default meta;
type Story = StoryObj<typeof meta>;

function renderConnection(cursorConnection: MeCursorConnection, cursorConnectionReadError = false) {
  return (
    <FactoriesHarness
      mode="app"
      pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/settings/account/cursor`}
      factoriesFixture={{ ...defaultFactoriesFixture, cursorConnection, cursorConnectionReadError }}
    />
  );
}

export const Disconnected: Story = { render: () => renderConnection({ status: "disconnected", available: true }) };
export const Pending: Story = {
  render: () =>
    renderConnection({ status: "pending", available: true, loginUrl: "https://example.com/cursor-sign-in" }),
};
export const Connected: Story = { render: () => renderConnection({ status: "ready", available: true }) };
export const ReconnectRequired: Story = {
  render: () => renderConnection({ status: "reconnect_required", available: true }),
};
export const Unavailable: Story = { render: () => renderConnection({ status: "ready", available: false }) };
export const ReadError: Story = { render: () => renderConnection({ status: "disconnected" }, true) };
