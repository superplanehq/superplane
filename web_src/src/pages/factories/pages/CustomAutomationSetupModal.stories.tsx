import type { Meta, StoryObj } from "@storybook/react-vite";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { delay, http, HttpResponse } from "msw";
import { useState } from "react";
import { expect, userEvent, within } from "storybook/test";
import { ComponentStoryShell } from "../__fixtures__/ComponentStoryShell";
import { withFactoriesTheme } from "../__fixtures__/factoriesStoryTheme";
import { FactoriesLayoutContext } from "../layout/factoriesLayoutContext";
import { CustomAutomationSetupModal } from "./CustomAutomationSetupModal";
import {
  factoryHistoryHandlers,
  factoryHistoryStoryCanvasId,
  factoryHistoryStoryFactory,
  factoryHistoryStoryOrganization,
  factoryHistoryStoryRunId,
} from "./automationRunHistory/factoryRunHistoryFixtures";

const automationId = factoryHistoryStoryCanvasId("custom-verify");
const api = `/api/v1/factories/${factoryHistoryStoryFactory}/custom-automations`;
const reportScript =
  'import superplane from "@superplane/sdk";\nawait superplane.artifacts.add({ type: "markdown", title: "Test result", body: "All tests passed." });';

function customAutomationHandlers({
  empty = false,
  automatic = false,
  runsState = "ready",
  sourceDelay = 0,
  javascript = false,
  prOpenedRepositories,
}: {
  empty?: boolean;
  automatic?: boolean;
  runsState?: "ready" | "loading" | "error";
  sourceDelay?: number;
  javascript?: boolean;
  prOpenedRepositories?: "available" | "removed" | "error";
} = {}) {
  return [
    http.get(`/api/v1/factories/${factoryHistoryStoryFactory}/agent-resources`, () => {
      if (prOpenedRepositories === "error") return new HttpResponse(null, { status: 503 });
      return HttpResponse.json({
        resources: [
          { repository: "acme/app", enabled: true, access: "write" },
          ...(prOpenedRepositories === "available"
            ? [{ repository: "acme/imports", enabled: true, access: "write" }]
            : []),
        ],
      });
    }),
    http.get(`/api/v1/organizations/${factoryHistoryStoryOrganization}/integrations`, () =>
      HttpResponse.json({
        integrations: ["github", "jira"].map((provider) => ({
          metadata: { id: `${provider}-connection`, name: `engineering-${provider}`, integrationName: provider },
          status: { state: "ready" },
        })),
      }),
    ),
    http.get(`/api/v1/organizations/${factoryHistoryStoryOrganization}/fleets/available`, () =>
      HttpResponse.json({ fleets: [] }),
    ),
    http.get(`/api/v2/automations/${automationId}`, async () => {
      if (sourceDelay) await delay(sourceDelay);
      return HttpResponse.json({
        id: automationId,
        factory_id: factoryHistoryStoryFactory,
        stage: "verify",
        name: "Deploy preview",
        revision: 1,
        yaml: `# Run checks before the preview review.
apiVersion: v2
kind: Automation
name: Deploy preview
triggers:
${prOpenedRepositories ? "  - uses: pull_request_opened\n    config:\n      repositories: [acme/imports]" : "  - uses: manual"}
steps:
  - name: Run checks
    bash: npm --prefix repo test
${javascript ? "  - name: Report result\n    javascript: |\n      " + reportScript.replaceAll("\n", "\n      ") + "\n" : ""}  - name: Review preview
    prompt: Check the preview and report the result.
`,
      });
    }),
    http.get("/api/v1/secrets", () => HttpResponse.json({ secrets: [] })),
    http.get(`${api}/${automationId}`, () =>
      HttpResponse.json({
        customAutomation: {
          automation: { id: automationId, name: "Deploy preview" },
          settings: {
            startMode: automatic ? "START_MODE_AUTOMATIC" : "START_MODE_MANUAL",
            agent: { component: "runnerSuperPlane" },
            steps: [
              { name: "Install dependencies", type: "TYPE_BASH", command: "npm --prefix repo ci" },
              { name: "Run checks", type: "TYPE_BASH", command: "npm --prefix repo test" },
              { name: "Deploy preview", type: "TYPE_PROMPT", prompt: "Deploy a preview for this task." },
              ...(javascript ? [{ name: "Report result", type: "TYPE_JAVASCRIPT", command: reportScript }] : []),
              { name: "Review preview", type: "TYPE_PROMPT", prompt: "Check the preview and report the result." },
            ],
          },
        },
      }),
    ),
    http.get(`/api/v1/canvases/${automationId}/runs`, async () => {
      if (runsState === "error") {
        return new HttpResponse(null, { status: 500 });
      }
      if (runsState === "loading") {
        await delay("infinite");
      }
      return HttpResponse.json({
        runs: empty
          ? []
          : [
              {
                id: factoryHistoryStoryRunId,
                canvasId: automationId,
                state: "STATE_FINISHED",
                result: "RESULT_PASSED",
                createdAt: new Date(Date.now() - 125_000).toISOString(),
                finishedAt: new Date(Date.now() - 5_000).toISOString(),
                task: { id: "task-1", key: "SUPER-982", title: "Preview the new settings screen" },
              },
            ],
        totalCount: empty ? 0 : 1,
      });
    }),
    ...factoryHistoryHandlers("custom-verify"),
  ];
}

