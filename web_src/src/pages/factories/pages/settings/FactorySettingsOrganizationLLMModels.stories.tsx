import { userEvent, within } from "storybook/test";
import type { Meta, StoryObj } from "@storybook/react-vite";

import type { FactoriesCodexUsageLimit, FactoriesFactoryCodexConnection } from "@/api-client";
import { PermissionsContext } from "@/contexts/permissionsContextState";
import { usePermissions } from "@/contexts/usePermissions";
import { FEATURE_CURSOR, FEATURE_ORGANIZATION_BYOK } from "@/lib/experimentalFeatures";

import { FactoriesHarness } from "../../__fixtures__/FactoriesHarness";
import { ORGANIZATION_USERS, STORYBOOK_ME_USER_ID, daysFromNow, minutesAgo } from "../../__fixtures__/factoryPageIds";
import {
  defaultFactoriesFixture,
  PRIMARY_FACTORY_KEY,
  REFUND_FACTORY,
  type FactoriesFixture,
} from "../../__fixtures__/factoryPageResponses";
import { FactorySettingsLayout } from "./FactorySettingsLayout";
import { FactorySettingsOrganizationLLMModelsPage } from "./FactorySettingsOrganizationLLMModelsPage";

const meta = {
  title: "Factories/Pages/Settings/Models",
  component: FactorySettingsLayout,
  parameters: { layout: "fullscreen" },
} satisfies Meta<typeof FactorySettingsLayout>;
export default meta;
type Story = StoryObj<typeof meta>;
const modelsPath = `workspaces/${PRIMARY_FACTORY_KEY}/settings/workspace/models`;
const features = [FEATURE_ORGANIZATION_BYOK];
const OPENROUTER_CANDIDATES = [
  "anthropic/claude-sonnet-4-6",
  "anthropic/claude-opus-4-6",
  "openai/gpt-5",
  "google/gemini-2.5-pro",
  "moonshotai/kimi-k2.6",
  "deepseek/deepseek-chat",
  "qwen/qwen3-coder",
  "meta-llama/llama-4-maverick",
];

function fixture(
  source: "hosted" | "byok" | "subscription",
  overrides: Partial<FactoriesFixture> = {},
): FactoriesFixture {
  return {
    ...defaultFactoriesFixture,
    factories: defaultFactoriesFixture.factories.map((factory) => ({
      ...factory,
      onboarding: {
        ...factory.onboarding,
        agentHarness:
          source === "hosted"
            ? "AGENT_HARNESS_SUPERPLANE"
            : source === "subscription"
              ? "AGENT_HARNESS_CODEX"
              : "AGENT_HARNESS_CLAUDE_CODE",
        codexSubscription: source === "subscription",
        agentIntegrationId: source === "byok" ? "int-openrouter" : undefined,
      },
    })),
    byokConnectedProviders: source === "byok" ? ["openrouter"] : [],
    byokCandidatesByProvider: { openrouter: OPENROUTER_CANDIDATES },
    codexConnection: {
      id: "personal-connection",
      status: "ready",
      eligible: true,
      accountLabel: "ada@example.com",
      availableModels: ["gpt-5.4", "gpt-5.3-codex"],
    },
    codexMembers: [
      {
        userId: "ada",
        displayName: "Ada Lovelace",
        email: "ada@example.com",
        observedAt: new Date().toISOString(),
        limits: [
          {
            limitId: "codex",
            limitName: "Codex",
            planType: "Plus",
            primary: {
              usedPercent: 25,
              windowDurationMins: "300",
              resetsAt: new Date(Date.now() + 3600000).toISOString(),
            },
            secondary: {
              usedPercent: 40,
              windowDurationMins: "10080",
              resetsAt: new Date(Date.now() + 86400000 * 4).toISOString(),
            },
          },
        ],
      },
      {
        userId: "grace",
        displayName: "Grace Hopper",
        email: "grace@example.com",
        observedAt: new Date().toISOString(),
        limits: [
          {
            limitId: "codex",
            limitName: "Codex",
            planType: "Pro",
            primary: {
              usedPercent: 10,
              windowDurationMins: "300",
              resetsAt: new Date(Date.now() + 7200000).toISOString(),
            },
            secondary: {
              usedPercent: 20,
              windowDurationMins: "10080",
              resetsAt: new Date(Date.now() + 86400000 * 6).toISOString(),
            },
          },
        ],
      },
    ],
    ...overrides,
  };
}
function policy(source: string, provider: string, ids: string[]) {
  return { [`${REFUND_FACTORY.id}:${source}:${provider}`]: { inheritParent: false, configuredModels: ids } };
}
const renderFixture = (state: FactoriesFixture) => (
  <FactoriesHarness pathSuffix={modelsPath} experimentalFeatures={features} factoriesFixture={state} />
);

