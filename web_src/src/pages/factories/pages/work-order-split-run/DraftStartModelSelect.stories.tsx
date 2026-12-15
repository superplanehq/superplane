import type { Meta, StoryObj } from "@storybook/react-vite";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState } from "react";
import { http, HttpResponse } from "msw";
import { Button } from "@/components/ui/button";
import { useFactoryLineRunnerModels } from "@/hooks/useFactoryLineRunnerModels";
import { TaskFastModeMenu } from "../../TaskFastModeMenuItem";
import { MobileDraftStartModelSelect } from "../../mobile/MobileDraftStartModelSelect";
import { DraftStartModelSelect } from "./DraftStartModelSelect";
import type { DraftStartSelection } from "./draftStartModel";

const modelName = "openai/gpt-6.1-sol";
const model = `hosted::openrouter::${modelName}`;
const meta = {
  title: "Factories/Start defaults",
  component: DraftStartModelSelect,
  parameters: {
    msw: {
      handlers: [
        http.get("*/line-runner-models", () =>
          HttpResponse.json({
            models: [
              { id: model, name: modelName },
              { id: `hosted::openai::gpt-6.1-sol`, name: modelName },
              { id: `byok::openrouter::${modelName}`, name: modelName },
              { id: modelName, name: modelName },
              { id: "long-model", name: "Anthropic Claude Opus 4.6 with extended context" },
            ],
          }),
        ),
      ],
    },
  },
} satisfies Meta<typeof DraftStartModelSelect>;
export default meta;
type Story = StoryObj<typeof meta>;

function Preview({
  mobile = false,
  loading = false,
  failed = false,
  initialSelection = {},
  appearance = "labeled",
  subscription = false,
  planningEnabled = true,
}: {
  mobile?: boolean;
  loading?: boolean;
  failed?: boolean;
  initialSelection?: DraftStartSelection;
  appearance?: "labeled" | "ghost" | "icon";
  subscription?: boolean;
  planningEnabled?: boolean;
}) {
  const [selection, onChange] = useState<DraftStartSelection>(initialSelection);
  const { data: catalog } = useFactoryLineRunnerModels("org-preview", "factory-preview", "ship");
  const [ready, setReady] = useState(!loading && !failed);
  const defaults = {
    values: ready ? { model: subscription ? "gpt-5.4" : model, thinkingLevel: "high" } : undefined,
    isLoading: !ready && !failed,
    isError: !ready && failed,
    retry: () => setReady(true),
  };
  const props = {
    ...selection,
    onChange,
    defaults,
    catalog,
    task: subscription
      ? { organizationId: "org-preview", factoryId: "factory-preview", orderId: "task-preview" }
      : undefined,
  };
  return (
    <div className="p-6">
      <div className="flex max-w-full items-center rounded-md border">
        <Button size="sm">Start</Button>
        {!planningEnabled && props.task ? (
          <TaskFastModeMenu {...props.task} />
        ) : mobile ? (
          <MobileDraftStartModelSelect {...props} />
        ) : (
          <DraftStartModelSelect {...props} appearance={appearance} />
        )}
      </div>
    </div>
  );
}

const decorators: Story["decorators"] = [
  (Story) => (
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <Story />
    </QueryClientProvider>
  ),
];
export const Desktop: Story = { decorators, render: () => <Preview /> };
export const Mobile: Story = { decorators, render: () => <Preview mobile /> };
export const Loading: Story = { decorators, render: () => <Preview loading /> };
export const Retry: Story = { decorators, render: () => <Preview failed /> };
export const MobileRetry: Story = { decorators, render: () => <Preview mobile failed /> };
export const Overrides: Story = {
  decorators,
  render: () => <Preview initialSelection={{ model: modelName, thinkingLevel: "low" }} />,
};
export const MobileOverrides: Story = {
  decorators,
  render: () => <Preview mobile initialSelection={{ thinkingLevel: "high" }} />,
};
export const RefineStrip: Story = { decorators, render: () => <Preview appearance="ghost" /> };
export const Icon: Story = { decorators, render: () => <Preview appearance="icon" /> };

function subscriptionHandlers(supportsFastMode = true) {
  let fastMode = false;
  const order = () => ({ id: "task-preview", state: "STATE_DRAFT", fastMode });
  return [
    http.get("*/line-runner-models", () =>
      HttpResponse.json({ models: [{ id: "gpt-5.4", name: "GPT-5.4", supportsFastMode }] }),
    ),
    http.get("*/orders/task-preview", () => HttpResponse.json({ order: order() })),
    http.patch("*/orders/task-preview", async ({ request }) => {
      const body = (await request.json()) as { fastMode?: boolean };
      fastMode = body.fastMode === true;
      return HttpResponse.json({ order: order() });
    }),
  ];
}

export const FastMode: Story = {
  decorators,
  parameters: { msw: { handlers: subscriptionHandlers() } },
  render: () => <Preview subscription />,
};
export const MobileFastMode: Story = {
  decorators,
  parameters: { msw: { handlers: subscriptionHandlers() } },
  render: () => <Preview subscription mobile />,
};
export const UnsupportedFastMode: Story = {
  decorators,
  parameters: { msw: { handlers: subscriptionHandlers(false) } },
  render: () => <Preview subscription />,
};

export const FastModeWithoutPlanning: Story = {
  decorators,
  parameters: { msw: { handlers: subscriptionHandlers() } },
  render: () => <Preview subscription planningEnabled={false} />,
};
