import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "bun:test";
import type { ReactNode } from "react";
import type { FactoriesFactoryAppTemplateAgent, FactoriesFactoryOnboarding } from "@/api-client";

const { organizationsListIntegrations } = vi.hoisted(() => ({ organizationsListIntegrations: vi.fn() }));
vi.mock("@/api-client/sdk.gen", () => ({ organizationsListIntegrations }));

import { useCustomAutomationEditorAgent } from "./useCustomAutomationEditorAgent";
import { integrationKeys } from "./useIntegrations";

const organizationId = "org-1";
const connectionsKey = integrationKeys.connected(organizationId);
const hostedOnboarding = { agentHarness: "AGENT_HARNESS_SUPERPLANE" } as const;
const hostedAgent = { component: "runnerSuperPlane" };
const subscriptionAgent = { component: "runnerCodex", credentialSource: "subscription" };
const integrationAgent = {
  component: "runnerOpenRouter",
  credentialSource: "integration",
  credentialIntegrationName: "team-provider",
};

type EditorProps = {
  onboarding?: FactoriesFactoryOnboarding;
  automationId?: string;
  saved?: FactoriesFactoryAppTemplateAgent;
};

function renderEditor(initialProps: EditorProps) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const editor = renderHook(
    ({ onboarding, automationId, saved }: EditorProps) =>
      useCustomAutomationEditorAgent(organizationId, onboarding, automationId, saved),
    {
      initialProps,
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      ),
    },
  );
  return { ...editor, client };
}

beforeEach(() => {
  organizationsListIntegrations.mockReset();
  organizationsListIntegrations.mockResolvedValue({ data: { integrations: [] } });
});

it.each<{ scenario: string; props: EditorProps; agent?: FactoriesFactoryAppTemplateAgent; ready: boolean }>([
  {
    scenario: "an existing automation with non-integration credentials",
    props: {
      automationId: "automation-1",
      saved: { component: "runnerOpenRouter" },
      onboarding: { agentHarness: "AGENT_HARNESS_CLAUDE_CODE" },
    },
    agent: { component: "runnerOpenRouter" },
    ready: true,
  },
  {
    scenario: "an existing automation with no saved agent",
    props: { automationId: "automation-1", onboarding: hostedOnboarding },
    ready: false,
  },
  { scenario: "a new automation without onboarding", props: {}, ready: false },
  {
    scenario: "a new automation with subscription onboarding",
    props: { onboarding: { codexSubscription: true, agentIntegrationId: "provider-1" } },
    agent: subscriptionAgent,
    ready: true,
  },
  {
    scenario: "a new automation with Claude subscription onboarding",
    props: { onboarding: { codexSubscription: true, subscriptionProvider: "claude" } },
    agent: { component: "runnerClaudeCode", credentialSource: "subscription" },
    ready: true,
  },
  {
    scenario: "a new automation with Cursor subscription onboarding",
    props: { onboarding: { codexSubscription: true, subscriptionProvider: "cursor" } },
    agent: { component: "runnerCursor", credentialSource: "subscription" },
    ready: true,
  },
  {
    scenario: "a new hosted automation without an integration ID",
    props: { automationId: "", onboarding: hostedOnboarding, saved: integrationAgent },
    agent: hostedAgent,
    ready: true,
  },
])("does not request connections for $scenario", ({ props, agent, ready }) => {
  const { result } = renderEditor(props);

  expect(organizationsListIntegrations).not.toHaveBeenCalled();
  expect(result.current).toMatchObject({ agent, customProvider: false, ready });
});

it.each<FactoriesFactoryOnboarding>([
  { ...hostedOnboarding, agentIntegrationId: "provider-1" },
  { agentHarness: "AGENT_HARNESS_CLAUDE_CODE" },
  {},
])("waits for connections before resolving a new automation with onboarding %j", async (onboarding) => {
  const { result } = renderEditor({ onboarding });

  expect(result.current).toEqual({ agent: undefined, customProvider: false, ready: false });
  expect(organizationsListIntegrations).toHaveBeenCalledTimes(1);
  await waitFor(() => expect(result.current).toEqual({ agent: hostedAgent, customProvider: false, ready: true }));
});

it("keeps a new hosted automation with an integration ID unready when connections fail", async () => {
  organizationsListIntegrations.mockRejectedValueOnce(new Error("Connections unavailable"));
  const { result, client } = renderEditor({ onboarding: { ...hostedOnboarding, agentIntegrationId: "provider-1" } });

  await waitFor(() => expect(client.getQueryState(connectionsKey)?.status).toBe("error"));
  expect(result.current).toEqual({ agent: undefined, customProvider: false, ready: false });
});

it("requires a matching connection and a successful query for an existing integration-backed OpenRouter agent", async () => {
  const { result, rerender, client } = renderEditor({ onboarding: hostedOnboarding });
  expect(result.current.ready).toBe(true);

  rerender({ automationId: "automation-1", saved: integrationAgent });
  const unready = { agent: integrationAgent, customProvider: false, ready: false };
  expect(result.current).toEqual(unready);
  await waitFor(() => expect(client.getQueryState(connectionsKey)?.status).toBe("success"));
  expect(result.current).toEqual(unready);

  organizationsListIntegrations.mockResolvedValueOnce({
    data: { integrations: [{ metadata: { name: "team-provider", integrationName: "customLlm" } }] },
  });
  await act(() => client.refetchQueries({ queryKey: connectionsKey }));
  await waitFor(() => expect(result.current).toEqual({ agent: integrationAgent, customProvider: true, ready: true }));

  organizationsListIntegrations.mockRejectedValueOnce(new Error("Connections unavailable"));
  await act(() => client.refetchQueries({ queryKey: connectionsKey }));
  await waitFor(() => expect(result.current).toEqual({ agent: integrationAgent, customProvider: true, ready: false }));

  rerender({ onboarding: hostedOnboarding });
  expect(result.current).toEqual({ agent: hostedAgent, customProvider: false, ready: true });
});
