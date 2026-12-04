import { useAccount } from "@/contexts/useAccount";
import { useFactories } from "@/hooks/useFactoryData";
import {
  automationsPath,
  factoryAgentMcpConnectionPath,
  factoryAgentPath,
  factoryAgentSkillEditorPath,
  factoryRouteSegment,
  factorySettingsSectionPath,
  factorySettingsWorkspaceGeneralPath,
  type FactorySettingsScope,
} from "../../lib/factoryPagePaths";
import { pickInitialFactory, readLastVisitedFactory } from "../../lib/lastVisitedFactory";
import { Navigate, useLocation, useParams } from "react-router";

type FactorySettingsDestination = {
  scope: FactorySettingsScope;
  section: string;
};

const WORKSPACE_GENERAL: FactorySettingsDestination = { scope: "workspace", section: "general" };
const ORGANIZATION_GENERAL: FactorySettingsDestination = { scope: "organization", section: "general" };

const LEGACY_WORKSPACE_SETTINGS: Record<string, FactorySettingsDestination> = {
  general: { scope: "workspace", section: "general" },
  models: { scope: "workspace", section: "models" },
  usage: { scope: "workspace", section: "usage" },
  spending: { scope: "organization", section: "spending" },
  repositories: { scope: "workspace", section: "repository" },
  repository: { scope: "workspace", section: "repository" },
  profile: { scope: "account", section: "profile" },
  security: { scope: "account", section: "profile" },
  "linked-accounts": { scope: "account", section: "profile" },
  notifications: { scope: "account", section: "notifications" },
  members: { scope: "organization", section: "members" },
  sso: { scope: "organization", section: "sso" },
  integrations: { scope: "organization", section: "integrations" },
  secrets: { scope: "organization", section: "secrets" },
};

const LEGACY_ORGANIZATION_SETTINGS: Record<string, FactorySettingsDestination> = {
  models: { scope: "workspace", section: "models" },
  general: { scope: "organization", section: "general" },
  members: { scope: "organization", section: "members" },
  sso: { scope: "organization", section: "sso" },
  "api-keys": { scope: "organization", section: "api-keys" },
  integrations: { scope: "organization", section: "integrations" },
  spending: { scope: "organization", section: "spending" },
  usage: { scope: "workspace", section: "usage" },
  billing: { scope: "organization", section: "billing" },
  "llm-spend": { scope: "organization", section: "spending" },
  "workspace-usage": { scope: "organization", section: "spending" },
  secrets: { scope: "organization", section: "secrets" },
};

function splitLegacyPath(rest: string | undefined) {
  return rest?.split("/").filter(Boolean) ?? [];
}

function factorySettingsDestination(
  organizationId: string,
  factoryKey: string,
  mapping: Record<string, FactorySettingsDestination>,
  rest: string | undefined,
  fallback: FactorySettingsDestination,
) {
  const [section, ...detailSegments] = splitLegacyPath(rest);
  const mappedDestination = section ? mapping[section] : undefined;
  const destination = mappedDestination ?? fallback;
  const basePath = factorySettingsSectionPath(organizationId, factoryKey, destination.scope, destination.section);
  if (!mappedDestination || detailSegments.length === 0) {
    return basePath;
  }
  return `${basePath}/${detailSegments.join("/")}`;
}

export function LegacyFactorySettingsRedirect() {
  const {
    organizationId,
    factoryKey,
    "*": rest,
  } = useParams<{
    organizationId: string;
    factoryKey: string;
    "*": string;
  }>();
  const location = useLocation();

  if (!organizationId || !factoryKey) {
    return <Navigate to="/" replace />;
  }

  // Automations moved out of settings entirely, so this legacy bookmark
  // (`/settings/automations`) skips the settings destination map and opens
  // the factory nav Automations tab instead.
  const [section] = splitLegacyPath(rest);
  if (section === "automations") {
    return <Navigate to={`${automationsPath(organizationId, factoryKey)}${location.search}`} replace />;
  }

  const destination = factorySettingsDestination(
    organizationId,
    factoryKey,
    LEGACY_WORKSPACE_SETTINGS,
    rest,
    WORKSPACE_GENERAL,
  );
  return <Navigate to={`${destination}${location.search}${location.hash}`} replace />;
}

/** Old `/settings/workspace/automations` URLs. Send the user to the factory nav Automations tab. */
export function WorkspaceAutomationsSettingsRedirect() {
  const { organizationId, factoryKey } = useParams<{ organizationId: string; factoryKey: string }>();
  const location = useLocation();

  if (!organizationId || !factoryKey) {
    return <Navigate to="/" replace />;
  }

  return <Navigate to={`${automationsPath(organizationId, factoryKey)}${location.search}`} replace />;
}

/** Old `/settings/workspace/agent` URLs. Send the user to the workspace Agent page. */
export function WorkspaceAgentSettingsRedirect() {
  const { organizationId, factoryKey } = useParams<{ organizationId: string; factoryKey: string }>();
  const location = useLocation();

  if (!organizationId || !factoryKey) {
    return <Navigate to="/" replace />;
  }

  return <Navigate to={`${factoryAgentPath(organizationId, factoryKey)}${location.search}`} replace />;
}