export const NoProviders: Story = { render: () => renderFixture(fixture("byok", { byokConnectedProviders: [] })) };
export const HostedSelection: Story = {
  name: "SuperPlane workspace selection",
  render: () =>
    renderFixture(fixture("hosted", { workspaceModelPolicies: policy("hosted", "anthropic", ["claude-sonnet-4-6"]) })),
};
export const EmptyHostedSelection: Story = {
  name: "No SuperPlane models selected",
  render: () =>
    renderFixture(
      fixture("hosted", {
        workspaceModelPolicies: {
          ...policy("hosted", "anthropic", []),
          ...policy("hosted", "openai", []),
          ...policy("hosted", "openrouter", []),
        },
      }),
    ),
};
export const OpenRouterOnly: Story = {
  name: "OpenRouter connected",
  render: () =>
    renderFixture(
      fixture("byok", { workspaceModelPolicies: policy("byok", "openrouter", ["anthropic/claude-sonnet-4-6"]) }),
    ),
};
export const AllConnected: Story = {
  name: "Provider switching",
  render: () => renderFixture(fixture("byok", { byokConnectedProviders: ["anthropic", "openai", "openrouter"] })),
};
export const CursorSubscription: Story = {
  name: "Grok Build subscription",
  render: () => renderCursorSubscription(true),
};

export const CursorSubscriptionDisconnectedAdmin: Story = {
  name: "Grok Build subscription with a disconnected admin",
  render: () => renderCursorSubscription(false),
};

function renderCursorSubscription(viewerConnected: boolean) {
  const cursorUsage = { grokModelsUsedPercent: 25, otherModelsUsedPercent: 10, planPeriodEnd: daysFromNow(12) };
  const connectedMembers = ORGANIZATION_USERS.filter(({ id }) => viewerConnected || id !== STORYBOOK_ME_USER_ID);
  const state = fixture("subscription", {
    cursorConnection: { status: viewerConnected ? "ready" : "disconnected", available: true },
    workspaceCursorCatalogIds: ["auto", "composer-2"],
    cursorUsage,
    cursorMembers: connectedMembers.map(({ id, name, email }, index) => ({
      userId: id,
      displayName: name,
      email,
      ...(index < 3 && {
        ...cursorUsage,
        grokModelsUsedPercent: 25 * (index + 1),
        observedAt: minutesAgo(index + 1),
      }),
    })),
  });
  state.factories = state.factories.map((factory) => ({
    ...factory,
    onboarding: {
      ...factory.onboarding,
      agentHarness: "AGENT_HARNESS_CURSOR",
      subscriptionProvider: "cursor",
      codexDefaultOwnerId: viewerConnected ? STORYBOOK_ME_USER_ID : connectedMembers[0]?.id,
    },
  }));
  return (
    <FactoriesHarness
      pathSuffix={modelsPath}
      experimentalFeatures={[...features, FEATURE_CURSOR]}
      factoriesFixture={state}
    />
  );
}

export const Subscription: Story = {
  render: () =>
    renderFixture(fixture("subscription", { workspaceModelPolicies: policy("subscription", "openai", ["gpt-5.4"]) })),
};
const fiveHourWindow = {
  usedPercent: 19,
  windowDurationMins: "300",
  resetsAt: new Date(Date.now() + 3600000).toISOString(),
};
const weeklyWindow = {
  usedPercent: 67,
  windowDurationMins: "10080",
  resetsAt: new Date(Date.now() + 86400000 * 4).toISOString(),
};

function renderSubscriptionUsage(limits: FactoriesCodexUsageLimit[]) {
  return renderFixture(
    fixture("subscription", {
      codexMembers: [
        {
          userId: "ada",
          displayName: "Ada Lovelace",
          email: "ada@example.com",
          observedAt: new Date().toISOString(),
          limits,
        },
      ],
    }),
  );
}

