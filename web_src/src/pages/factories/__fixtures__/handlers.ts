import { orderedLineBoardStages } from "../lib/lineBoardStages";
import { dump } from "js-yaml";
import { factoryModelSettingsRoutes } from "./factoryModelSettingsHandlers";
import { organizationFleetRoutes } from "./organizationFleetHandlers";
import {
  ACTIVE_BILLING_PERIOD_ENDS_AT,
  ACTIVE_TRIAL_ENDS_AT,
  BUSINESS_ORGANIZATION_BILLING,
  EMPTY_USAGE_REPORT,
  TEAM_ORGANIZATION_BILLING,
} from "./usageReportFixtures";
import { THIRTY_DAYS_AGO } from "./factoryPageIds";
import { DEFAULT_ORG_SPENDING_REPORT } from "./spendingReportFixtures";
import { EMPTY_FACTORY_VELOCITY, paginateVelocityPeople } from "./velocityReportFixtures";
import { factoryIntakeRoutes } from "./factoryIntakeHandlers";
import { factoryPlanningSessionRoutes } from "./factoryPlanningSessionHandlers";
import { factoryPRFeedbackRoutes } from "./factoryPRFeedbackHandlers";
import {
  defaultFactoriesFixture,
  ORGANIZATION_USERS,
  STORYBOOK_ME_USER_EMAIL,
  STORYBOOK_ME_USER_ID,
  STORYBOOK_ME_USER_NAME,
  toStorybookOrganizationUser,
  type FactoriesFixture,
} from "./factoryPageResponses";
import {
  DEFAULT_ARTIFACTS_BY_ORDER_ID,
  DEFAULT_EVENTS_BY_ORDER_ID,
  DEFAULT_PULL_REQUESTS_BY_ORDER_ID,
} from "./factoryPageEventFixtures";
import { DEFAULT_CHECKS_BY_ORDER_ID } from "./workOrderCheckFixtures";
import type {
  FactoriesFactory,
  FactoriesConfigureFactoryConfigurationSourceBody,
  FactoriesOpenFactoryConfigurationPullRequestBody,
  FactoriesFactoryAgentResource,
  FactoriesFactoryLine,
  FactoriesFactoryMcpClient,
  FactoriesFactoryOnboarding,
  FactoriesFactoryPullRequest,
  FactoriesUpdateFactoryOnboardingBody,
  FactoriesWorkOrder,
  FactoriesWorkOrderEvent,
  FactoriesWorkOrderLineDispatch,
  FactoriesWorkOrderRunUsageRow,
  MeDescribeVcsProviderOnboardingResponse,
  OrganizationsPreviewSeatPurchaseResponse,
  OrganizationsPurchaseSeatsResponse,
} from "@/api-client";
import { HOSTED_LLM_PROVIDERS } from "@/lib/hostedLLMModels";
import { defaultNotificationSettings } from "@/lib/notificationSettings";
import { buildStorybookMeUser, fixtureResponse, type FixtureResult } from "@/pages/home/__fixtures__/handlers";
import { storybookHostedLlmModels, storybookSelectableLlmModels } from "@/pages/home/__fixtures__/hostedLlmModels";
import { automationNameForLineStep } from "../lib/factoryLineFormShared";
import {
  formatUsageCsvDollarsFromMicros,
  usageSpendMicros,
  usageTokenSpendMicros,
  usageVmSpendMicros,
} from "../lib/workOrderUsage";
import { isValidWorkspaceKey, suggestWorkspaceKeyFromName, WORKSPACE_KEY_MAX_LENGTH } from "../lib/workspaceKey";
import { metricsForLine } from "../pages/lineListMetricsMockData";

export type { FactoriesFixture };

const re = (pattern: string): RegExp => new RegExp(`^${pattern}$`);

/**
 * When each workspace last had its velocity synced in this session.
 *
 * The real sync runs in a background worker and the page waits for the stored
 * sync time to move, so the fixtures record the time a sync was asked for.
 * Without it the page would wait for a sync that never reports back.
 */
const velocitySyncedAt = new Map<string, string>();

function velocitySynced(factoryId: string): void {
  velocitySyncedAt.set(factoryId, new Date().toISOString());
}

export interface FactoriesRoute {
  pattern: RegExp;
  resolve: (match: RegExpExecArray, method: string, body: Record<string, unknown> | null, url: URL) => FixtureResult;
}

interface RequestBody {
  name?: unknown;
  title?: unknown;
  description?: unknown;
  key?: unknown;
  hostedSpendBudgetCents?: unknown;
  clearHostedSpendBudget?: unknown;
  publicBadgeEnabled?: unknown;
  publicBadgeShowCost?: unknown;
  assigneeIds?: unknown;
  assignee_ids?: unknown;
  lineName?: unknown;
  line_name?: unknown;
  startStepIndex?: unknown;
  start_step_index?: unknown;
  replaceActive?: unknown;
  replace_active?: unknown;
  model?: unknown;
  result?: unknown;
  state?: unknown;
  closePullRequests?: unknown;
  clearArtifacts?: unknown;
  steps?: unknown;
  body?: unknown;
}

function stringOrEmpty(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function stringArrayOrEmpty(value: unknown): string[] {
  return Array.isArray(value) ? value.filter((entry): entry is string => typeof entry === "string") : [];
}

function findUsersByIds(ids: string[]) {
  const byId = new Map(ORGANIZATION_USERS.map((user) => [user.id, user]));
  return ids
    .map((id) => byId.get(id))
    .filter((user): user is (typeof ORGANIZATION_USERS)[number] => Boolean(user))
    .map((user) => ({ id: user.id, name: user.name }));
}

function ensureFactoryWorkOrders(fixture: FactoriesFixture, factoryId: string): FactoriesWorkOrder[] {
  const existing = fixture.workOrdersByFactoryId[factoryId];
  if (existing) {
    return existing;
  }
  const created: FactoriesWorkOrder[] = [];
  fixture.workOrdersByFactoryId[factoryId] = created;
  return created;
}

function takenFactoryKeys(factories: FactoriesFactory[]): Set<string> {
  return new Set(factories.map((factory) => factory.key).filter((key): key is string => Boolean(key)));
}

function unusedFactoryUrlId(factories: FactoriesFactory[]): string {
  const taken = new Set(factories.map((factory) => factory.urlId).filter((id): id is string => Boolean(id)));
  const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789";
  for (let attempt = 0; attempt < 32; attempt += 1) {
    let candidate = "";
    for (let i = 0; i < 8; i += 1) {
      candidate += alphabet[Math.floor(Math.random() * alphabet.length)] ?? "a";
    }
    if (!taken.has(candidate)) {
      return candidate;
    }
  }
  return "zzzzzzzz";
}

/** Same letter-only keys the live API derives when the client omits `key`. */
function unusedFactoryKey(factories: FactoriesFactory[], name: string, requestedKey: string): string {
  const taken = takenFactoryKeys(factories);
  const seed = isValidWorkspaceKey(requestedKey) ? requestedKey : suggestWorkspaceKeyFromName(name) || "WS";
  if (!taken.has(seed)) {
    return seed;
  }

  const prefix = seed.slice(0, WORKSPACE_KEY_MAX_LENGTH - 1);
  for (let code = 65; code <= 90; code += 1) {
    const candidate = `${prefix}${String.fromCharCode(code)}`;
    if (!taken.has(candidate)) {
      return candidate;
    }
  }
  return `${prefix}Z`;
}

function factoriesCollectionRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/factories"),
    resolve: (_match, method, body) => {
      if (method !== "POST") {
        return { json: { factories: fixture.factories } };
      }
      const request = (body ?? {}) as RequestBody;
      const name = stringOrEmpty(request.name) || "New workspace";
      const created = {
        id: `storybook-factory-${fixture.factories.length + 1}`,
        name,
        key: unusedFactoryKey(fixture.factories, name, stringOrEmpty(request.key)),
        urlId: unusedFactoryUrlId(fixture.factories),
        description: stringOrEmpty(request.description),
        lines: [],
        onboarding: {},
      };
      fixture.factories.push(created);
      fixture.workOrdersByFactoryId[created.id] = [];
      fixture.appsByFactoryId[created.id] = [];
      return { json: { factory: created } };
    },
  };
}

function factoryWithLineMetrics(factory: FactoriesFactory): FactoriesFactory {
  return {
    ...factory,
    lines: (factory.lines ?? []).map((line) => {
      if (line.metrics) {
        return line;
      }
      const metrics = metricsForLine(line.id);
      if (!metrics) {
        return line;
      }
      return { ...line, metrics };
    }),
  };
}

const USAGE_HISTORY_CSV_HEADER = [
  "Date",
  "User",
  "Task",
  "Model",
  "Tokens",
  "Token price",
  "VM type",
  "Time",
  "VM price",
];

/**
 * Mirrors the real ExportFactoryWorkOrderRunUsage CSV shape closely enough
 * for tests: UTF-8 BOM, same header and column order, and empty (not "0" or
 * "—") cells for a band with nothing in it.
 */
function usageHistoryCsvBody(rows: FactoriesWorkOrderRunUsageRow[]): string {
  const lines = [USAGE_HISTORY_CSV_HEADER, ...rows.map(usageHistoryCsvRow)];
  return "﻿" + lines.map((line) => line.map(csvEscape).join(",")).join("\r\n") + "\r\n";
}

