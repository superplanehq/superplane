import { storybookHostedLlmModels } from "@/pages/home/__fixtures__/hostedLlmModels";
import type { FactoriesFixture } from "./factoryPageResponses";
import { ORGANIZATION_USERS, STORYBOOK_ME_USER_ID } from "./factoryPageIds";
import type { FactoriesRoute } from "./handlers";

const pattern = (suffix: string) => new RegExp(`^/api/v1/factories/([^/]+)/${suffix}$`);
const cursorSignInUrl = "https://example.com/cursor-sign-in";

function cursorSignInRequest(
  fixture: FactoriesFixture,
  connection: NonNullable<FactoriesFixture["cursorConnection"]>,
  action: string | undefined,
  attemptId: unknown,
) {
  const { available, status } = connection;
  if (action === ":cancel") {
    if (status !== "pending" || (attemptId && attemptId !== connection.attemptId)) return;
    fixture.cursorConnection = fixture.cursorConnectionBeforeSignIn ?? { available, status: "disconnected" };
    fixture.cursorConnectionBeforeSignIn = undefined;
    return;
  }
  if (!available || status === "pending" || status === "ready") return;
  fixture.cursorConnectionBeforeSignIn = status === "reconnect_required" ? connection : undefined;
  fixture.cursorConnection = {
    ...connection,
    status: "pending",
    attemptId: typeof attemptId === "string" ? attemptId : crypto.randomUUID(),
    loginUrl: cursorSignInUrl,
    attemptExpiresAt: new Date(Date.now() + 300_000).toISOString(),
  };
}

function cursorConnectionRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: /^\/api\/v1\/me\/cursor-connection(:cancel|:refresh-models)?$/,
    resolve: (match, method, body) => {
      fixture.cursorConnection ??= { available: false, status: "disconnected" };
      const connection = fixture.cursorConnection;
      if (method === "POST" && match[1] === ":refresh-models") {
        return { json: { status: "refreshed", observedAt: new Date().toISOString() } };
      }
      if (method === "GET" && fixture.cursorConnectionReadError) {
        return { status: 503, json: { message: "Could not load the Grok Build connection." } };
      }
      if (method === "DELETE") {
        fixture.cursorConnectionBeforeSignIn = undefined;
        fixture.cursorConnection = { available: connection.available, status: "disconnected" };
      } else if (method === "POST") {
        cursorSignInRequest(fixture, connection, match[1], body?.attemptId);
      }
      const usage = fixture.cursorConnection.status === "ready" ? fixture.cursorUsage : undefined;
      return { json: { connection: { ...fixture.cursorConnection, usage } } };
    },
  };
}

function stringIds(value: unknown): string[] {
  if (!Array.isArray(value)) return [];
  return value.filter((id): id is string => typeof id === "string");
}

function catalogIds(fixture: FactoriesFixture, provider: string, source: string) {
  if (source === "subscription" && provider === "cursor")
    return fixture.cursorConnection?.status === "ready" ? ["auto", "composer-2"] : [];
  if (source === "subscription") return fixture.codexConnection?.availableModels ?? [];
  if (source === "byok" && fixture.byokCandidatesByProvider?.[provider])
    return fixture.byokCandidatesByProvider[provider];
  return storybookHostedLlmModels(provider).models.map((model) => model.id);
}

function policyResponse(fixture: FactoriesFixture, key: string, catalog: string[]) {
  const policy = fixture.workspaceModelPolicies?.[key];
  const inheritParent = policy?.inheritParent ?? true;
  const configuredModels = policy?.configuredModels ?? [];
  const selected = inheritParent ? catalog : catalog.filter((id) => configuredModels.includes(id));
  const models = (ids: string[]) => ids.map((id) => ({ id, name: id }));
  return {
    json: {
      parent: models(catalog),
      selected: models(selected),
      configuredModels: models(configuredModels),
      inheritParent,
    },
  };
}

function workspaceModelPolicyRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: pattern("llm-models"),
    resolve: (match, method, body, url) => {
      if (fixture.workspaceModelPolicyError)
        return { status: 503, json: { message: fixture.workspaceModelPolicyError } };
      const provider = url.searchParams.get("provider") || String(body?.provider ?? "");
      const source = url.searchParams.get("fundingSource") || String(body?.fundingSource ?? "hosted");
      const key = `${match[1]}:${source}:${provider}`;
      fixture.workspaceModelPolicies ??= {};
      if (method === "PUT")
        fixture.workspaceModelPolicies[key] = {
          inheritParent:
            typeof body?.inheritParent === "boolean" ? body.inheritParent : stringIds(body?.allowedModels).length === 0,
          configuredModels: stringIds(body?.allowedModels),
        };
      return policyResponse(fixture, key, catalogIds(fixture, provider, source));
    },
  };
}

