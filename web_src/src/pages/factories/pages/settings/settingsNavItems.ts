import type { ComponentType } from "react";
import type { LucideProps } from "lucide-react";
import {
  Activity,
  BarChart3,
  Bell,
  CircleDollarSign,
  CircleUser,
  Cpu,
  Grid3x3,
  Key,
  KeyRound,
  Plug,
  Receipt,
  Server,
  Settings,
  Users,
  Webhook,
} from "lucide-react";

import type { FactorySettingsScope } from "../../lib/factoryPagePaths";
import { ClaudeSettingsIcon, CodexSettingsIcon, CursorSettingsIcon } from "./settingsServiceIcons";

export type FactorySettingsSection =
  | "general"
  | "profile"
  | "security"
  | "notifications"
  | "codex-usage"
  | "claude-code"
  | "cursor"
  | "repository"
  | "superplane-mcp-server"
  | "mcp"
  | "skills"
  | "models"
  | "model-status"
  | "spending"
  | "usage"
  | "billing"
  | "members"
  | "sso"
  | "fleets"
  | "integrations"
  | "api-keys"
  | "secrets"
  | "webhooks";

export interface FactorySettingsNavItem {
  id: string;
  label: string;
  Icon: ComponentType<LucideProps>;
  scope: FactorySettingsScope;
  section: FactorySettingsSection;
  /**
   * Searchable page content: field labels, card titles, and short aliases.
   * Find settings matches these in addition to the nav label and group label.
   */
  keywords?: string[];
  /**
   * When set, hide this item unless the current user can perform the action.
   * Account pages stay ungated.
   */
  permission?: { resource: string; action: string };
}

export type FactorySettingsNavGroupId = FactorySettingsScope | "subscriptions";

export interface FactorySettingsNavGroup {
  id: FactorySettingsNavGroupId;
  label: string;
  items: FactorySettingsNavItem[];
}

