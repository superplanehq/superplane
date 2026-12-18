import type { Meta, StoryObj } from "@storybook/react-vite";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { delay, http, HttpResponse } from "msw";
import { useState, type ReactNode } from "react";
import { expect, fn, userEvent, waitFor, within } from "storybook/test";
import { Button } from "@/components/ui/button";
import { ComponentStoryShell } from "../__fixtures__/ComponentStoryShell";
import { withFactoriesTheme } from "../__fixtures__/factoriesStoryTheme";
import { SlackIntakeBindingFields } from "./SlackIntakeBindingFields";
import { SlackIntakeSetupDialog } from "./SlackIntakeSetupDialog";

const organizationId = "slack-intake-org";
const factoryId = "slack-intake-factory";
const integrationId = "support-slack";
const connectionsURL = `/api/v1/organizations/${organizationId}/integrations`;
const channelsURL = `${connectionsURL}/${integrationId}/resources`;
const intakesURL = `/api/v1/factories/${factoryId}/intakes`;
const connections = [
  { metadata: { id: integrationId, name: "Support Slack", integrationName: "slack" }, status: { state: "ready" } },
];
const channels = [
  { id: "C42", name: "support" },
  { id: "C43", name: "engineering" },
];

function channelsResponse() {
  return HttpResponse.json({ resources: channels });
}

function intakeResponse() {
  return HttpResponse.json({ intake: { id: "slack-intake", source: "SOURCE_SLACK_MENTIONS" } });
}

function SlackStoryProvider({ children }: { children: ReactNode }) {
  const [client] = useState(() => new QueryClient({ defaultOptions: { queries: { retry: false } } }));
  return (
    <QueryClientProvider client={client}>
      <ComponentStoryShell className="min-h-screen bg-background p-6">{children}</ComponentStoryShell>
    </QueryClientProvider>
  );
}

const meta = {
  title: "Factories/Components/Slack intake setup",
  component: SlackIntakeSetupDialog,
  parameters: {
    layout: "fullscreen",
    msw: {
      handlers: {
        catalog: http.get("/api/v1/integrations", () =>
          HttpResponse.json({ integrations: [{ name: "slack", label: "Slack" }] }),
        ),
        connections: http.get(connectionsURL, () => HttpResponse.json({ integrations: connections })),
        channels: http.get(channelsURL, channelsResponse),
        connect: http.post(connectionsURL, () => HttpResponse.json({ integration: connections[0] })),
        createIntake: http.post(intakesURL, intakeResponse),
      },
    },
  },
  args: { organizationId, factoryId, onClose: fn() },
  decorators: [
    withFactoriesTheme,
    (Story) => (
      <SlackStoryProvider>
        <Story />
      </SlackStoryProvider>
    ),
  ],
  render: function Setup(args) {
    const [open, setOpen] = useState(true);
    return open ? (
      <SlackIntakeSetupDialog
        {...args}
        onClose={() => {
          args.onClose();
          setOpen(false);
        }}
      />
    ) : (
      <Button onClick={() => setOpen(true)}>Add Slack intake</Button>
    );
  },
} satisfies Meta<typeof SlackIntakeSetupDialog>;

export default meta;
type Story = StoryObj<typeof meta>;

async function selectConnection(canvasElement: HTMLElement) {
  const page = within(canvasElement.ownerDocument.body);
  const connection = await page.findByRole("combobox", { name: "Slack connection" });
  await waitFor(() => expect(connection).toBeEnabled());
  await userEvent.click(connection);
  await userEvent.click(await page.findByRole("option", { name: "Support Slack" }));
  return page;
}

async function selectChannel(canvasElement: HTMLElement) {
  const page = await selectConnection(canvasElement);
  const channel = await page.findByRole("combobox", { name: "Search channels" });
  await waitFor(() => expect(channel).toBeEnabled());
  await userEvent.click(channel);
  await userEvent.click(await page.findByRole("option", { name: "#support" }));
  return page;
}

export const SelectedChannels: Story = {
  play: async ({ canvasElement }) => {
    const page = await selectChannel(canvasElement);
    await userEvent.type(page.getByRole("combobox", { name: "Search channels" }), "eng");
    await userEvent.click(await page.findByRole("option", { name: "#engineering" }));
  },
};

export const AllChannels: Story = {
  parameters: { msw: { handlers: { channels: http.get(channelsURL, () => delay("infinite")) } } },
  play: async ({ canvasElement }) => {
    const page = await selectConnection(canvasElement);
    await userEvent.click(await page.findByRole("radio", { name: "All channels" }));
    await expect(await page.findByRole("button", { name: "Add intake" })).toBeEnabled();
  },
};

let connected = false;

export const NoConnection: Story = {
  beforeEach: () => {
    connected = false;
  },
  parameters: {
    msw: {
      handlers: {
        connections: http.get(connectionsURL, () => HttpResponse.json({ integrations: connected ? connections : [] })),
        connect: http.post(connectionsURL, () => {
          connected = true;
          return HttpResponse.json({ integration: connections[0] });
        }),
      },
    },
  },
};

export const LoadingChannels: Story = {
  parameters: {
    msw: { handlers: { channels: http.get(channelsURL, () => delay("infinite")) } },
  },
  play: async ({ canvasElement }) => {
    const page = await selectConnection(canvasElement);
    await expect(page.getByRole("combobox", { name: "Search channels" })).toBeDisabled();
  },
};

export const NoJoinedChannels: Story = {
  parameters: {
    msw: { handlers: { channels: http.get(channelsURL, () => HttpResponse.json({ resources: [] })) } },
  },
  play: async ({ canvasElement }) => {
    const page = await selectConnection(canvasElement);
    await page.findByText("The Slack app has not joined any channels.");
  },
};

let failChannelRequest = true;

export const ChannelLoadError: Story = {
  beforeEach: () => {
    failChannelRequest = true;
  },
  parameters: {
    msw: {
      handlers: {
        channels: http.get(channelsURL, () => {
          if (!failChannelRequest) return channelsResponse();
          failChannelRequest = false;
          return new HttpResponse(null, { status: 503 });
        }),
      },
    },
  },
  play: async ({ canvasElement }) => {
    const page = await selectConnection(canvasElement);
    await page.findByRole("button", { name: "Try again" });
  },
};

let failCreate = true;

export const CreateError: Story = {
  beforeEach: () => {
    failCreate = true;
  },
  parameters: {
    msw: {
      handlers: {
        createIntake: http.post(intakesURL, () => {
          if (!failCreate) return intakeResponse();
          failCreate = false;
          return HttpResponse.json({ message: "SuperPlane could not add Slack intake. Try again." }, { status: 503 });
        }),
      },
    },
  },
  play: async ({ canvasElement }) => {
    const page = await selectChannel(canvasElement);
    await userEvent.click(await page.findByRole("button", { name: "Add intake", exact: true }));
    await page.findByRole("alert");
  },
};

export const ReadOnlyBinding: Story = {
  render: () => (
    <div className="max-w-md">
      <SlackIntakeBindingFields
        organizationId={organizationId}
        value={{ integrationId, allChannels: false, channelIds: ["C42"] }}
        onChange={fn()}
        disabled
      />
    </div>
  ),
};