function usageHistoryCsvRow(row: FactoriesWorkOrderRunUsageRow): string[] {
  const totalTokens = Number(row.totalTokens ?? 0);
  const durationSeconds = Number(row.durationSeconds ?? 0);
  const hostedCostMicros = usageSpendMicros(row.hostedCostMicros, row.hostedCostCents);
  const byokCostMicros = usageSpendMicros(row.byokCostMicros, row.byokCostCents);
  const totalCostMicros = usageSpendMicros(row.costMicros, row.costCents);

  return [
    row.lastOccurredAt ? new Date(row.lastOccurredAt).toISOString() : "",
    row.userName || row.userEmail || "",
    row.workOrderKey ?? "",
    usageHistoryCsvModels(row.models, row.byokModels),
    totalTokens > 0 ? String(totalTokens) : "",
    formatUsageCsvDollarsFromMicros(usageTokenSpendMicros(hostedCostMicros, byokCostMicros)),
    (row.machineTypes ?? []).join(" · "),
    durationSeconds > 0 ? String(durationSeconds) : "",
    formatUsageCsvDollarsFromMicros(usageVmSpendMicros(totalCostMicros, hostedCostMicros, byokCostMicros)),
  ];
}

function usageHistoryCsvModels(models: string[] = [], byokModels: string[] = []): string {
  const hosted = models.join(" · ");
  if (byokModels.length === 0) {
    return hosted;
  }
  const byok = `${byokModels.join(" · ")} (your keys)`;
  return hosted ? `${hosted} · ${byok}` : byok;
}