export const FACTORY_SETTINGS_NAV_GROUPS: FactorySettingsNavGroup[] = [
  {
    id: "account",
    label: "Account",
    items: [
      {
        id: "account-profile",
        label: "Account",
        Icon: CircleUser,
        scope: "account",
        section: "profile",
        keywords: [
          "identity",
          "name",
          "primary email",
          "avatar",
          "appearance",
          "theme",
          "light",
          "dark",
          "system",
          "associated accounts",
          "linked accounts",
          "velocity",
          "pull requests",
          "preferences",
          "profile",
          "security",
          "password",
          "token",
          "access",
          "github",
          "sign in methods",
          "personal tokens",
          "cli",
          "api",
        ],
      },
      {
        id: "account-notifications",
        label: "Notifications",
        Icon: Bell,
        scope: "account",
        section: "notifications",
        keywords: [
          "email",
          "send task emails",
          "task emails",
          "events",
          "mentions",
          "comments",
          "task owner",
          "artifacts",
          "review requests",
          "status changes",
          "workspaces",
          "all workspaces",
          "selected workspaces",
        ],
      },
    ],
  },
  {
    id: "subscriptions",
    label: "Subscriptions",
    items: [
      {
        id: "account-codex-usage",
        label: "Codex",
        Icon: CodexSettingsIcon,
        scope: "account",
        section: "codex-usage",
        keywords: ["chatgpt", "subscription", "quota", "remaining", "limits"],
      },
      {
        id: "account-claude-code",
        label: "Claude Code",
        Icon: ClaudeSettingsIcon,
        scope: "account",
        section: "claude-code",
        keywords: ["claude", "anthropic", "subscription", "setup-token", "oauth", "token"],
      },
      {
        id: "account-cursor",
        label: "Grok Build",
        Icon: CursorSettingsIcon,
        scope: "account",
        section: "cursor",
        keywords: ["cursor", "personal connection", "subscription", "sign-in"],
      },
    ],
  },
  {
    id: "workspace",
    label: "Workspace",
    items: [
      {
        id: "workspace-general",
        label: "General",
        Icon: Grid3x3,
        scope: "workspace",
        section: "general",
        permission: { resource: "factories", action: "update" },
        keywords: [
          "name",
          "workspace key",
          "key",
          "slug",
          "description",
          "task identifier",
          "task ids",
          "danger zone",
          "delete workspace",
        ],
      },
      {
        id: "workspace-models",
        label: "Models",
        Icon: Cpu,
        scope: "workspace",
        section: "models",
        permission: { resource: "factories", action: "read" },
        keywords: [
          "llm",
          "ai",
          "allowlist",
          "claude",
          "openai",
          "openrouter",
          "anthropic",
          "use your keys",
          "byok",
          "your keys",
          "your api key",
          "chatgpt",
          "subscription",
          "superplane",
          "inherit",
          "select models",
        ],
      },
      {
        id: "workspace-superplane-mcp-server",
        label: "MCP Server",
        Icon: Server,
        scope: "workspace",
        section: "superplane-mcp-server",
        permission: { resource: "factories", action: "update" },
        keywords: [
          "superplane mcp",
          "mcp server",
          "mcp client",
          "grok build",
          "cursor",
          "claude code",
          "vscode",
          "editor",
          "ide",
          "inbound",
          "connect client",
        ],
      },
      {
        id: "workspace-webhooks",
        label: "Webhooks",
        Icon: Webhook,
        scope: "workspace",
        section: "webhooks",
        permission: { resource: "factories", action: "read" },
        keywords: ["webhook url", "secret", "signature", "bearer token", "jira", "intake", "trigger"],
      },
      {
        id: "workspace-usage",
        label: "Usage",
        Icon: Receipt,
        scope: "workspace",
        section: "usage",
        permission: { resource: "org", action: "read" },
        keywords: ["usage", "cost", "tokens", "vm time", "task spend", "your keys", "model", "machine"],
      },
    ],
  },
  {
    id: "organization",
    label: "Organization",
    items: [
      {
        id: "organization-general",
        label: "General",
        Icon: Settings,
        scope: "organization",
        section: "general",
        permission: { resource: "org", action: "read" },
        keywords: ["name", "organization slug", "slug", "workspace url"],
      },
      {
        id: "organization-members",
        label: "Members",
        Icon: Users,
        scope: "organization",
        section: "members",
        permission: { resource: "members", action: "read" },
        keywords: ["invite", "copy link", "people", "team", "role", "email", "name", "remove", "owner", "admin"],
      },
      {
        id: "organization-sso",
        label: "Single Sign-On",
        Icon: KeyRound,
        scope: "organization",
        section: "sso",
        permission: { resource: "sso", action: "read" },
        keywords: ["sso", "saml", "oidc", "okta", "scim", "single sign-on", "identity provider"],
      },
      {
        id: "organization-fleets",
        label: "Fleets",
        Icon: Server,
        scope: "organization",
        section: "fleets",
        permission: { resource: "org", action: "read" },
        keywords: ["runners", "capacity", "self-hosted", "registration", "machines"],
      },
      {
        id: "organization-integrations",
        label: "Integrations",
        Icon: Plug,
        scope: "organization",
        section: "integrations",
        permission: { resource: "integrations", action: "read" },
        keywords: ["connect", "filter integrations", "github", "slack", "request it"],
      },
      {
        id: "organization-model-status",
        label: "Model status",
        Icon: Activity,
        scope: "organization",
        section: "model-status",
        permission: { resource: "org", action: "read" },
        keywords: [
          "availability",
          "hosted models",
          "anthropic",
          "openai",
          "openrouter",
          "score",
          "degraded",
          "unavailable",
        ],
      },
      {
        id: "organization-api-keys",
        label: "API keys",
        Icon: KeyRound,
        scope: "organization",
        section: "api-keys",
        permission: { resource: "api_keys", action: "read" },
        keywords: [
          "create api key",
          "programmatic access",
          "name",
          "description",
          "role",
          "access",
          "expiration",
          "organization-wide",
          "selected apps",
          "credentials",
          "token",
        ],
      },
      {
        id: "organization-secrets",
        label: "Secrets",
        Icon: Key,
        scope: "organization",
        section: "secrets",
        permission: { resource: "secrets", action: "read" },
        keywords: ["create secret", "secret name", "key-value pairs", "credentials", "env"],
      },
      {
        id: "organization-billing",
        label: "Billing",
        Icon: CircleDollarSign,
        scope: "organization",
        section: "billing",
        permission: { resource: "org", action: "read" },
        keywords: [
          "billing",
          "credit",
          "hosted credit",
          "invoices",
          "trial credit",
          "included usage",
          "top-up credit",
          "remaining hosted credit",
          "superplane grant",
          "purchased hosted credit",
          "buy more",
        ],
      },
      {
        id: "organization-spending",
        label: "Spending",
        Icon: BarChart3,
        scope: "organization",
        section: "spending",
        permission: { resource: "org", action: "read" },
        keywords: [
          "usage",
          "cost",
          "tokens",
          "vm time",
          "estimated spend",
          "by model",
          "by machine type",
          "model usage",
          "vm usage",
        ],
      },
    ],
  },
];