export const FiveHourLimit: Story = {
  render: () => renderSubscriptionUsage([{ limitId: "codex", primary: fiveHourWindow }]),
};
export const FiveHourAndWeeklyLimits: Story = {
  render: () => renderSubscriptionUsage([{ limitId: "codex", primary: fiveHourWindow, secondary: weeklyWindow }]),
};
export const MonthlyLimit: Story = {
  render: () =>
    renderSubscriptionUsage([
      {
        limitId: "codex",
        primary: {
          usedPercent: 35,
          windowDurationMins: "43200",
          resetsAt: new Date(Date.now() + 86400000 * 20).toISOString(),
        },
      },
    ]),
};
export const FiveHourWeeklyAndCredits: Story = {
  name: "5-hour and 7-day limits with available credits",
  render: () =>
    renderSubscriptionUsage([
      {
        limitId: "codex",
        limitName: "Codex",
        primary: fiveHourWindow,
        secondary: weeklyWindow,
        credits: { hasCredits: true, balance: "4712" },
      },
    ]),
};
export const MonthlyCredits: Story = {
  render: () =>
    renderSubscriptionUsage([
      {
        limitId: "codex",
        planType: "Business",
        primary: fiveHourWindow,
        secondary: weeklyWindow,
        credits: { hasCredits: true, unlimited: false },
        individualLimit: {
          limit: "5000",
          used: "288.32",
          remainingPercent: 94,
          resetsAt: new Date(Date.now() + 86400000 * 20).toISOString(),
        },
      },
    ]),
};
export const ExhaustedCredits: Story = {
  render: () =>
    renderSubscriptionUsage([
      {
        limitId: "codex",
        primary: { ...fiveHourWindow, usedPercent: 100 },
        secondary: { ...weeklyWindow, usedPercent: 100 },
        credits: { hasCredits: false, balance: "0" },
      },
    ]),
};
export const UnlimitedCredits: Story = {
  render: () =>
    renderSubscriptionUsage([
      {
        limitId: "codex",
        primary: fiveHourWindow,
        secondary: weeklyWindow,
        credits: { hasCredits: true, unlimited: true },
      },
    ]),
};
export const CreditsOnly: Story = {
  render: () => renderSubscriptionUsage([{ limitId: "codex", credits: { hasCredits: true, balance: "4712" } }]),
};
export const CreditBalanceUnavailable: Story = {
  render: () => renderSubscriptionUsage([{ limitId: "codex", credits: { hasCredits: true } }]),
};

export const UnavailableSubscriptionModels: Story = {
  render: () =>
    renderFixture(
      fixture("subscription", {
        workspaceModelPolicies: policy("subscription", "openai", [
          "gpt-5.4",
          "gpt-native-model-with-a-long-identifier-unavailable-to-the-current-editor",
        ]),
      }),
    ),
};
export const RoundRobin: Story = {
  render: () => {
    const state = fixture("subscription");
    state.factories = state.factories.map((factory) => ({
      ...factory,
      onboarding: {
        ...factory.onboarding,
        codexAssignmentMode: "round_robin",
        codexAssignmentMemberIds: ["ada", "grace", "disconnected-member"],
      },
    }));
    return renderFixture(state);
  },
};
export const NoConnectedMembers: Story = {
  render: () => renderFixture(fixture("subscription", { codexMembers: [] })),
};
export const MemberUsageUnavailable: Story = {
  render: () =>
    renderFixture(
      fixture("subscription", {
        codexMembers: [{ userId: "ada", displayName: "Ada Lovelace", email: "ada@example.com" }],
      }),
    ),
};
export const ConnectedMembersError: Story = {
  render: () => renderFixture(fixture("subscription", { codexMembersError: true })),
};
export const ConnectedMembersLoading: Story = {
  render: () => renderFixture(fixture("subscription", { codexMembersDelayMs: 30000 })),
};
export const CatalogError: Story = {
  render: () =>
    renderFixture(fixture("hosted", { workspaceModelPolicyError: "The model catalog is unavailable. Try again." })),
};
function ReadOnlyModels() {
  const permissions = usePermissions();
  return (
    <PermissionsContext.Provider
      value={{
        ...permissions,
        canAct: (resource, action) => action === "read" && permissions.canAct(resource, action),
      }}
    >
      <FactorySettingsOrganizationLLMModelsPage />
    </PermissionsContext.Provider>
  );
}
export const ReadOnly: Story = {
  render: () => (
    <FactoriesHarness
      pathSuffix={modelsPath}
      experimentalFeatures={features}
      factoriesFixture={fixture("hosted")}
      pageOverrides={{ llmModels: ReadOnlyModels }}
    />
  ),
};
export const EmptySubscriptionCatalog: Story = {
  render: () =>
    renderFixture(
      fixture("subscription", {
        codexConnection: { eligible: true, status: "disconnected" } satisfies FactoriesFactoryCodexConnection,
      }),
    ),
};

export const Loading: Story = {
  render: () => renderFixture(fixture("hosted", { workspaceModelPolicyDelayMs: { GET: 30000 } })),
};
export const PendingSave: Story = {
  render: () =>
    renderFixture(
      fixture("byok", {
        workspaceModelPolicies: policy("byok", "openrouter", ["anthropic/claude-sonnet-4-6"]),
        workspaceModelPolicyDelayMs: { PUT: 8000 },
      }),
    ),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await userEvent.click(await canvas.findByRole("button", { name: "Select all" }));
    await userEvent.click(canvas.getByRole("button", { name: "Save models" }));
  },
};
export const EmptySearch: Story = {
  render: () => renderFixture(fixture("byok")),
  play: async ({ canvasElement }) => {
    await userEvent.type(
      await within(canvasElement).findByRole("searchbox", { name: "Search OpenRouter models" }),
      "no-matching-model",
    );
  },
};