/** Preserve bookmarks for GitHub sync after its move to Agent. */
export function WorkspaceGitHubSyncSettingsRedirect() {
  const { organizationId, factoryKey } = useParams<{ organizationId: string; factoryKey: string }>();
  const location = useLocation();

  if (!organizationId || !factoryKey) {
    return <Navigate to="/" replace />;
  }

  return <Navigate to={`${factoryAgentPath(organizationId, factoryKey)}${location.search}#github-sync`} replace />;
}

/** Old `/settings/workspace/mcp/:resourceId` URLs. Send the user to the Agent MCP page. */
export function WorkspaceAgentMcpConnectionRedirect() {
  const { organizationId, factoryKey, resourceId } = useParams<{
    organizationId: string;
    factoryKey: string;
    resourceId: string;
  }>();
  const location = useLocation();

  if (!organizationId || !factoryKey || !resourceId) {
    return <Navigate to="/" replace />;
  }

  return (
    <Navigate
      to={`${factoryAgentMcpConnectionPath(organizationId, factoryKey, resourceId)}${location.search}`}
      replace
    />
  );
}

/** Old `/settings/workspace/skills/:resourceId` URLs. Send the user to the Agent skill editor. */
export function WorkspaceAgentSkillRedirect() {
  const { organizationId, factoryKey, resourceId } = useParams<{
    organizationId: string;
    factoryKey: string;
    resourceId?: string;
  }>();
  const location = useLocation();

  if (!organizationId || !factoryKey) {
    return <Navigate to="/" replace />;
  }

  return (
    <Navigate to={`${factoryAgentSkillEditorPath(organizationId, factoryKey, resourceId)}${location.search}`} replace />
  );
}

export function LegacyFactoryOrganizationSettingsRedirect() {
  const {
    organizationId,
    factoryKey,
    "*": rest,
  } = useParams<{
    organizationId: string;
    factoryKey: string;
    "*": string;
  }>();
  const location = useLocation();

  if (!organizationId || !factoryKey) {
    return <Navigate to="/" replace />;
  }

  const destination = factorySettingsDestination(
    organizationId,
    factoryKey,
    LEGACY_ORGANIZATION_SETTINGS,
    rest,
    ORGANIZATION_GENERAL,
  );
  return <Navigate to={`${destination}${location.search}${location.hash}`} replace />;
}

export function LegacyOrganizationSettingsRedirect({ destination = "general" }: { destination?: string }) {
  const { organizationId, "*": rest } = useParams<{ organizationId: string; "*": string }>();
  const { account } = useAccount();
  const { data: factories = [], isLoading } = useFactories(organizationId ?? "");
  const location = useLocation();

  if (!organizationId) {
    return <Navigate to="/" replace />;
  }

  if (isLoading) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-background text-foreground">
        <p className="text-[13px] text-muted-foreground">Loading settings…</p>
      </div>
    );
  }

  const lastVisitedId = account?.id ? readLastVisitedFactory(account.id, organizationId) : null;
  const factory = pickInitialFactory(factories, lastVisitedId);
  if (!factory?.key) {
    return <Navigate to={`/${organizationId}/workspaces`} replace />;
  }

  const targetRest = rest || destination;
  const path = factorySettingsDestination(
    organizationId,
    factoryRouteSegment(factory),
    LEGACY_ORGANIZATION_SETTINGS,
    targetRest,
    ORGANIZATION_GENERAL,
  );
  return <Navigate to={`${path}${location.search}`} replace />;
}

export function LegacyFactorySettingsIndexRedirect() {
  const { organizationId, factoryKey } = useParams<{ organizationId: string; factoryKey: string }>();
  const location = useLocation();
  if (!organizationId || !factoryKey) {
    return <Navigate to="/" replace />;
  }
  return (
    <Navigate to={`${factorySettingsWorkspaceGeneralPath(organizationId, factoryKey)}${location.search}`} replace />
  );
}

/** Old workspace Spending URLs. Send the user to Organization Spending. */
export function WorkspaceSpendingRedirect() {
  const { pathname, search } = useLocation();
  const target = pathname.replace(/\/workspace\/spending\/?$/, "/organization/spending");
  return <Navigate to={`${target}${search}`} replace />;
}

/** Old Organization Usage URLs. Send the user to Workspace Usage. */
export function OrganizationUsageRedirect() {
  const { pathname, search } = useLocation();
  const target = pathname
    .replace(/\/organization\/usage\/?$/, "/workspace/usage")
    .replace(/\/settings\/usage\/?$/, "/settings/workspace/usage");
  return <Navigate to={`${target}${search}`} replace />;
}

/** Old Linked accounts URL. Send the user to Profile. */
export function AccountLinkedAccountsRedirect() {
  const { pathname, search } = useLocation();
  return <Navigate to={`${pathname.replace(/\/linked-accounts\/?$/, "/profile")}${search}`} replace />;
}

/** Preserve bookmarks for the former organization model settings page. */
export function OrganizationModelsRedirect() {
  const { organizationId, factoryKey } = useParams<{ organizationId: string; factoryKey: string }>();
  const location = useLocation();
  if (!organizationId || !factoryKey) return <Navigate to="/" replace />;
  const destination = factorySettingsSectionPath(organizationId, factoryKey, "workspace", "models");
  return <Navigate to={`${destination}${location.search}${location.hash}`} replace />;
}