function personalConnectionRoutes(fixture: FactoriesFixture): FactoriesRoute[] {
  return [
    {
      pattern: pattern("owner-eligibility"),
      resolve: (match, _method, _body, url) => {
        const factory = fixture.factories.find((entry) => entry.id === match[1]);
        const provider =
          url.searchParams.get("prospectiveSubscriptionProvider") ?? factory?.onboarding?.subscriptionProvider;
        if (provider === "cursor") {
          return {
            json: {
              subscription: true,
              ownershipChangeAllowed: true,
              members: [
                { userId: STORYBOOK_ME_USER_ID, eligible: fixture.cursorConnection?.status === "ready" },
                ...(fixture.cursorMembers ?? [])
                  .filter((member) => member.userId !== STORYBOOK_ME_USER_ID)
                  .map(({ userId }) => ({ userId, eligible: true })),
              ],
              affectedAutomations: (fixture.appsByFactoryId[match[1]] ?? []).map((app) => app.name),
            },
          };
        }
        return {
          json: {
            subscription: true,
            ownershipChangeAllowed: true,
            members: [
              ...new Set([
                ...ORGANIZATION_USERS.map((user) => user.id),
                ...(fixture.codexMembers ?? []).flatMap((member) => (member.userId ? [member.userId] : [])),
              ]),
            ].map((userId) => ({
              userId,
              eligible:
                (userId === STORYBOOK_ME_USER_ID && fixture.codexConnection?.status === "ready") ||
                (fixture.codexMembers ?? []).some((member) => member.userId === userId),
            })),
          },
        };
      },
    },
    {
      pattern: /\/api\/v1\/me\/claude-connection$/,
      resolve: () => ({ json: { connection: { eligible: true, status: "disconnected" } } }),
    },
    {
      pattern: /\/api\/v1\/me\/codex-connection$/,
      resolve: (_match, method, body) => {
        fixture.codexConnection ??= { eligible: true, status: "disconnected" };
        if (method === "DELETE") fixture.codexConnection = { eligible: true, status: "disconnected" };
        if (method === "POST" && body?.refreshCatalog !== true)
          fixture.codexConnection = {
            eligible: true,
            status: "pending",
            verificationUrl: "https://auth.openai.com/codex/device",
            verificationCode: "ABCD-1234",
          };
        return { json: { connection: fixture.codexConnection } };
      },
    },
    {
      pattern: /\/api\/v1\/me\/codex-connection:cancel$/,
      resolve: () => {
        fixture.codexConnection = { eligible: true, status: "disconnected" };
        return { json: { connection: fixture.codexConnection } };
      },
    },
  ];
}

function harnessForSource(source: string) {
  if (source === "cursor-subscription") return "AGENT_HARNESS_CURSOR" as const;
  if (source === "hosted") return "AGENT_HARNESS_SUPERPLANE" as const;
  if (source === "openai" || source === "subscription") return "AGENT_HARNESS_CODEX" as const;
  return "AGENT_HARNESS_CLAUDE_CODE" as const;
}

function subscriptionProvider(source: string) {
  if (source === "cursor-subscription") return "cursor";
  if (source === "claude-subscription") return "claude";
  return undefined;
}

function modelSourceRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: pattern("model-source"),
    resolve: (match, _method, body) => {
      const factory = fixture.factories.find((entry) => entry.id === match[1]);
      if (!factory) return { status: 404, json: {} };
      const source = String(body?.source ?? "hosted");
      const subscription =
        source === "subscription" || source === "claude-subscription" || source === "cursor-subscription";
      const ownKey = source !== "hosted" && !subscription;
      factory.onboarding = {
        ...factory.onboarding,
        codexSubscription: subscription,
        subscriptionProvider: subscriptionProvider(source),
        codexDefaultOwnerId: subscription
          ? String(body?.defaultOwnerId ?? "")
          : factory.onboarding?.codexDefaultOwnerId,
        agentHarness: harnessForSource(source),
        agentIntegrationId: ownKey ? `int-${source}` : undefined,
      };
      if (ownKey) fixture.byokConnectedProviders = [...new Set([...(fixture.byokConnectedProviders ?? []), source])];
      return { json: { factory } };
    },
  };
}

export function factoryModelSettingsRoutes(fixture: FactoriesFixture): FactoriesRoute[] {
  return [
    {
      pattern: pattern("cursor-usage"),
      resolve: () => ({ json: { members: fixture.cursorMembers ?? [] } }),
    },
    {
      pattern: pattern("codex-usage"),
      resolve: () =>
        fixture.codexMembersError
          ? { status: 503, json: { message: "Could not load connected ChatGPT members." } }
          : { json: { members: fixture.codexMembers ?? [] } },
    },
    workspaceModelPolicyRoute(fixture),
    ...personalConnectionRoutes(fixture),
    cursorConnectionRoute(fixture),
    {
      pattern: /^\/api\/v1\/me\/cursor-usage$/,
      resolve: () => ({ json: fixture.cursorUsage ?? {} }),
    },
    modelSourceRoute(fixture),
  ];
}