function csvEscape(value: string): string {
  return /[",\r\n]/.test(value) ? `"${value.replace(/"/g, '""')}"` : value;
}

/**
 * The paginated table endpoint and its unbounded CSV export sibling, both
 * reading `usageHistoryByFactoryId`. Neither route filters by date; the real
 * export ignores its date window entirely, and the real table route's date
 * window is not worth reproducing in a fixture.
 */
function usageHistoryRoutes(fixture: FactoriesFixture): FactoriesRoute[] {
  return [
    {
      // Anchored before the plain "/usage-history" route below; only matters
      // if both would match, and the trailing ".csv" makes them mutually
      // exclusive.
      pattern: re("/api/v1/factories/([^/]+)/usage-history\\.csv"),
      resolve: (match) => {
        const rows = fixture.usageHistoryByFactoryId?.[match[1]] ?? [];
        const factory = fixture.factories.find((entry) => entry.id === match[1]);
        return {
          json: {
            csv: usageHistoryCsvBody(rows),
            filename: `${factory?.key ?? match[1]}-usage.csv`,
          },
        };
      },
    },
    {
      pattern: re("/api/v1/factories/([^/]+)/usage-history"),
      resolve: (match, _method, _body, url) => {
        const all = fixture.usageHistoryByFactoryId?.[match[1]] ?? [];
        const requestedLimit = Number(url.searchParams.get("limit") ?? 50);
        const limit = Number.isFinite(requestedLimit) && requestedLimit > 0 ? Math.min(100, requestedLimit) : 50;
        const requestedOffset = Number(url.searchParams.get("offset") ?? 0);
        const offset = Number.isFinite(requestedOffset) && requestedOffset > 0 ? requestedOffset : 0;
        return {
          json: {
            rows: all.slice(offset, offset + limit),
            totalCount: all.length,
          },
        };
      },
    },
  ];
}

function factoryAutomationRoutes(fixture: FactoriesFixture): FactoriesRoute[] {
  return [
    {
      pattern: re("/api/v1/factories/([^/]+)/automations/([^/:]+)"),
      resolve: (match, method) => {
        if (method !== "DELETE") {
          return { json: {} };
        }
        const factoryId = match[1];
        const automationId = match[2];
        fixture.appsByFactoryId[factoryId] = (fixture.appsByFactoryId[factoryId] ?? []).filter(
          (app) => app.id !== automationId,
        );
        return { json: {} };
      },
    },
    {
      pattern: re("/api/v1/factories/([^/]+)/automations"),
      resolve: (match, method, body, url) => {
        const factoryId = match[1];
        if (method === "POST") {
          const request = (body ?? {}) as { name?: string; columnKey?: string };
          const id = `app-custom-${(fixture.appsByFactoryId[factoryId] ?? []).length + 1}`;
          const automation = {
            id,
            name: request.name?.trim() || "Custom automation",
            columnKey: request.columnKey,
          };
          fixture.appsByFactoryId[factoryId] = [...(fixture.appsByFactoryId[factoryId] ?? []), automation];
          return { json: { automation } };
        }
        const skillName = url.searchParams.get("skillName");
        if (skillName) {
          if (fixture.failSkillUsage) return { status: 503, json: { message: "Usage unavailable" } };
          return { json: { automations: fixture.skillUsageByName?.[skillName] ?? [] } };
        }
        return { json: { automations: fixture.appsByFactoryId[factoryId] ?? [] } };
      },
    },
  ];
}

function applyFactoryPut(factory: FactoriesFactory, body: Record<string, unknown> | null) {
  const request = (body ?? {}) as RequestBody;
  if (typeof request.name === "string" && request.name.trim()) {
    factory.name = request.name.trim();
  }
  if (typeof request.description === "string") {
    factory.description = request.description;
  }
  if (request.clearHostedSpendBudget === true) {
    factory.hostedSpendBudgetCents = undefined;
  } else if (typeof request.hostedSpendBudgetCents === "number") {
    factory.hostedSpendBudgetCents = String(request.hostedSpendBudgetCents);
  } else if (typeof request.hostedSpendBudgetCents === "string" && request.hostedSpendBudgetCents.trim()) {
    factory.hostedSpendBudgetCents = request.hostedSpendBudgetCents;
  }
  if (typeof request.publicBadgeEnabled === "boolean") {
    factory.publicBadgeEnabled = request.publicBadgeEnabled;
    if (request.publicBadgeEnabled && !factory.publicBadgeToken) {
      factory.publicBadgeToken = "public-badge-token";
    }
  }
  if (typeof request.publicBadgeShowCost === "boolean") {
    factory.publicBadgeShowCost = request.publicBadgeShowCost;
  }
}

function factoryDetailRoutes(fixture: FactoriesFixture): FactoriesRoute[] {
  return [
    {
      pattern: re("/api/v1/factories/([^/]+)/stage-runs/summary"),
      resolve: () => ({ json: { stages: [] } }),
    },
    {
      pattern: re("/api/v1/factories/([^/]+)/stage-runs"),
      resolve: () => ({ json: { runs: [], totalCount: 0, automations: [] } }),
    },
    {
      pattern: re("/api/v1/factories/([^/]+)/stage-runs/([^/]+)"),
      resolve: () => ({ status: 404, json: { message: "No stage context was recorded for this fixture run." } }),
    },
    {
      pattern: re("/api/v1/factories/([^/]+)"),
      resolve: (match, method, body) => {
        const factoryId = match[1];
        const factoryIndex = fixture.factories.findIndex((entry) => entry.id === factoryId);
        const factory = factoryIndex >= 0 ? fixture.factories[factoryIndex] : undefined;

        if (method === "PUT") {
          if (!factory) return { json: {} };
          applyFactoryPut(factory, body);
          return { json: { factory: factoryWithLineMetrics(factory) } };
        }

        if (method === "DELETE") {
          if (factoryIndex < 0) return { json: {} };
          fixture.factories.splice(factoryIndex, 1);
          delete fixture.workOrdersByFactoryId[factoryId];
          delete fixture.appsByFactoryId[factoryId];
          return { json: {} };
        }

        return factory ? { json: { factory: factoryWithLineMetrics(factory) } } : { json: {} };
      },
    },
    factoryConfigurationPullRequestRoute(fixture),
    factoryConfigurationSourceRoute(fixture),
    ...factoryAutomationRoutes(fixture),
    ...factoryIntakeRoutes(fixture),
    ...factoryPlanningSessionRoutes(fixture),
    ...factoryPRFeedbackRoutes(fixture),
    ...factoryAgentResourceRoutes(fixture),
    ...factoryMCPClientRoutes(fixture),
    ...usageHistoryRoutes(fixture),
    {
      pattern: re("/api/v1/factories/([^/]+)/usage"),
      resolve: (match) => ({ json: fixture.usageByFactoryId?.[match[1]] ?? EMPTY_USAGE_REPORT }),
    },
    {
      pattern: re("/api/v1/factories/([^/]+)/velocity"),
      resolve: (match, _method, _body, url) => {
        const byPeriod = fixture.velocityByFactoryId?.[match[1]];
        const periodDays = Number(url.searchParams.get("periodDays") ?? 30);
        const report = byPeriod?.[periodDays] ?? byPeriod?.[30] ?? EMPTY_FACTORY_VELOCITY[30];
        const paged = paginateVelocityPeople(report, url);

        // The page follows peopleSyncedAt to know a sync finished, so a report
        // read after a sync must carry the newer time.
        const syncedAt = velocitySyncedAt.get(match[1]);
        if (!syncedAt) return { json: paged };
        return { json: { ...paged, peopleSyncedAt: syncedAt, peopleSyncPending: false } };
      },
    },
    {
      pattern: re("/api/v1/factories/([^/]+)/velocity/sync"),
      resolve: (match) => {
        velocitySynced(match[1]);
        return { json: { started: true } };
      },
    },
    {
      pattern: re("/api/v1/factories/([^/]+)/backlog/refresh"),
      resolve: () => ({ json: { archivedCount: 0, failedItemCount: 0, failedSourceCount: 0 } }),
    },
    {
      pattern: re("/api/v1/factories/([^/]+)/line-runner-models"),
      resolve: () => ({
        json: {
          models: [
            { id: "claude-sonnet-4-6", name: "claude-sonnet-4-6" },
            { id: "claude-opus-4-6", name: "claude-opus-4-6" },
          ],
          usesHostedFunding: true,
        },
      }),
    },
    ...factoryModelSettingsRoutes(fixture),
  ];
}

function factoryConfigurationPullRequestRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/factories/([^/]+)/configuration:openPullRequest"),
    resolve: (match, _method, body) => {
      const request = body as FactoriesOpenFactoryConfigurationPullRequestBody;
      if (!request.previewOnly) return { json: { url: "https://github.com/acme/payments/pull/7" } };
      const factory = fixture.factories.find((item) => item.id === match[1]);
      const line = factory?.lines?.find((item) => item.id === request.lineId);
      if (!line) return { status: 404, json: {} };
      const apps = fixture.appsByFactoryId[match[1]];
      const names = new Map(line.steps?.map((step, index) => [index, automationNameForLineStep(step, apps, index)]));
      const saved = orderedLineBoardStages(line, names);
      const file = (stages: NonNullable<typeof request.stageConfiguration>["stages"], previous = false) => ({
        path: ".superplane/main.yml",
        content: dump({
          apiVersion: "v2",
          kind: "Factory",
          name: factory?.name,
          stages: stages?.map((stage) => ({
            id: stage.key,
            name: stage.name,
            auto_advance: stage.autoAdvance ?? true,
            automations:
              request.stageConfiguration?.automationMoves
                ?.filter((move) => (previous ? move.sourceKey : move.destinationKey) === stage.key)
                .map((move) => ({ id: move.automationId })) ?? [],
          })),
        }),
      });
      return {
        json: {
          previewToken: "storybook",
          previous: [file(saved, true)],
          proposed: [file(request.stageConfiguration?.stages)],
        },
      };
    },
  };
}

function factoryConfigurationSourceRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/factories/([^/]+)/configuration/source(:sync|:disable)?"),
    resolve: (match, method, body) => {
      const factory = fixture.factories.find((entry) => entry.id === match[1]);
      if (!factory) return { status: 404, json: {} };
      const source = factory.configurationSource ?? { enabled: false, status: "disabled" };
      if (method === "PUT") {
        const request = (body ?? {}) as FactoriesConfigureFactoryConfigurationSourceBody;
        const repository = fixture.githubOnboarding?.repositories?.find(
          (entry) => entry.repositoryId === String(request.repositoryId),
        );
        factory.configurationSource = {
          ...source,
          enabled: true,
          status: "pending",
          source: {
            ...source.source,
            repositoryId: String(request.repositoryId),
            repository: repository?.fullName,
            installationId: repository?.installationId,
            branch: request.branch,
            manifestPath: request.manifestPath,
            lineId: request.lineId,
          },
        };
      }
      if (method === "POST" && match[2] === ":sync") factory.configurationSource = { ...source, status: "pending" };
      if (method === "POST" && match[2] === ":disable")
        factory.configurationSource = { ...source, enabled: false, status: "disabled" };
      return { json: { source: factory.configurationSource ?? source } };
    },
  };
}

function mergedOnboarding(
  current: FactoriesFactoryOnboarding | undefined,
  request: FactoriesUpdateFactoryOnboardingBody & Partial<FactoriesFactoryOnboarding>,
): FactoriesFactoryOnboarding {
  const next: FactoriesFactoryOnboarding = { ...current };
  if (request.vcsIntegrationId) next.vcsIntegrationId = request.vcsIntegrationId;
  applyAgentOnboarding(next, request);
  applyAssignmentOnboarding(next, request);
  if (request.appRepository) next.appRepository = request.appRepository;
  if (request.appRepositoryId) next.appRepositoryId = request.appRepositoryId;
  if (request.backlogRepository) next.backlogRepository = request.backlogRepository;
  if (request.backlogRepositoryId) next.backlogRepositoryId = request.backlogRepositoryId;
  if (request.defaultBranch) next.defaultBranch = request.defaultBranch;
  if (request.issuesSource) next.issuesSource = request.issuesSource;
  if (request.provisionedAppId) next.provisionedAppId = request.provisionedAppId;
  if (request.provisionedLineId) next.provisionedLineId = request.provisionedLineId;
  if (request.complete) next.completedAt = new Date().toISOString();
  return next;
}

function applyAgentOnboarding(next: FactoriesFactoryOnboarding, request: FactoriesUpdateFactoryOnboardingBody) {
  if (request.agentIntegrationId !== undefined) next.agentIntegrationId = request.agentIntegrationId;
  if (request.defaultOwnerId !== undefined) next.codexDefaultOwnerId = request.defaultOwnerId;
  if (request.agentHarness === undefined && request.codexSubscription === undefined) return;
  next.agentHarness = request.agentHarness ?? next.agentHarness;
  next.codexSubscription = request.codexSubscription ?? next.codexSubscription;
  next.subscriptionProvider = onboardingSubscriptionProvider(next);
}

function onboardingSubscriptionProvider(onboarding: FactoriesFactoryOnboarding) {
  if (!onboarding.codexSubscription) return undefined;
  if (onboarding.agentHarness === "AGENT_HARNESS_CURSOR") return "cursor";
  if (onboarding.agentHarness === "AGENT_HARNESS_CLAUDE_CODE") return "claude";
  return "codex";
}

function applyAssignmentOnboarding(next: FactoriesFactoryOnboarding, request: FactoriesUpdateFactoryOnboardingBody) {
  if (request.codexAssignmentMode != null) next.codexAssignmentMode = request.codexAssignmentMode;
  if (request.codexAssignmentMemberIds != null) next.codexAssignmentMemberIds = request.codexAssignmentMemberIds;
}

function ensureAgentResources(fixture: FactoriesFixture, factoryId: string): FactoriesFactoryAgentResource[] {
  if (!fixture.agentResourcesByFactoryId) {
    fixture.agentResourcesByFactoryId = {};
  }
  const existing = fixture.agentResourcesByFactoryId[factoryId];
  if (existing) {
    return existing;
  }
  const created: FactoriesFactoryAgentResource[] = [];
  fixture.agentResourcesByFactoryId[factoryId] = created;
  return created;
}

function requestedAgentResourceKind(url: URL): FactoriesFactoryAgentResource["kind"] {
  const kind = url.searchParams.get("kind");
  if (
    kind === "KIND_SKILL" ||
    kind === "KIND_SETUP_COMMAND" ||
    kind === "KIND_CONTEXT_REPO" ||
    kind === "KIND_MCP_SERVER"
  ) {
    return kind;
  }
  return "KIND_MCP_SERVER";
}

const DEFAULT_MCP_TOOLS = [
  { name: "search", description: "Search the catalog.", readOnly: true },
  { name: "create_issue", description: "Create an issue.", readOnly: false },
];

function toolsForAgentResource(
  fixture: FactoriesFixture,
  resourceId: string,
): Array<{ name: string; description?: string; readOnly?: boolean }> {
  return fixture.agentResourceToolsById?.[resourceId] ?? DEFAULT_MCP_TOOLS;
}

type AgentResourcePatchRequest = FactoriesFactoryAgentResource & {
  disabledTools?: string[];
  replaceDisabledTools?: boolean;
  commands?: string[];
  replaceCommands?: boolean;
  repository?: string;
  vcsProvider?: string;
};

function resetMCPOAuthOnConnectionChange(
  resource: FactoriesFactoryAgentResource,
  request: AgentResourcePatchRequest,
  previousUrl: string,
  previousAuth: string,
) {
  if ((resource.kind ?? "KIND_MCP_SERVER") !== "KIND_MCP_SERVER") {
    return;
  }
  const nextUrl = (resource.url ?? "").trim();
  const nextAuth = resource.auth ?? "AUTH_HEADERS";
  if (previousUrl === nextUrl && previousAuth === nextAuth) {
    return;
  }
  resource.oauthStatus = nextAuth === "AUTH_OAUTH" ? "OAUTH_STATUS_NOT_CONNECTED" : undefined;
  resource.oauthError = "";
  if (!request.replaceDisabledTools) {
    resource.disabledTools = [];
  }
}

function patchAgentResourceBase(resource: FactoriesFactoryAgentResource, request: AgentResourcePatchRequest) {
  const previousUrl = (resource.url ?? "").trim();
  const previousAuth = resource.auth ?? "AUTH_HEADERS";
  if (typeof request.name === "string" && request.name.trim()) {
    resource.name = request.name.trim();
  }
  if (typeof request.enabled === "boolean") {
    resource.enabled = request.enabled;
  }
  if (typeof request.url === "string") {
    resource.url = request.url.trim();
  }
  if (request.auth) {
    resource.auth = request.auth;
  }
  if (Array.isArray(request.headers)) {
    resource.headers = request.headers;
  }
  if (typeof request.markdown === "string") {
    resource.markdown = request.markdown;
  }
  resetMCPOAuthOnConnectionChange(resource, request, previousUrl, previousAuth);
}

function patchAgentResourceSetupContext(resource: FactoriesFactoryAgentResource, request: AgentResourcePatchRequest) {
  if (typeof request.repository === "string") {
    resource.repository = request.repository;
  }
  if (typeof request.vcsProvider === "string") {
    resource.vcsProvider = request.vcsProvider;
  }
  if (typeof request.ref === "string") {
    resource.ref = request.ref;
  }
  if (typeof request.access === "string") {
    resource.access = request.access;
  }
  if (request.replaceCommands || Array.isArray(request.commands)) {
    resource.commands = Array.isArray(request.commands) ? request.commands : [];
  }
}

function patchAgentResource(resource: FactoriesFactoryAgentResource, body: unknown): FactoriesFactoryAgentResource {
  const request = (body ?? {}) as AgentResourcePatchRequest;
  patchAgentResourceBase(resource, request);
  patchAgentResourceSetupContext(resource, request);
  if (request.replaceDisabledTools) {
    resource.disabledTools = Array.isArray(request.disabledTools) ? request.disabledTools : [];
  }
  resource.updatedAt = new Date().toISOString();
  return resource;
}

function factoryAgentResourceToolsRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/factories/([^/]+)/agent-resources/([^/]+)/tools"),
    resolve: (match, method) => {
      if (method !== "GET") return { json: {} };
      const resources = ensureAgentResources(fixture, match[1]);
      const resource = resources.find((entry) => entry.id === match[2]);
      if (!resource || resource.kind === "KIND_SKILL") {
        return { json: { tools: [] } };
      }
      return { json: { tools: toolsForAgentResource(fixture, match[2]) } };
    },
  };
}

function factoryAgentResourceOAuthStartRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/factories/([^/]+)/agent-resources/([^/]+)/oauth:start"),
    resolve: (match, method) => {
      if (method !== "POST") return { json: {} };
      const resource = ensureAgentResources(fixture, match[1]).find((entry) => entry.id === match[2]);
      if (!resource) return { json: {} };
      return { json: { authorizationUrl: "https://auth.example.com/authorize?client_id=storybook", resource } };
    },
  };
}

function factoryAgentResourceOAuthDisconnectRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/factories/([^/]+)/agent-resources/([^/]+)/oauth:disconnect"),
    resolve: (match, method) => {
      if (method !== "POST") return { json: {} };
      const resource = ensureAgentResources(fixture, match[1]).find((entry) => entry.id === match[2]);
      if (!resource) return { json: {} };
      resource.oauthStatus = "OAUTH_STATUS_NOT_CONNECTED";
      resource.oauthError = undefined;
      resource.oauthConnectedAt = undefined;
      resource.oauthConnectedByUserId = undefined;
      return { json: { resource } };
    },
  };
}

function factorySystemSkillRestoreRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/factories/([^/]+)/agent-resources/([^/]+)/restore"),
    resolve: (match, method) => {
      if (method !== "POST") return { json: {} };
      if (fixture.failAgentResourceRestoreForIds?.includes(match[2]))
        return { status: 503, json: { message: "Could not restore skill." } };
      const restored = fixture.restoredAgentResourcesById?.[match[2]];
      const resources = ensureAgentResources(fixture, match[1]);
      const index = resources.findIndex((entry) => entry.id === match[2]);
      if (!restored || index < 0) return { status: 404, json: { message: "Skill not found." } };
      resources[index] = { ...restored };
      return { json: { resource: resources[index] } };
    },
  };
}

function factoryAgentResourceItemRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/factories/([^/]+)/agent-resources/([^/]+)"),
    resolve: (match, method, body) => {
      const resources = ensureAgentResources(fixture, match[1]);
      const index = resources.findIndex((entry) => entry.id === match[2]);
      const resource = index >= 0 ? resources[index] : undefined;
      if (method === "DELETE") {
        if (index >= 0) {
          resources.splice(index, 1);
        }
        return { json: {} };
      }
      if (method === "PATCH") {
        if (!resource) return { json: {} };
        return { json: { resource: patchAgentResource(resource, body) } };
      }
      return resource ? { json: { resource } } : { json: {} };
    },
  };
}

function createPostedSkillResource(factoryId: string, id: string, request: FactoriesFactoryAgentResource, now: string) {
  return {
    id,
    factoryId,
    kind: "KIND_SKILL" as const,
    name: typeof request.name === "string" ? request.name.trim() : "skill",
    enabled: request.enabled !== false,
    markdown: typeof request.markdown === "string" ? request.markdown : "",
    createdAt: now,
    updatedAt: now,
  };
}

function createPostedSetupResource(factoryId: string, id: string, request: FactoriesFactoryAgentResource, now: string) {
  return {
    id,
    factoryId,
    kind: "KIND_SETUP_COMMAND" as const,
    name: "setup",
    enabled: request.enabled !== false,
    commands: Array.isArray(request.commands) ? request.commands : [],
    createdAt: now,
    updatedAt: now,
  };
}

function createPostedContextRepoResource(
  factoryId: string,
  id: string,
  request: FactoriesFactoryAgentResource,
  now: string,
) {
  const repository = typeof request.repository === "string" ? request.repository.trim() : "";
  return {
    id,
    factoryId,
    kind: "KIND_CONTEXT_REPO" as const,
    name:
      typeof request.name === "string" && request.name.trim()
        ? request.name.trim()
        : repository.toLowerCase().replace("/", "-") || "repo",
    enabled: request.enabled !== false,
    repository,
    vcsProvider: typeof request.vcsProvider === "string" ? request.vcsProvider : "github",
    ref: typeof request.ref === "string" ? request.ref.trim() : "",
    access: request.access === "write" ? "write" : "read",
    createdAt: now,
    updatedAt: now,
  };
}

function createPostedAgentResource(factoryId: string, id: string, request: FactoriesFactoryAgentResource) {
  const now = new Date().toISOString();
  if (request.kind === "KIND_SKILL") {
    return createPostedSkillResource(factoryId, id, request, now);
  }
  if (request.kind === "KIND_SETUP_COMMAND") {
    return createPostedSetupResource(factoryId, id, request, now);
  }
  if (request.kind === "KIND_CONTEXT_REPO") {
    return createPostedContextRepoResource(factoryId, id, request, now);
  }
  return {
    id,
    factoryId,
    kind: "KIND_MCP_SERVER" as const,
    name: typeof request.name === "string" ? request.name.trim() : "connection",
    enabled: request.enabled !== false,
    url: typeof request.url === "string" ? request.url : "",
    auth: request.auth === "AUTH_OAUTH" ? ("AUTH_OAUTH" as const) : ("AUTH_HEADERS" as const),
    headers: request.headers ?? [],
    oauthStatus: request.auth === "AUTH_OAUTH" ? ("OAUTH_STATUS_NOT_CONNECTED" as const) : undefined,
    createdAt: now,
    updatedAt: now,
  };
}

function factoryAgentResourceListRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/factories/([^/]+)/agent-resources"),
    resolve: (match, method, body, url) => {
      if (method === "GET" && fixture.failAgentResourcesListForFactoryIds?.includes(match[1])) {
        return { json: { message: "Storybook agent resources list failure." }, status: 503 };
      }
      const resources = ensureAgentResources(fixture, match[1]);
      if (method === "POST") {
        const resource = createPostedAgentResource(
          match[1],
          `resource-${resources.length + 1}`,
          (body ?? {}) as FactoriesFactoryAgentResource,
        );
        resources.push(resource);
        return { json: { resource } };
      }
      const kind = requestedAgentResourceKind(url);
      return { json: { resources: resources.filter((entry) => (entry.kind ?? "KIND_MCP_SERVER") === kind) } };
    },
  };
}

function factoryAgentResourceRoutes(fixture: FactoriesFixture): FactoriesRoute[] {
  return [
    factoryAgentResourceToolsRoute(fixture),
    factoryAgentResourceOAuthStartRoute(fixture),
    factoryAgentResourceOAuthDisconnectRoute(fixture),
    factorySystemSkillRestoreRoute(fixture),
    factoryAgentResourceItemRoute(fixture),
    factoryAgentResourceListRoute(fixture),
  ];
}

function ensureMCPClients(fixture: FactoriesFixture, factoryId: string): FactoriesFactoryMcpClient[] {
  fixture.mcpClientsByFactoryId ??= {};
  fixture.mcpClientsByFactoryId[factoryId] ??= [];
  return fixture.mcpClientsByFactoryId[factoryId];
}

function factoryMCPClientRoutes(fixture: FactoriesFixture): FactoriesRoute[] {
  return [
    {
      pattern: re("/api/v1/factories/([^/]+)/mcp-clients/([^/]+)"),
      resolve: (match, method) => {
        if (method !== "DELETE") return { json: {} };
        const clients = ensureMCPClients(fixture, match[1]);
        const index = clients.findIndex((entry) => entry.id === match[2]);
        if (index >= 0) {
          clients.splice(index, 1);
        }
        return { json: {} };
      },
    },
    {
      pattern: re("/api/v1/factories/([^/]+)/mcp-clients"),
      resolve: (match, method) => {
        if (method !== "GET") return { json: {} };
        if (fixture.failMcpClientsListForFactoryIds?.includes(match[1])) {
          return { json: { message: "Storybook MCP clients list failure." }, status: 503 };
        }
        return { json: { clients: ensureMCPClients(fixture, match[1]) } };
      },
    },
  ];
}

const STORYBOOK_ORG_SECRETS = [
  {
    metadata: { id: "secret-vendor-mcp", name: "vendor-mcp" },
    spec: { local: { data: { token: "••••••••" } } },
  },
];

function organizationSecretsRoutes(): FactoriesRoute[] {
  return [
    {
      pattern: re("/api/v1/secrets"),
      resolve: (_match, method, body) => {
        if (method === "POST") {
          const request = (body ?? {}) as {
            secret?: { metadata?: { name?: string }; spec?: { local?: { data?: Record<string, string> } } };
          };
          const name = request.secret?.metadata?.name ?? "created-secret";
          return {
            json: {
              secret: {
                metadata: { id: `secret-${name}`, name },
                spec: { local: { data: request.secret?.spec?.local?.data ?? { token: "••••••••" } } },
              },
            },
          };
        }
        if (method !== "GET") return { json: {} };
        return { json: { secrets: STORYBOOK_ORG_SECRETS } };
      },
    },
    {
      pattern: re("/api/v1/secrets/([^/]+)"),
      resolve: (match, method) => {
        if (method !== "GET") return { json: {} };
        const secret =
          STORYBOOK_ORG_SECRETS.find((entry) => entry.metadata.id === match[1] || entry.metadata.name === match[1]) ??
          STORYBOOK_ORG_SECRETS[0];
        return { json: { secret } };
      },
    },
  ];
}

function factoryRepositoryRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/factories/([^/]+)/repository"),
    resolve: (match, method, body) => {
      if (method !== "PATCH") return null;
      const factory = fixture.factories.find((entry) => entry.id === match[1]);
      if (!factory) return { json: {} };
      const request = (body ?? {}) as { repository?: string; defaultBranch?: string };
      factory.onboarding = mergedOnboarding(factory.onboarding, {
        appRepository: request.repository,
        backlogRepository: request.repository,
        defaultBranch: request.defaultBranch,
      });
      return { json: { factory: factoryWithLineMetrics(factory) } };
    },
  };
}

/** Persists workspace setup answers so setup stories advance step by step. */
function factoryOnboardingRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/factories/([^/]+)/onboarding"),
    resolve: (match, method, body) => {
      if (method !== "PATCH") return null;
      const factory = fixture.factories.find((entry) => entry.id === match[1]);
      if (!factory) return { json: {} };
      factory.onboarding = mergedOnboarding(factory.onboarding, (body ?? {}) as FactoriesUpdateFactoryOnboardingBody);
      return { json: { factory: factoryWithLineMetrics(factory) } };
    },
  };
}

function factoryVCSProviderRepositoryRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/factories/([^/]+)/onboarding/vcs-repository"),
    resolve: (match, method, body) => {
      if (method !== "POST") return null;
      const factory = fixture.factories.find((entry) => entry.id === match[1]);
      if (!factory) return { json: {} };
      const request = (body ?? {}) as { repositoryId?: string };
      const repository = fixture.githubOnboarding?.repositories?.find(
        (entry) => entry.repositoryId === request.repositoryId,
      );
      if (!repository?.fullName) return { json: {} };
      factory.onboarding = mergedOnboarding(factory.onboarding, {
        vcsIntegrationId: factory.onboarding?.vcsIntegrationId ?? "storybook-github-connection",
        appRepository: repository.fullName,
        appRepositoryId: repository.repositoryId,
        backlogRepository: repository.fullName,
        backlogRepositoryId: repository.repositoryId,
        defaultBranch: repository.defaultBranch,
      });
      return { json: { factory: factoryWithLineMetrics(factory) } };
    },
  };
}

function orderPullRequests(fixture: FactoriesFixture, orderId: string): FactoriesFactoryPullRequest[] {
  return fixture.pullRequestsByOrderId?.[orderId] ?? DEFAULT_PULL_REQUESTS_BY_ORDER_ID[orderId] ?? [];
}

function factoryLinesRoutes(fixture: FactoriesFixture): FactoriesRoute[] {
  return [
    {
      pattern: re("/api/v1/factories/([^/]+)/lines"),
      resolve: (match, method, body) => {
        if (method !== "POST") return null;
        const request = (body ?? {}) as RequestBody;
        const factory = fixture.factories.find((entry) => entry.id === match[1]);
        if (!factory) return { json: {} };
        const line = {
          id: `storybook-line-${(factory.lines?.length ?? 0) + 1}`,
          name: stringOrEmpty(request.name) || "new-line",
          steps: Array.isArray(request.steps) ? request.steps : [],
        };
        factory.lines = [...(factory.lines ?? []), line];
        return { json: { line } };
      },
    },
    {
      pattern: re("/api/v1/factories/([^/]+)/lines/([^/]+)"),
      resolve: (match, method, body) => {
        if (method !== "PATCH") return null;
        const request = (body ?? {}) as RequestBody;
        const factory = fixture.factories.find((entry) => entry.id === match[1]);
        const existing = factory?.lines?.find((entry) => entry.id === match[2]);
        if (!existing) return { json: {} };
        existing.name = stringOrEmpty(request.name) || existing.name;
        if (Array.isArray(request.steps)) {
          existing.steps = request.steps as typeof existing.steps;
        }
        return { json: { line: existing } };
      },
    },
  ];
}

function createWorkOrderFromRequest(request: RequestBody, orderCount: number): FactoriesWorkOrder {
  const nowIso = new Date().toISOString();
  return {
    id: `storybook-work-order-${orderCount + 1}`,
    number: String(200 + orderCount + 1),
    title: stringOrEmpty(request.title) || "New task",
    description: stringOrEmpty(request.description),
    state: "STATE_OPEN",
    result: "RESULT_UNSPECIFIED",
    createdAt: nowIso,
    updatedAt: nowIso,
    createdBy: { user: { id: ORGANIZATION_USERS[0].id, name: ORGANIZATION_USERS[0].name } },
    assignees: findUsersByIds(stringArrayOrEmpty(request.assigneeIds ?? request.assignee_ids).slice(0, 1)),
    lineDispatches: [],
  };
}

function orderWithChecks(fixture: FactoriesFixture, order: FactoriesWorkOrder): FactoriesWorkOrder {
  const withPullRequests = orderWithPullRequests(fixture, order);
  if (!order.id) {
    return withPullRequests;
  }
  const checks = fixture.checksByOrderId?.[order.id] ?? DEFAULT_CHECKS_BY_ORDER_ID[order.id];
  if (!checks) {
    return withPullRequests;
  }
  return { ...withPullRequests, checks };
}

function orderWithPullRequests(fixture: FactoriesFixture, order: FactoriesWorkOrder): FactoriesWorkOrder {
  if (!order.id) {
    return order;
  }
  const pullRequests = orderPullRequests(fixture, order.id);
  if (pullRequests.length === 0) {
    return order;
  }
  return { ...order, pullRequests };
}

function orderWithListChecks(fixture: FactoriesFixture, order: FactoriesWorkOrder) {
  const withChecks = orderWithChecks(fixture, order);
  const {
    checks,
    usageByModel: _usageByModel,
    usageByMachineType: _usageByMachineType,
    files: _files,
    sourceRunId: _sourceRunId,
    ...listed
  } = withChecks;
  return {
    ...listed,
    checkScores: checks?.map((check) => ({
      key: check.key,
      name: check.name,
      score: check.score,
      maxScore: check.maxScore,
    })),
  };
}

function findOrder(fixture: FactoriesFixture, factoryId: string, orderId: string) {
  const orders = fixture.workOrdersByFactoryId[factoryId] ?? [];
  const ref = orderId.trim();
  return orders.find((entry) => entry.id === ref || orderNumberMatches(entry, ref) || entry.key === ref);
}

function orderNumberMatches(order: FactoriesWorkOrder, ref: string): boolean {
  if (!/^\d+$/.test(ref) || order.number === undefined || order.number === null || order.number === "") {
    return false;
  }
  return String(Number(order.number)) === String(Number(ref));
}

function buildDispatchedLineDispatch(
  line: FactoriesFactoryLine | undefined,
  lineName: string,
  now: string,
  apps: Array<{ id?: string; name?: string }> = [],
  startStepIndex = 0,
): FactoriesWorkOrderLineDispatch {
  const stepIndex = Math.max(0, startStepIndex);
  const firstStep = line?.steps?.[stepIndex] ?? line?.steps?.[0];
  const firstAppId = firstStep?.app?.app;
  const firstName = automationNameForLineStep(firstStep, apps, stepIndex);
  return {
    id: `dispatch-${Date.now()}`,
    line: line ? { id: line.id, name: line.name } : { id: "line-unknown", name: lineName },
    steps: (line?.steps ?? []).map((step, index) => ({
      name: automationNameForLineStep(step, apps, index),
      stepIndex: index,
    })),
    state: "STATE_ACTIVE",
    result: "RESULT_UNKNOWN",
    createdAt: now,
    stepExecutions: [
      {
        id: `exec-${Date.now()}`,
        step: firstName,
        stepIndex,
        state: "STATE_STARTED",
        result: "RESULT_UNKNOWN",
        createdAt: now,
        updatedAt: now,
        run: firstAppId ? { appId: firstAppId, appName: firstName } : undefined,
      },
    ],
  };
}

function orderEvents(fixture: FactoriesFixture, orderId: string): FactoriesWorkOrderEvent[] {
  return fixture.eventsByOrderId?.[orderId] ?? DEFAULT_EVENTS_BY_ORDER_ID[orderId] ?? [];
}

function cancelActiveDispatches(order: FactoriesWorkOrder, now: string) {
  order.lineDispatches = (order.lineDispatches ?? []).map((dispatch) =>
    dispatch.state === "STATE_ACTIVE"
      ? { ...dispatch, state: "STATE_FINISHED", result: "RESULT_CANCELLED", finishedAt: now }
      : dispatch,
  );
}

function dispatchRequestOptions(request: RequestBody) {
  return {
    lineName: stringOrEmpty(request.lineName ?? request.line_name),
    startStepIndex: Number(request.startStepIndex ?? request.start_step_index ?? 0) || 0,
    replaceActive: request.replaceActive === true || request.replace_active === true,
    model: stringOrEmpty(request.model),
  };
}

function dispatchOrder(fixture: FactoriesFixture, factoryId: string, orderId: string, request: RequestBody) {
  const order = findOrder(fixture, factoryId, orderId);
  if (!order) return { json: {} };
  const factory = fixture.factories.find((entry) => entry.id === factoryId);
  const options = dispatchRequestOptions(request);
  const line = factory?.lines?.find((entry) => entry.name === options.lineName) ?? factory?.lines?.[0];
  const now = new Date().toISOString();
  order.updatedAt = now;
  if (order.state === "STATE_DRAFT") {
    order.state = "STATE_OPEN";
  }

  const apps = fixture.appsByFactoryId[factoryId] ?? [];
  if (options.replaceActive) {
    cancelActiveDispatches(order, now);
  }
  const newDispatch = {
    ...buildDispatchedLineDispatch(line, options.lineName, now, apps, options.startStepIndex),
    model: options.model,
  };
  order.lineDispatches = [...(order.lineDispatches ?? []), newDispatch];
  return { json: { order } };
}

function isCloseableFixturePullRequest(state: string | undefined): boolean {
  return state === "STATE_OPEN" || state === "STATE_DRAFT" || state === "open" || state === "draft";
}

function sendWorkOrderToBacklogFixture(
  fixture: FactoriesFixture,
  factoryId: string,
  orderId: string,
  request: RequestBody,
): { json: { order?: FactoriesWorkOrder } } {
  const order = findOrder(fixture, factoryId, orderId);
  if (!order || order.state !== "STATE_CLOSED") {
    return { json: {} };
  }

  const closePullRequests = request.closePullRequests === true;
  const clearArtifacts = request.clearArtifacts === true;
  if (closePullRequests) {
    const current = orderPullRequests(fixture, orderId);
    const next = current.map((pullRequest) =>
      isCloseableFixturePullRequest(pullRequest.state)
        ? { ...pullRequest, state: "STATE_CLOSED" as const }
        : pullRequest,
    );
    fixture.pullRequestsByOrderId = { ...(fixture.pullRequestsByOrderId ?? {}), [orderId]: next };
    order.pullRequests = next;
  }
  if (clearArtifacts) {
    fixture.artifactsByOrderId = { ...(fixture.artifactsByOrderId ?? {}), [orderId]: [] };
  }
  order.state = "STATE_DRAFT";
  order.result = "RESULT_UNSPECIFIED";
  order.updatedAt = new Date().toISOString();
  return { json: { order } };
}

function listWorkOrdersFixture(
  fixture: FactoriesFixture,
  orders: FactoriesWorkOrder[],
  url: URL,
): { orders: FactoriesWorkOrder[]; hasNextPage: boolean; totalCount?: number } {
  const states = url.searchParams.getAll("states");
  const results = url.searchParams.getAll("results");
  const userId = url.searchParams.get("userId");
  const unassigned = url.searchParams.get("unassigned") === "true";
  const limit = Number(url.searchParams.get("limit") ?? "0");
  const beforeId = url.searchParams.get("beforeId");
  let filtered =
    states.length > 0 ? orders.filter((order) => order.state && states.includes(order.state)) : [...orders];
  if (results.length > 0) {
    filtered = filtered.filter((order) => order.result && results.includes(order.result));
  }
  const lineId = url.searchParams.get("lineId");
  if (lineId) {
    filtered = filtered.filter((order) => {
      const dispatches = order.lineDispatches ?? [];
      if (dispatches.length === 0) {
        return true;
      }
      return dispatches.some((dispatch) => dispatch.line?.id === lineId);
    });
  }
  if (userId || unassigned) {
    filtered = filtered.filter((order) => {
      const owners = (order.assignees ?? []).flatMap((assignee) => (assignee.id ? [assignee.id] : []));
      const isUnassigned = owners.length === 0;
      if (userId && unassigned) {
        return isUnassigned || order.createdBy?.user?.id === userId || owners.includes(userId);
      }
      if (unassigned) {
        return isUnassigned;
      }
      return order.createdBy?.user?.id === userId || owners.includes(userId ?? "");
    });
  }

  if (limit <= 0) {
    return { orders: [], hasNextPage: false };
  }

  filtered.sort((left, right) => {
    const leftTime = Date.parse(left.updatedAt ?? left.createdAt ?? "") || 0;
    const rightTime = Date.parse(right.updatedAt ?? right.createdAt ?? "") || 0;
    if (leftTime !== rightTime) {
      return rightTime - leftTime;
    }
    return (right.id ?? "").localeCompare(left.id ?? "");
  });
  const totalCount = filtered.length;
  if (beforeId) {
    const cursor = filtered.find((order) => order.id === beforeId);
    if (!cursor) {
      return { orders: [], hasNextPage: false, totalCount };
    }
    const cursorTime = Date.parse(cursor.updatedAt ?? cursor.createdAt ?? "") || 0;
    filtered = filtered.filter((order) => {
      const time = Date.parse(order.updatedAt ?? order.createdAt ?? "") || 0;
      if (time !== cursorTime) {
        return time < cursorTime;
      }
      return (order.id ?? "") < beforeId;
    });
  }
  return {
    orders: filtered.slice(0, limit).map((order) => orderWithListChecks(fixture, order)),
    hasNextPage: filtered.length > limit,
    totalCount,
  };
}

function workOrderRoutes(fixture: FactoriesFixture): FactoriesRoute[] {
  return [
    {
      pattern: re("/api/v1/factories/([^/]+)/orders"),
      resolve: (match, method, body, url) => {
        const orders = ensureFactoryWorkOrders(fixture, match[1]);
        if (method !== "POST") return { json: listWorkOrdersFixture(fixture, orders, url) };
        const created = createWorkOrderFromRequest((body ?? {}) as RequestBody, orders.length);
        orders.unshift(created);
        return { json: { order: created } };
      },
    },
    {
      pattern: re("/api/v1/factories/([^/]+)/orders/([^/]+)"),
      resolve: (match, method, body) => {
        const order = findOrder(fixture, match[1], match[2]);
        if (!order) return { json: {} };
        if (method === "PATCH") {
          const request = (body ?? {}) as RequestBody;
          if (typeof request.title === "string") {
            order.title = request.title.trim();
          }
          if (typeof request.description === "string") {
            order.description = request.description;
          }
          order.updatedAt = new Date().toISOString();
        }
        return { json: { order: orderWithChecks(fixture, order) } };
      },
    },
    {
      pattern: re("/api/v1/factories/([^/]+)/orders/([^/]+)/assignees"),
      resolve: (match, method, body) => {
        if (method !== "PATCH") return null;
        const order = findOrder(fixture, match[1], match[2]);
        if (!order) return { json: {} };
        const request = (body ?? {}) as RequestBody;
        order.assignees = findUsersByIds(stringArrayOrEmpty(request.assigneeIds ?? request.assignee_ids).slice(0, 1));
        order.updatedAt = new Date().toISOString();
        return { json: { order } };
      },
    },
    {
      pattern: re("/api/v1/factories/([^/]+)/orders/([^/]+)/dispatch"),
      resolve: (match, method, body) => {
        if (method !== "PATCH") return null;
        return dispatchOrder(fixture, match[1], match[2], (body ?? {}) as RequestBody);
      },
    },
    {
      pattern: re("/api/v1/factories/([^/]+)/orders/([^/]+)/close"),
      resolve: (match, method, body) => {
        if (method !== "PATCH") return null;
        const order = findOrder(fixture, match[1], match[2]);
        if (!order) return { json: {} };
        const request = (body ?? {}) as RequestBody;
        order.state = "STATE_CLOSED";
        order.result = stringOrEmpty(request.result) === "RESULT_REJECTED" ? "RESULT_REJECTED" : "RESULT_COMPLETED";
        order.updatedAt = new Date().toISOString();
        return { json: { order } };
      },
    },
    {
      pattern: re("/api/v1/factories/([^/]+)/orders/([^/]+)/backlog"),
      resolve: (match, method, body) => {
        if (method !== "PATCH") return null;
        return sendWorkOrderToBacklogFixture(fixture, match[1], match[2], (body ?? {}) as RequestBody);
      },
    },
    {
      pattern: re("/api/v1/factories/([^/]+)/orders/([^/]+)/status"),
      resolve: (match, method, body) => {
        if (method !== "PATCH") return null;
        const order = findOrder(fixture, match[1], match[2]);
        if (!order) return { json: {} };
        const request = (body ?? {}) as RequestBody;
        const state = stringOrEmpty(request.state);
        if (state === "STATE_DRAFT") {
          order.state = "STATE_DRAFT";
          order.result = "RESULT_UNSPECIFIED";
        } else if (state === "STATE_OPEN") {
          order.state = "STATE_OPEN";
        } else if (state === "STATE_CLOSED") {
          order.state = "STATE_CLOSED";
          order.result = stringOrEmpty(request.result) === "RESULT_REJECTED" ? "RESULT_REJECTED" : "RESULT_COMPLETED";
        }
        order.updatedAt = new Date().toISOString();
        return { json: { order } };
      },
    },
    {
      pattern: re("/api/v1/factories/([^/]+)/orders/([^/]+)/events"),
      resolve: (match) => {
        const events = orderEvents(fixture, match[2]);
        return { json: { events, totalCount: events.length, hasNextPage: false } };
      },
    },
    {
      pattern: re("/api/v1/factories/([^/]+)/orders/([^/]+)/artifacts"),
      resolve: (match, method) => {
        if (method !== "GET") return { json: {} };
        const artifacts = fixture.artifactsByOrderId?.[match[2]] ?? DEFAULT_ARTIFACTS_BY_ORDER_ID[match[2]] ?? [];
        return { json: { artifacts } };
      },
    },
    workOrderCommentsRoute(fixture),
  ];
}

function workOrderCommentsRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/factories/([^/]+)/orders/([^/]+)/comments"),
    resolve: (match, method, body) => {
      if (method !== "POST") return null;
      const order = findOrder(fixture, match[1], match[2]);
      if (!order) return { json: {} };
      const commentBody = stringOrEmpty(((body ?? {}) as RequestBody).body);
      const timestamp = new Date().toISOString();
      const events: FactoriesWorkOrderEvent[] = [
        ...orderEvents(fixture, match[2]),
        {
          type: "order.comment.added",
          timestamp,
          event: {
            order: { id: order.id, title: order.title },
            body: commentBody,
            author: { kind: "user", userId: STORYBOOK_ME_USER_ID },
          },
        },
      ];
      fixture.eventsByOrderId = { ...(fixture.eventsByOrderId ?? {}), [match[2]]: events };
      return { json: { comment: { id: `comment-${events.length}`, body: commentBody, createdAt: timestamp } } };
    },
  };
}

function organizationWorkspaceUsageRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/organizations/([^/]+)/workspace-usage"),
    resolve: () => ({ json: fixture.organizationWorkspaceUsage ?? EMPTY_USAGE_REPORT }),
  };
}

function organizationSpendingReportRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/organizations/([^/]+)/spending-report"),
    resolve: () => ({ json: fixture.organizationSpendingReport ?? DEFAULT_ORG_SPENDING_REPORT }),
  };
}

function organizationCreditGrantsRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/organizations/([^/]+)/credit-grants"),
    resolve: () => ({ json: { grants: fixture.organizationCreditGrants ?? [] } }),
  };
}

function hostedLlmModelsRoute(): FactoriesRoute {
  return {
    pattern: re("/api/v1/organizations/([^/]+)/hosted-llm-models"),
    resolve: (_match, _method, _body, url) => ({ json: storybookHostedLlmModels(url.searchParams.get("provider")) }),
  };
}

function organizationHostedModelsRoute(fixture: FactoriesFixture): FactoriesRoute {
  const candidates = storybookSelectableLlmModels({})
    .filter((model) => model.source.id === "hosted")
    .map((model) => ({ key: model.key, label: model.label, provider: model.provider.id }));
  return {
    pattern: re("/api/v1/organizations/([^/]+)/hosted-models"),
    resolve: (_match, method, body) => {
      if (method === "PUT") {
        fixture.hostedSelectedKeys = stringArrayOrEmpty(((body ?? {}) as { allowedModels?: unknown }).allowedModels);
      }
      const selected = candidates.filter((model) => fixture.hostedSelectedKeys?.includes(model.key) ?? true);
      return { json: { candidates, selected } };
    },
  };
}

function byokSelectedModelIds(fixture: FactoriesFixture, provider: string): string[] {
  const catalogIds =
    fixture.byokCandidatesByProvider?.[provider] ?? storybookHostedLlmModels(provider).models.map((model) => model.id);
  const connected = fixture.byokConnectedProviders
    ? fixture.byokConnectedProviders.includes(provider)
    : catalogIds.length > 0;
  if (!connected) {
    return fixture.byokSelectedByProvider?.[provider] ?? [];
  }
  return fixture.byokSelectedByProvider?.[provider] ?? catalogIds;
}

function selectableLlmModelsRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/organizations/([^/]+)/selectable-llm-models"),
    resolve: (_match, _method, _body, url) => {
      if (url.searchParams.get("provider") === "cursor") {
        const ready = fixture.cursorConnection?.status === "ready";
        return {
          json: {
            catalogStatus: ready ? "ready" : "unavailable",
            models: ready ? [{ model: { id: "composer-2" } }] : [],
          },
        };
      }
      const byokByProvider: Record<string, string[]> = {};
      for (const provider of HOSTED_LLM_PROVIDERS) {
        byokByProvider[provider] = byokSelectedModelIds(fixture, provider);
      }
      return { json: { models: storybookSelectableLlmModels(byokByProvider) } };
    },
  };
}

function byokModelsRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/organizations/([^/]+)/byok-models"),
    resolve: (_match, method, body, url) => {
      const request = (body ?? {}) as { provider?: string; allowedModels?: unknown };
      const provider =
        url.searchParams.get("provider") || (typeof request.provider === "string" ? request.provider : "");
      const catalogIds =
        fixture.byokCandidatesByProvider?.[provider] ??
        storybookHostedLlmModels(provider).models.map((model) => model.id);
      const connected = fixture.byokConnectedProviders
        ? fixture.byokConnectedProviders.includes(provider)
        : catalogIds.length > 0;
      if (method === "PUT") {
        const allowed = stringArrayOrEmpty(request.allowedModels);
        fixture.byokSelectedByProvider = {
          ...fixture.byokSelectedByProvider,
          [provider]: allowed,
        };
        return { json: { selected: allowed.map((id) => ({ id, name: id })) } };
      }
      const selectedIds = byokSelectedModelIds(fixture, provider);
      return {
        json: {
          connected,
          integrationId: connected ? `int-byok-${provider}` : "",
          selected: selectedIds.map((id) => ({ id, name: id })),
          candidates: connected ? catalogIds.map((id) => ({ id, name: id })) : [],
        },
      };
    },
  };
}

function hostedCreditProductsRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/organizations/([^/]+)/hosted-credit-products"),
    resolve: () => ({
      json: {
        billingEnabled: Boolean(fixture.hostedCreditProducts?.length),
        products: fixture.hostedCreditProducts ?? [],
      },
    }),
  };
}

function organizationBillingSyncRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/organizations/([^/]+)/billing/sync"),
    resolve: () => {
      fixture.billingSyncCalls = (fixture.billingSyncCalls ?? 0) + 1;
      if (fixture.billingAfterSync) {
        fixture.organizationBilling = fixture.billingAfterSync;
      }
      return {
        json: fixture.organizationBilling ?? {
          plan: "trial",
          productFeatures: { byo_key: true },
          planSource: "system",
          trialEndsAt: ACTIVE_TRIAL_ENDS_AT,
          billingEnabled: true,
          subscriptionCheckoutEnabled: true,
          creditPurchaseAllowed: false,
          hasBillingCustomer: false,
        },
      };
    },
  };
}

function organizationBillingCancelRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/organizations/([^/]+)/billing/cancel"),
    resolve: () => {
      fixture.organizationBilling = {
        ...(fixture.organizationBilling ?? BUSINESS_ORGANIZATION_BILLING),
        plan: fixture.organizationBilling?.plan ?? "business",
        planSource: "polar",
        creditPurchaseAllowed: true,
        cancelAtPeriodEnd: true,
      };
      return { json: fixture.organizationBilling };
    },
  };
}

function organizationBillingResumeRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/organizations/([^/]+)/billing/resume"),
    resolve: () => {
      fixture.organizationBilling = {
        ...(fixture.organizationBilling ?? BUSINESS_ORGANIZATION_BILLING),
        plan: fixture.organizationBilling?.plan ?? "business",
        planSource: "polar",
        creditPurchaseAllowed: true,
        cancelAtPeriodEnd: false,
      };
      return { json: fixture.organizationBilling };
    },
  };
}

function organizationBillingRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/organizations/([^/]+)/billing"),
    resolve: () => ({
      json: fixture.organizationBilling ?? {
        plan: "trial",
        productFeatures: { byo_key: true },
        planSource: "system",
        trialEndsAt: ACTIVE_TRIAL_ENDS_AT,
        billingEnabled: true,
        subscriptionCheckoutEnabled: true,
        creditPurchaseAllowed: false,
        hasBillingCustomer: false,
      },
    }),
  };
}

function businessCheckoutRoute(): FactoriesRoute {
  return {
    pattern: re("/api/v1/organizations/([^/]+)/business-checkout"),
    resolve: () => ({ json: { checkoutUrl: "https://buy.polar.sh/polar_c_business" } }),
  };
}

function hostedCreditCheckoutRoute(): FactoriesRoute {
  return {
    pattern: re("/api/v1/organizations/([^/]+)/hosted-credit-checkout"),
    resolve: () => ({ json: { checkoutUrl: "https://buy.polar.sh/polar_c_storybook" } }),
  };
}

function hostedCreditCheckoutQuoteRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/organizations/([^/]+)/hosted-credit-checkout-quote"),
    resolve: (_match, method, _body, url) => {
      if (method !== "GET") return null;
      const product = fixture.hostedCreditProducts?.find((pack) => pack.id === url.searchParams.get("productId"));
      if (!product) return { status: 400, json: { message: "Select an available credit amount." } };
      const creditAmountCents = Number(url.searchParams.get("creditAmountCents"));
      if (!Number.isSafeInteger(creditAmountCents) || creditAmountCents <= 0) {
        return { status: 400, json: { message: "Enter a valid credit amount." } };
      }
      const subtotalCents = Math.ceil((creditAmountCents + 50) / 0.95);
      return {
        json: {
          creditAmountCents: String(creditAmountCents),
          processingFeeCents: String(subtotalCents - creditAmountCents),
          fixedFeeCents: "50",
          percentageFeeBps: 500,
          percentageFeeCents: String(subtotalCents - creditAmountCents - 50),
          subtotalCents: String(subtotalCents),
          currency: "usd",
        },
      };
    },
  };
}

function billingPlanSelectionRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/organizations/([^/]+)/billing/select-plan"),
    resolve: (_match, method, body) => {
      if (method !== "POST") return null;
      const plan = fixture.organizationBilling?.availablePlans?.find((option) => option.key === body?.planKey);
      if (!plan) return { status: 400, json: { message: "Select an available plan." } };
      if (plan.subscriptionRequired)
        return { status: 503, json: { message: "Subscription checkout is unavailable in this preview." } };
      if (plan.requirePaymentMethod && !fixture.organizationBilling?.hasPaymentMethod)
        return { status: 400, json: { message: "Add a payment card before continuing." } };
      fixture.organizationBilling = {
        ...fixture.organizationBilling,
        catalogKey: plan.key,
        plan: plan.key,
        planName: plan.name,
        planCategory: "paid",
        planPriceCents: plan.priceCents,
        planPerSeat: plan.perSeat,
        requirePaymentMethod: plan.requirePaymentMethod,
      };
      return { json: {} };
    },
  };
}

function seatPurchasePreview(
  fixture: FactoriesFixture,
  additionalSeats: number,
): OrganizationsPreviewSeatPurchaseResponse {
  if (fixture.seatPurchasePreview) return fixture.seatPurchasePreview;
  const billing = fixture.organizationBilling ?? TEAM_ORGANIZATION_BILLING;
  const purchasedSeats = billing.purchasedSeats ?? 10;
  const seatPriceCents = billing.planPriceCents ?? "2900";
  return {
    purchasedSeats,
    targetSeats: purchasedSeats + additionalSeats,
    seatPriceCents,
    proratedChargeCents: String(1234 * additionalSeats),
    periodStart: new Date().toISOString(),
    periodEnd: billing.currentPeriodEnd ?? ACTIVE_BILLING_PERIOD_ENDS_AT,
    newMonthlyTotalCents: String((purchasedSeats + additionalSeats) * Number(seatPriceCents)),
    purchasableSeats: billing.purchasableSeats,
    estimate: true,
    excludesTax: true,
    subscriptionId: "sub_storybook_team",
    billingPeriodStart: THIRTY_DAYS_AGO,
  };
}

function successfulSeatPurchase(
  fixture: FactoriesFixture,
  additionalSeats: number,
): OrganizationsPurchaseSeatsResponse {
  const billing = fixture.organizationBilling ?? TEAM_ORGANIZATION_BILLING;
  const fromSeats = billing.purchasedSeats ?? 10;
  const purchase = {
    id: `seat-purchase-storybook-${fixture.seatPurchaseCalls}`,
    status: "succeeded",
    fromSeats,
    toSeats: fromSeats + additionalSeats,
    createdAt: new Date().toISOString(),
  };
  return {
    purchase,
    billing: {
      ...billing,
      purchasedSeats: purchase.toSeats,
      availableSeats: (billing.availableSeats ?? 0) + additionalSeats,
      invitableSeats: (billing.invitableSeats ?? 0) + additionalSeats,
      purchasableSeats:
        billing.purchasableSeats == null ? undefined : Math.max(0, billing.purchasableSeats - additionalSeats),
      currentMonthlyTotalCents: String(purchase.toSeats * Number(billing.planPriceCents ?? "2900")),
      lastSeatPurchase: purchase,
    },
  };
}

function seatPurchaseRoutes(fixture: FactoriesFixture): FactoriesRoute[] {
  return [
    {
      pattern: re("/api/v1/organizations/([^/]+)/billing/seats/preview"),
      resolve: (_match, method, body) => {
        if (method !== "POST") return null;
        fixture.seatPurchasePreviewCalls = (fixture.seatPurchasePreviewCalls ?? 0) + 1;
        if (fixture.seatPurchasePreviewError) {
          return {
            status: fixture.seatPurchasePreviewError.status,
            json: { message: fixture.seatPurchasePreviewError.message },
          };
        }
        const additionalSeats = Number(body?.additionalSeats ?? 1);
        return { json: seatPurchasePreview(fixture, additionalSeats) };
      },
    },
    {
      pattern: re("/api/v1/organizations/([^/]+)/billing/seats/purchase"),
      resolve: (_match, method, body) => {
        if (method !== "POST") return null;
        fixture.seatPurchaseCalls = (fixture.seatPurchaseCalls ?? 0) + 1;
        if (fixture.seatPurchaseError) {
          return { status: fixture.seatPurchaseError.status, json: { message: fixture.seatPurchaseError.message } };
        }
        const billing = fixture.organizationBilling ?? TEAM_ORGANIZATION_BILLING;
        const additionalSeats = Number(body?.additionalSeats ?? 1);
        const fromSeats = billing.purchasedSeats ?? 10;
        if (body?.expectedPurchasedSeats !== fromSeats) {
          return { status: 409, json: { message: "Seat capacity changed. Review the updated estimate." } };
        }
        const response = fixture.seatPurchaseResponse ?? successfulSeatPurchase(fixture, additionalSeats);
        if (response.billing) fixture.organizationBilling = response.billing;
        else if (response.purchase) fixture.organizationBilling = { ...billing, lastSeatPurchase: response.purchase };
        return { json: response };
      },
    },
  ];
}

function paymentMethodSessionRoute(): FactoriesRoute {
  return {
    pattern: re("/api/v1/organizations/([^/]+)/billing/payment-method-session"),
    resolve: () => ({ status: 503, json: { message: "Card setup is unavailable in this preview." } }),
  };
}

function billingPortalSessionRoute(): FactoriesRoute {
  return {
    pattern: re("/api/v1/organizations/([^/]+)/billing-portal-session"),
    resolve: () => ({ json: { portalUrl: "https://polar.sh/portal/storybook" } }),
  };
}

const STORYBOOK_ME_MEMBER_PERMISSIONS = ["members"].flatMap((resource) =>
  ["read", "create", "update", "delete"].map((action) => ({ resource, action })),
);

/** Serves `/api/v1/me` so factory stories resolve `useMe` without the Home harness. */
function meRoute(organizationId: string, readOnly = false): FactoriesRoute {
  return {
    pattern: re("/api/v1/me"),
    resolve: () => {
      const user = buildStorybookMeUser(organizationId);
      return {
        json: {
          user: {
            ...user,
            id: STORYBOOK_ME_USER_ID,
            name: STORYBOOK_ME_USER_NAME,
            email: STORYBOOK_ME_USER_EMAIL,
            permissions: [...user.permissions, ...STORYBOOK_ME_MEMBER_PERMISSIONS].filter(
              (permission) => !readOnly || permission.action === "read",
            ),
          },
        },
      };
    },
  };
}

function githubOnboardingRoutes(fixture: FactoriesFixture): FactoriesRoute[] {
  const onboarding = (): MeDescribeVcsProviderOnboardingResponse =>
    fixture.githubOnboarding ?? {
      providerConfigured: true,
      accountConnectionRequired: true,
      repositories: [],
      pendingRequests: [],
      synchronizing: false,
    };

  return [
    {
      pattern: re("/api/v1/me/vcs/github/onboarding"),
      resolve: (_match, method) => (method === "GET" ? { json: onboarding() } : null),
    },
    {
      pattern: re("/api/v1/me/vcs/github/installations:start"),
      resolve: (_match, method) =>
        method === "POST"
          ? { json: { url: "https://github.com/apps/superplane/installations/new?state=o_storybook" } }
          : null,
    },
    {
      pattern: re("/api/v1/me/vcs/github/installations/([^/]+):configure"),
      resolve: (_match, method) =>
        method === "POST" ? { json: { url: "https://github.com/settings/installations/101" } } : null,
    },
    {
      pattern: re("/api/v1/me/vcs/github/repositories:refresh"),
      resolve: (_match, method) => (method === "POST" ? { json: {} } : null),
    },
  ];
}

function modelStatusRoute(fixture: FactoriesFixture): FactoriesRoute {
  return {
    pattern: re("/api/v1/me/model-status"),
    resolve: (_match, method, _body, url) => {
      if (method !== "GET") {
        return null;
      }
      if (fixture.modelStatusError) {
        return { status: 503, json: { message: "Could not load model status." } };
      }
      return { json: { window: url.searchParams.get("window") || "1h", cells: fixture.modelStatusCells ?? [] } };
    },
  };
}

function notificationSettingsRoute(fixture: FactoriesFixture): FactoriesRoute {
  const defaults = defaultNotificationSettings();

  return {
    pattern: re("/api/v1/me/notification-settings"),
    resolve: (_match, method, body) => {
      if (method === "PUT") {
        const request = (body ?? {}) as { settings?: FactoriesFixture["notificationSettings"] };
        fixture.notificationSettings = { ...defaults, ...(request.settings ?? {}) };
      }
      return { json: { settings: fixture.notificationSettings ?? defaults } };
    },
  };
}

/** Builds a resolvable factories route table for a fixture snapshot. */
function buildRoutes(fixture: FactoriesFixture): FactoriesRoute[] {
  return [
    factoriesCollectionRoute(fixture),
    ...githubOnboardingRoutes(fixture),
    meRoute(fixture.organizationId, fixture.organizationFleetManagement?.readOnly),
    modelStatusRoute(fixture),
    ...organizationFleetRoutes(fixture),
    notificationSettingsRoute(fixture),
    ...factoryDetailRoutes(fixture),
    factoryVCSProviderRepositoryRoute(fixture),
    factoryOnboardingRoute(fixture),
    factoryRepositoryRoute(fixture),
    ...organizationSecretsRoutes(),
    ...factoryLinesRoutes(fixture),
    ...workOrderRoutes(fixture),
    {
      pattern: re("/api/v1/workspace-setups/model-sources"),
      resolve: () => ({
        json: fixture.workspaceModelSources ?? { ready: [{ id: "hosted" }], showConnectAgent: false },
      }),
    },
    organizationWorkspaceUsageRoute(fixture),
    organizationSpendingReportRoute(fixture),
    organizationCreditGrantsRoute(fixture),
    hostedLlmModelsRoute(),
    organizationHostedModelsRoute(fixture),
    selectableLlmModelsRoute(fixture),
    byokModelsRoute(fixture),
    hostedCreditProductsRoute(fixture),
    hostedCreditCheckoutRoute(),
    hostedCreditCheckoutQuoteRoute(fixture),
    organizationBillingSyncRoute(fixture),
    organizationBillingCancelRoute(fixture),
    organizationBillingResumeRoute(fixture),
    organizationBillingRoute(fixture),
    businessCheckoutRoute(),
    billingPortalSessionRoute(),
    billingPlanSelectionRoute(fixture),
    ...seatPurchaseRoutes(fixture),
    paymentMethodSessionRoute(),
  ];
}

/**
 * Resolves a factories API request against a fixture snapshot. Returns `null`
 * when no route matches so the caller can fall through to another matcher.
 */
export function matchFactoryPageFixture(
  url: URL,
  method: string,
  body: Record<string, unknown> | null,
  fixture: FactoriesFixture = defaultFactoriesFixture,
): FixtureResult {
  for (const route of buildRoutes(fixture)) {
    const match = route.pattern.exec(url.pathname);
    if (match) {
      return route.resolve(match, method, body, url);
    }
  }
  return null;
}

/** Response body for `GET /api/v1/users` (`useOrganizationUsers`). */
export function factoriesOrganizationUsersResponse(): FixtureResult {
  return {
    json: {
      users: ORGANIZATION_USERS.map(toStorybookOrganizationUser),
    },
  };
}

/**
 * Convenience for tests that want to exercise the matcher directly. Deep-clones
 * `defaultFactoriesFixture` so mutating calls do not leak between tests.
 */
export async function fetchFactoryPageFixture(
  path: string,
  options?: RequestInit,
  fixture: FactoriesFixture = structuredClone(defaultFactoriesFixture),
): Promise<Response> {
  const url = new URL(path, "http://localhost");
  const method = (options?.method ?? "GET").toUpperCase();
  const body =
    typeof options?.body === "string" && options.body.trim()
      ? (JSON.parse(options.body) as Record<string, unknown>)
      : null;
  const result = matchFactoryPageFixture(url, method, body, fixture);
  if (!result) {
    return new Response(null, { status: 404 });
  }
  return fixtureResponse(result);
}
