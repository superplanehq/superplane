import type { Meta, StoryObj } from "@storybook/react-vite";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { delay, http, HttpResponse } from "msw";
import { useState } from "react";
import { fn } from "storybook/test";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { ComponentStoryShell } from "../__fixtures__/ComponentStoryShell";
import { withFactoriesTheme } from "../__fixtures__/factoriesStoryTheme";
import { FactoriesLayoutContext } from "../layout/factoriesLayoutContext";
import { AutomationIntegrationSettings } from "./AutomationIntegrationSettings";

const organizationId = "integration-picker-org";
const endpoint = `/api/v1/organizations/${organizationId}/integrations`;
const connection = (provider: string, name: string, state = "ready") => ({
  metadata: { id: name, name, integrationName: provider },
  status: { state },
});
const integrations = [
  connection("github", "engineering-github"),
  connection("github", "platform-github"),
  connection("gitlab", "engineering-gitlab"),
  connection("jira", "engineering-jira"),
  connection("linear", "engineering-linear"),
  connection("sentry", "production-sentry"),
  connection("slack", "engineering-slack"),
  connection("slack", "disconnected-slack", "error"),
  connection("openai", "agent-provider"),
];

type Props = Parameters<typeof AutomationIntegrationSettings>[0];

function InteractiveSettings(props: Props) {
  const [value, setValue] = useState(props.value);
  return (
    <AutomationIntegrationSettings
      {...props}
      value={value}
      onChange={(next) => {
        setValue(next);
        props.onChange(next);
      }}
    />
  );
}

function StoryProvider({ children }: { children: React.ReactNode }) {
  const [client] = useState(() => new QueryClient({ defaultOptions: { queries: { retry: false } } }));
  return (
    <QueryClientProvider client={client}>
      <ComponentStoryShell className="mx-auto w-full max-w-xl rounded-lg border bg-background">
        {children}
      </ComponentStoryShell>
    </QueryClientProvider>
  );
}

const meta = {
  title: "Factories/Components/Automation integration settings",
  component: AutomationIntegrationSettings,
  parameters: {
    layout: "padded",
    msw: { handlers: [http.get(endpoint, () => HttpResponse.json({ integrations }))] },
  },
  args: { organizationId, onChange: fn() },
  decorators: [
    withFactoriesTheme,
    (Story) => (
      <StoryProvider>
        <Story />
      </StoryProvider>
    ),
  ],
  render: (args) => <InteractiveSettings {...args} />,
} satisfies Meta<typeof AutomationIntegrationSettings>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Empty: Story = {};

export const Selected: Story = {
  args: { value: { github: { uses: "engineering-github" }, jira: { uses: "engineering-jira" } } },
};

export const UnavailableConnection: Story = {
  args: { value: { github: { uses: "removed-github" }, slack: { uses: "disconnected-slack" } } },
};

export const NoConnections: Story = {
  parameters: { msw: { handlers: [http.get(endpoint, () => HttpResponse.json({ integrations: [] }))] } },
};

export const Loading: Story = {
  parameters: {
    msw: {
      handlers: [
        http.get(endpoint, async () => {
          await delay("infinite");
        }),
      ],
    },
  },
};

export const LoadError: Story = {
  parameters: { msw: { handlers: [http.get(endpoint, () => new HttpResponse(null, { status: 500 }))] } },
};

export const ReadOnly: Story = {
  ...Selected,
  decorators: [
    (Story) => (
      <FactoriesLayoutContext.Provider
        value={{
          organizationId,
          factoryId: "workspace",
          factoryKey: "DEMO",
          factory: null,
          factories: [],
          configurationSource: { enabled: true },
          openCreateWorkOrder: fn(),
        }}
      >
        <Story />
      </FactoriesLayoutContext.Provider>
    ),
  ],
};

export const InAutomationDialog: Story = {
  ...Selected,
  render: (args) => (
    <Dialog defaultOpen>
      <DialogContent className="max-w-xl p-0">
        <DialogHeader className="p-6 pb-0">
          <DialogTitle>Edit automation</DialogTitle>
          <DialogDescription>Choose the connections this automation can use.</DialogDescription>
        </DialogHeader>
        <InteractiveSettings {...args} />
        <div className="flex justify-end border-t p-4">
          <Button type="button">Save</Button>
        </div>
      </DialogContent>
    </Dialog>
  ),
};
