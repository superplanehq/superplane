import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { vi } from "bun:test";

import { ThemeProvider } from "@/contexts/ThemeProvider";
import type { useConnectedIntegrations, useIntegrationResources } from "@/hooks/useIntegrations";
import { prepareData } from "@/pages/app/workflowPageHelpers";
import { TooltipProvider } from "@/ui/tooltip";

import { FactorySettingsLayoutContext } from "./settings/factorySettingsLayoutContext";
import { PRFeedbackSettingsPopup } from "./PRFeedbackSettingsPopup";
import { PLANNING_REVIEW_DRAFT, type PlanningReviewDraft } from "./planningReviewMockup";
import type { PRFeedbackDraftSettings, PRFeedbackSettingsTab } from "./prFeedbackSettingsModel";
import type { IntakeAutomationGraph } from "./useIntakeAutomationCanvas";

export function mockConnectedIntegrations(data: unknown[] = []) {
  return {
    data,
    isLoading: false,
    error: null,
  } as unknown as ReturnType<typeof useConnectedIntegrations>;
}

export function mockIntegrationResources(data: unknown[] = [], overrides: Record<string, unknown> = {}) {
  return {
    data,
    isLoading: false,
    isPending: false,
    isFetching: false,
    isError: false,
    ...overrides,
  } as unknown as ReturnType<typeof useIntegrationResources>;
}

export function discussionDraft(overrides: Partial<PRFeedbackDraftSettings> = {}): PRFeedbackDraftSettings {
  return {
    source: "discussion",
    name: "Address PR feedback",
    repository: "acme/payments",
    mention: "@superplaneagent",
    ignoreBots: true,
    addressAllBots: false,
    allowedBots: [],
    checkNames: [],
    maximumAttempts: 3,
    runnerIntegrationIds: [],
    ...overrides,
  };
}

export function checksDraft(overrides: Partial<PRFeedbackDraftSettings> = {}): PRFeedbackDraftSettings {
  return {
    source: "checks",
    name: "Fix pull request checks",
    repository: "acme/app",
    mention: "",
    ignoreBots: false,
    addressAllBots: false,
    allowedBots: [],
    checkNames: [],
    maximumAttempts: 3,
    runnerIntegrationIds: [],
    ...overrides,
  };
}

export function renderChecksPopup(
  onSave = vi.fn(),
  settings: PRFeedbackDraftSettings = checksDraft(),
  organizationId?: string,
  githubIntegrationId?: string,
  { vcsProvider, yamlManaged = false }: { vcsProvider?: string; yamlManaged?: boolean } = {},
) {
  render(
    <MemoryRouter>
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <FactorySettingsLayoutContext.Provider
          value={{
            organizationId: organizationId ?? "org-1",
            factoryId: "factory-1",
            factory: { configurationSource: { enabled: yamlManaged } },
          }}
        >
          <PRFeedbackSettingsPopup
            organizationId={organizationId}
            githubIntegrationId={githubIntegrationId}
            vcsProvider={vcsProvider}
            settings={settings}
            onSave={onSave}
            onDelete={vi.fn()}
            onClose={vi.fn()}
            fixed={false}
          />
        </FactorySettingsLayoutContext.Provider>
      </QueryClientProvider>
    </MemoryRouter>,
  );
  return { onSave };
}

const automationGraph = prFeedbackGraph();

export const prFeedbackRunHistory = {
  data: {
    pages: [
      {
        runs: [
          {
            id: "run-pr-1",
            canvasId: "app-pr-feedback",
            state: "STATE_FINISHED",
            result: "RESULT_PASSED",
            createdAt: "2026-05-01T12:00:00Z",
            rootEvent: { nodeId: "comment", customName: "Please fix the lint error" },
          },
        ],
      },
    ],
  },
  isPending: false,
  isError: false,
  hasNextPage: false,
  isFetchingNextPage: false,
  fetchNextPage: vi.fn(),
  refetch: vi.fn(),
};