export const FACTORY_SETTINGS_NAV_ITEMS = FACTORY_SETTINGS_NAV_GROUPS.flatMap((group) => group.items);

const BILLING_PRODUCT_SETTINGS_NAV_ITEM_IDS = new Set(["organization-billing"]);

/** Drops Billing when product billing is off. Usage reports stay. */
export function omitFactorySettingsBillingItem(groups: FactorySettingsNavGroup[]): FactorySettingsNavGroup[] {
  return groups
    .map((group) => ({
      ...group,
      items: group.items.filter((item) => !BILLING_PRODUCT_SETTINGS_NAV_ITEM_IDS.has(item.id)),
    }))
    .filter((group) => group.items.length > 0);
}

/**
 * Filters settings nav groups for the Find settings field.
 * Matches item labels, indexed page content, and group labels (group match keeps all items).
 */
export function filterFactorySettingsNavGroups(
  groups: FactorySettingsNavGroup[],
  query: string,
): FactorySettingsNavGroup[] {
  const normalized = query.trim().toLowerCase();
  if (!normalized) {
    return groups;
  }

  return groups
    .map((group) => {
      if (group.label.toLowerCase().includes(normalized)) {
        return group;
      }

      const items = group.items.filter((item) => navItemMatchesQuery(item, normalized));
      return { ...group, items };
    })
    .filter((group) => group.items.length > 0);
}

function navItemSearchText(item: FactorySettingsNavItem): string {
  return [item.label, ...(item.keywords ?? [])].join(" ").toLowerCase();
}

function navItemMatchesQuery(item: FactorySettingsNavItem, normalizedQuery: string): boolean {
  const haystack = navItemSearchText(item);
  if (haystack.includes(normalizedQuery)) {
    return true;
  }

  const words = normalizedQuery.split(/\s+/).filter(Boolean);
  return words.length > 1 && words.every((word) => haystack.includes(word));
}

export function factorySettingsRouteFromPathname(pathname: string) {
  const segments = pathname.split("/").filter(Boolean);
  const settingsIndex = segments.lastIndexOf("settings");
  if (settingsIndex === -1) {
    return undefined;
  }

  const scope = segments[settingsIndex + 1];
  const section = segments[settingsIndex + 2];
  return FACTORY_SETTINGS_NAV_ITEMS.find((item) => item.scope === scope && item.section === section);
}

export function filterFactorySettingsNavGroupsByPermission(
  groups: FactorySettingsNavGroup[],
  canAct: (resource: string, action: string) => boolean,
  permissionsLoading: boolean,
): FactorySettingsNavGroup[] {
  if (permissionsLoading) {
    return groups;
  }

  return groups
    .map((group) => ({
      ...group,
      items: group.items.filter((item) => {
        if (!item.permission) {
          return true;
        }
        return canAct(item.permission.resource, item.permission.action);
      }),
    }))
    .filter((group) => group.items.length > 0);
}