function CustomAutomationPreview({
  isNew = false,
  runs = false,
  yamlEnabled = false,
  yamlManaged = false,
}: {
  isNew?: boolean;
  runs?: boolean;
  yamlEnabled?: boolean;
  yamlManaged?: boolean;
}) {
  const [client] = useState(() => new QueryClient({ defaultOptions: { queries: { retry: false } } }));
  return (
    <QueryClientProvider client={client}>
      <ComponentStoryShell
        initialPath={`/?customAutomation=${isNew ? "new" : automationId}${runs ? "&automationTab=runs" : ""}`}
      >
        <FactoriesLayoutContext.Provider
          value={{
            organizationId: factoryHistoryStoryOrganization,
            factoryId: factoryHistoryStoryFactory,
            factoryKey: "SUPER",
            factory: null,
            configurationSource: { enabled: yamlManaged },
            factories: [],
            openCreateWorkOrder: () => console.log("Create task"),
          }}
        >
          <CustomAutomationSetupModal
            yamlEnabled={yamlEnabled}
            automationId={isNew ? undefined : automationId}
            onClose={() => console.log("Close automation")}
          />
        </FactoriesLayoutContext.Provider>
      </ComponentStoryShell>
    </QueryClientProvider>
  );
}

const meta = {
  title: "Factories/Components/Run history/Custom automation configuration",
  component: CustomAutomationPreview,
  decorators: [withFactoriesTheme],
  parameters: { layout: "fullscreen", msw: { handlers: customAutomationHandlers() } },
} satisfies Meta<typeof CustomAutomationPreview>;
export default meta;
type Story = StoryObj<typeof meta>;

export const SavedConfiguration: Story = { args: {} };
export const PROpenedRepositories: Story = {
  args: { yamlEnabled: true },
  parameters: { msw: { handlers: customAutomationHandlers({ prOpenedRepositories: "available" }) } },
};
export const PROpenedRepositoryRemoved: Story = {
  args: { yamlEnabled: true },
  parameters: { msw: { handlers: customAutomationHandlers({ prOpenedRepositories: "removed" }) } },
};
export const PROpenedRepositoryLookupFailed: Story = {
  args: { yamlEnabled: true },
  parameters: { msw: { handlers: customAutomationHandlers({ prOpenedRepositories: "error" }) } },
};
export const GitHubManaged: Story = {
  args: { yamlEnabled: true, yamlManaged: true },
  play: async ({ canvasElement }) => {
    const dialog = within(canvasElement.ownerDocument.body);
    await userEvent.click(await dialog.findByRole("button", { name: "View YAML" }));
    const yaml = dialog.getByRole("textbox", { name: "Automation YAML" });
    await expect(yaml).toBeEnabled();
    await expect(yaml).toHaveAttribute("readonly");
    await userEvent.click(yaml);
    await expect(yaml).toHaveFocus();
    await expect(dialog.getByRole("button", { name: "Open visual editor" })).toBeEnabled();
    await expect(dialog.getByRole("button", { name: "Save" })).toBeDisabled();
    await expect(dialog.getByRole("button", { name: "Delete" })).toBeDisabled();
  },
};
export const DelayedSourceConfiguration: Story = {
  args: { yamlEnabled: true },
  parameters: {
    msw: {
      handlers: customAutomationHandlers({ sourceDelay: 1500 }),
    },
  },
};
export const SavedHistory: Story = {
  args: { runs: true },
  play: async ({ canvasElement }) => {
    const dialog = within(canvasElement.ownerDocument.body);
    await expect(await dialog.findByText("SUPER-982")).toBeVisible();
    await userEvent.click(dialog.getByRole("button", { name: `Open run ${factoryHistoryStoryRunId}` }));
    await userEvent.click(await dialog.findByRole("button", { name: "Run history" }));
    await expect(dialog.getByRole("table")).toBeVisible();
  },
};
export const AutomaticHistory: Story = {
  args: { runs: true },
  parameters: { msw: { handlers: customAutomationHandlers({ automatic: true }) } },
};
export const EmptyHistory: Story = {
  args: { runs: true },
  parameters: { msw: { handlers: customAutomationHandlers({ empty: true }) } },
};
export const LoadingHistory: Story = {
  args: { runs: true },
  parameters: { msw: { handlers: customAutomationHandlers({ runsState: "loading" }) } },
};
export const ErrorHistory: Story = {
  args: { runs: true },
  parameters: { msw: { handlers: customAutomationHandlers({ runsState: "error" }) } },
};
export const NewConfiguration: Story = { args: { isNew: true } };

export const JavaScriptConfiguration: Story = {
  args: { yamlEnabled: true },
  parameters: { msw: { handlers: customAutomationHandlers({ javascript: true }) } },
  play: async ({ canvasElement }) => {
    const dialog = within(canvasElement.ownerDocument.body);
    await userEvent.click(await dialog.findByText("Report result"));
    await expect(dialog.getByRole("combobox", { name: "Type" })).toHaveTextContent("JavaScript");
  },
};