function prFeedbackGraph(): IntakeAutomationGraph {
  const { nodes, edges } = prepareData({
    workflow: {
      metadata: { id: "app-pr-feedback", name: "Address PR feedback", factoryId: "factory-1" },
      spec: {
        nodes: [
          { id: "comment", name: "On PR Comment", type: "TYPE_TRIGGER", component: "github.onPRComment" },
          { id: "find", name: "Find Pull Request", type: "TYPE_ACTION", component: "findPullRequest" },
          { id: "runner", name: "Address PR feedback", type: "TYPE_ACTION", component: "runnerClaude" },
        ],
        edges: [
          { channel: "default", sourceId: "comment", targetId: "find" },
          { channel: "found", sourceId: "find", targetId: "runner" },
        ],
      },
    },
    triggers: [{ name: "github.onPRComment", label: "On PR Comment" }],
    components: [
      {
        name: "findPullRequest",
        label: "Find Pull Request",
        outputChannels: [{ name: "found" }, { name: "notFound" }],
      },
      { name: "runnerClaude", label: "Run Claude Code", outputChannels: [{ name: "passed" }, { name: "failed" }] },
    ],
    nodeEventsMap: {},
    nodeExecutionsMap: {},
    nodeQueueItemsMap: {},
    workflowId: "app-pr-feedback",
    queryClient: new QueryClient(),
    user: null,
    canvasMode: "live",
  });

  return {
    nodes,
    edges,
    factoryId: "factory-1",
    specNodes: [{ id: "comment", name: "On PR Comment", type: "TYPE_TRIGGER", component: "github.onPRComment" }],
  };
}

export function renderAutomationPopup(props: { canvasId?: string } = {}) {
  return render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <MemoryRouter>
        <ThemeProvider>
          <TooltipProvider>
            <PRFeedbackSettingsPopup
              settings={discussionDraft()}
              automationGraph={automationGraph}
              onSave={vi.fn()}
              onClose={vi.fn()}
              canvasId={props.canvasId}
              initialTab="automation"
              fixed={false}
            />
          </TooltipProvider>
        </ThemeProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

export function renderAgentSettingsPopup(
  settings: PRFeedbackDraftSettings,
  {
    initialPath = "/",
    initialTab = "general",
    withAgent = true,
    agentLoading = false,
    agentDraft = PLANNING_REVIEW_DRAFT,
    yamlManaged = false,
    probe,
  }: {
    initialPath?: string;
    initialTab?: PRFeedbackSettingsTab;
    withAgent?: boolean;
    agentLoading?: boolean;
    agentDraft?: PlanningReviewDraft | null;
    yamlManaged?: boolean;
    probe?: ReactNode;
  } = {},
) {
  const onAgentSave = vi.fn<(draft: typeof PLANNING_REVIEW_DRAFT) => Promise<void>>(async () => {});
  const onSave = vi.fn();
  const onClose = vi.fn();
  const popup = (
    nextSettings: PRFeedbackDraftSettings,
    nextAgentDraft: PlanningReviewDraft | null,
    nextAgentLoading: boolean,
  ) => (
    <PRFeedbackSettingsPopup
      settings={nextSettings}
      automationGraph={automationGraph}
      agent={
        withAgent
          ? {
              draft: nextAgentDraft ?? undefined,
              isLoading: nextAgentLoading,
              organizationId: "org-1",
              onSave: onAgentSave,
            }
          : undefined
      }
      onSave={onSave}
      onClose={onClose}
      initialTab={initialTab}
      fixed={false}
    />
  );
  const { rerender } = render(popup(settings, agentDraft, agentLoading), {
    wrapper: ({ children }) => (
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <MemoryRouter initialEntries={[initialPath]}>
          <FactorySettingsLayoutContext.Provider
            value={{
              organizationId: "org-1",
              factoryId: "factory-1",
              factory: { configurationSource: { enabled: yamlManaged } },
            }}
          >
            {children}
          </FactorySettingsLayoutContext.Provider>
          {probe}
        </MemoryRouter>
      </QueryClientProvider>
    ),
  });
  return {
    onAgentSave,
    onSave,
    onClose,
    rerender: (nextSettings = settings, nextAgentDraft = agentDraft, nextAgentLoading = agentLoading) =>
      rerender(popup(nextSettings, nextAgentDraft, nextAgentLoading)),
  };
}
