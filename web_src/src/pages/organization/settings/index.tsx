import { Routes, Route, Navigate, Link, useLocation, matchPath } from "react-router";
import type { ReactElement } from "react";
import { Sidebar, SidebarBody, SidebarSection } from "../../../components/Sidebar/sidebar";
import { General } from "./General";
import { Groups } from "./Groups";
import { Roles } from "./Roles";
import { GroupMembersPage } from "./GroupMembersPage";
import { CreateGroupPage } from "./CreateGroupPage";
import { CreateRolePage } from "./CreateRolePage";
import { Profile } from "./Profile";
import { Notifications } from "./Notifications";
import { useOrganization } from "../../../hooks/useOrganizationData";
import { useAccount } from "../../../contexts/useAccount";
import { useParams } from "react-router";
import { Members } from "./Members";
import { SsoSettingsScreen } from "@/pages/factories/pages/settings/sso/FactorySettingsSsoPage";
import { Integrations } from "./Integrations";
import { Secrets } from "./Secrets";
import { SecretDetail } from "./SecretDetail";
import { APIKeys } from "./ApiKeys";
import { APIKeyDetail } from "./ApiKeyDetail";
import SuperplaneLogo from "@/assets/superplane.svg";
import { submitSignOut } from "@/lib/signOut";
import { cn } from "@/lib/utils";
import { appDarkModeClasses } from "@/lib/appDarkModeClasses";
import {
  CircleUser,
  Home,
  Key,
  KeyRound,
  Lock,
  LogOut,
  Menu,
  Plug,
  Settings,
  Shield,
  User as UserIcon,
  Users,
} from "lucide-react";
import type { LucideIcon } from "lucide-react";
import { usePermissions } from "@/contexts/usePermissions";
import { PermissionTooltip, RequireAnyPermission, RequirePermission } from "@/components/PermissionGate";
import { RequireExperimentalFeature } from "@/components/RequireExperimentalFeature";
import { FEATURE_FACTORIES } from "@/lib/experimentalFeatures";
import { useExperimentalFeature } from "@/hooks/useExperimentalFeature";
import { factoryListPath } from "@/pages/factories/lib/factoryPagePaths";
import { IntegrationDetailsRoute } from "./components/IntegrationDetailsRoute";
import { IntegrationSetup } from "./components/IntegrationSetup";
import { IntegrationSetupReturn } from "./components/IntegrationSetupReturn";
import { ThemePreferenceControl } from "@/components/ThemePreferenceControl";
import { Server } from "lucide-react";
import { useOrganizationFleetAccess } from "@/hooks/useOrganizationFleetManagement";
import { OrganizationFleets, OrganizationFleetDetails } from "./fleets/OrganizationFleets";
import { Button } from "@/components/ui/button";
import { useIsMobile } from "@/hooks/use-mobile";
import { Sheet, SheetClose, SheetContent, SheetDescription, SheetTitle, SheetTrigger } from "@/ui/sheet";

function settingsSidebarNavLinkClass(active: boolean) {
  return cn(
    "group flex items-center gap-2 rounded-md px-1.5 py-1 text-sm font-medium transition-colors",
    active
      ? "bg-sky-100 text-gray-800 dark:bg-gray-800 dark:text-gray-100"
      : "text-gray-500 hover:bg-sky-100 hover:text-gray-800 dark:text-gray-400 dark:hover:bg-gray-800 dark:hover:text-gray-100",
  );
}

function settingsSidebarNavIconClass(active: boolean) {
  return cn(
    "text-gray-500 transition-colors group-hover:text-gray-800 dark:text-gray-400 dark:group-hover:text-gray-100",
    active && "text-gray-800 dark:text-gray-100",
  );
}

export function OrganizationSettings() {
  const location = useLocation();
  const isMobile = useIsMobile();
  const { account: user, loading: userLoading } = useAccount();
  const { organizationId } = useParams<{ organizationId: string }>();
  const isIntegrationSetupRoute = Boolean(
    matchPath({ path: "/:organizationId/settings/integrations/:integrationName/setup", end: true }, location.pathname),
  );
  const { hasPermission, isLoading: permissionsLoading } = usePermissions();
  const { has: hasExperimentalFeature } = useExperimentalFeature(organizationId);
  const factoriesEnabled = hasExperimentalFeature(FEATURE_FACTORIES);
  const fleetAccess = useOrganizationFleetAccess(organizationId || "");

  // Use React Query hook for organization data
  const { data: organization, isLoading: loading, error } = useOrganization(organizationId || "");

  if (userLoading) {
    return (
      <div className="flex justify-center items-center h-screen">
        <p className="text-gray-500 dark:text-gray-400">Loading user...</p>
      </div>
    );
  }

  if (!organizationId) {
    return (
      <div className="flex justify-center items-center h-screen">
        <p className="text-gray-500 dark:text-gray-400">Organization not found</p>
      </div>
    );
  }

  if (loading) {
    return (
      <div className="flex justify-center items-center h-screen">
        <p className="text-gray-500 dark:text-gray-400">Loading organization...</p>
      </div>
    );
  }

  if (error || (!loading && !organization)) {
    return (
      <div className="flex justify-center items-center h-screen">
        <p className="text-gray-500 dark:text-gray-400">
          {error instanceof Error ? error.message : "Organization not found"}
        </p>
      </div>
    );
  }

  type NavLink = {
    id: string;
    label: string;
    href?: string;
    action?: () => void;
    Icon: LucideIcon;
    permission?: { resource: string; action: string };
  };

  const sectionIds = [
    "profile",
    "general",
    "members",
    "sso",
    "groups",
    "roles",
    "integrations",
    "secrets",
    "api-keys",
    "fleets",
  ];
  const pathSegments = location.pathname?.split("/").filter(Boolean) || [];
  const settingsIndex = pathSegments.indexOf("settings");
  const segmentsAfterSettings = settingsIndex >= 0 ? pathSegments.slice(settingsIndex + 1) : [];
  const isFleetDetail = segmentsAfterSettings[0] === "fleets" && segmentsAfterSettings.length > 1;
  const currentSection = segmentsAfterSettings.includes("create-role")
    ? "roles"
    : segmentsAfterSettings.includes("create-group")
      ? "groups"
      : segmentsAfterSettings.find((segment) => sectionIds.includes(segment)) ||
        (sectionIds.includes(pathSegments[pathSegments.length - 1])
          ? pathSegments[pathSegments.length - 1]
          : "general");

  const organizationName = organization?.metadata?.name || "Organization";
  const userName = user?.name || "My Account";
  const userEmail = user?.email || "";

  const homeHref = factoriesEnabled ? factoryListPath(organizationId) : `/${organizationId}`;
  const organizationLinks: NavLink[] = [
    ...(fleetAccess.showNavigation
      ? [
          {
            id: "fleets",
            label: "Fleets",
            href: `/${organizationId}/settings/fleets`,
            Icon: Server,
            permission: { resource: "org", action: "read" },
          },
        ]
      : []),
    ...(factoriesEnabled
      ? []
      : [
          {
            id: "canvases",
            label: "Apps",
            href: `/${organizationId}`,
            Icon: Home,
            permission: { resource: "canvases", action: "read" },
          },
        ]),
    {
      id: "general",
      label: "Settings",
      href: `/${organizationId}/settings/general`,
      Icon: Settings,
      permission: { resource: "org", action: "read" },
    },
    {
      id: "members",
      label: "Members",
      href: `/${organizationId}/settings/members`,
      Icon: UserIcon,
      permission: { resource: "members", action: "read" },
    },
    {
      id: "sso",
      label: "Single Sign-On",
      href: `/${organizationId}/settings/sso`,
      Icon: Shield,
      permission: { resource: "sso", action: "read" },
    },
    {
      id: "api-keys",
      label: "API Keys",
      href: `/${organizationId}/settings/api-keys`,
      Icon: KeyRound,
      permission: { resource: "api_keys", action: "read" },
    },
    {
      id: "groups",
      label: "Groups",
      href: `/${organizationId}/settings/groups`,
      Icon: Users,
      permission: { resource: "groups", action: "read" },
    },
    {
      id: "roles",
      label: "Roles",
      href: `/${organizationId}/settings/roles`,
      Icon: Shield,
      permission: { resource: "roles", action: "read" },
    },
    {
      id: "integrations",
      label: "Integrations",
      href: `/${organizationId}/settings/integrations`,
      Icon: Plug,
      permission: { resource: "integrations", action: "read" },
    },
    {
      id: "secrets",
      label: "Secrets",
      href: `/${organizationId}/settings/secrets`,
      Icon: Key,
      permission: { resource: "secrets", action: "read" },
    },
  ];

  const userLinks: NavLink[] = [
    { id: "profile", label: "Profile", href: `/${organizationId}/settings/profile`, Icon: CircleUser },
    { id: "sign-out", label: "Sign Out", action: () => submitSignOut(), Icon: LogOut },
  ];

  const isLinkActive = (link: NavLink) => {
    if (link.id === "canvases") {
      return location.pathname === `/${organizationId}`;
    }
    if (link.id === "sign-out") {
      return false;
    }
    if (link.id === "integrations" && currentSection === "integrations") {
      return true;
    }
    if (link.id === "secrets" && currentSection === "secrets") {
      return true;
    }
    if (link.id === "api-keys" && currentSection === "api-keys") {
      return true;
    }
    return currentSection === link.id;
  };

  const canAccessLink = (link: NavLink) => {
    if (!link.permission) return true;
    if (permissionsLoading) return true;
    return hasPermission(link.permission.resource, link.permission.action);
  };

  const sectionMeta: Record<
    string,
    {
      title: string;
      description: string;
    }
  > = {
    fleets: { title: "Fleets", description: "Manage organization fleets and directly connected runners." },
    general: {
      title: "Settings",
      description: "Manage your organization basics.",
    },
    members: {
      title: "Members",
      description: "Invite people and manage who has access to this organization.",
    },
    sso: {
      title: "Single Sign-On",
      description: "Connect one identity provider for this organization.",
    },
    groups: {
      title: "Groups",
      description: "Organize members into groups to simplify permissions and collaboration.",
    },
    roles: {
      title: "Roles",
      description: "Define fine-grained access by creating and assigning roles.",
    },
    integrations: {
      title: "Integrations",
      description: "Connect external tools and services to extend SuperPlane.",
    },
    secrets: {
      title: "Secrets",
      description: "Store and manage secrets.",
    },
    "api-keys": {
      title: "API Keys",
      description: "Create and manage API keys for programmatic access.",
    },
    profile: {
      title: "Profile",
      description: "Update your personal account information and preferences.",
    },
  };

  const activeMeta = sectionMeta[currentSection] || {
    title: "Organization",
    description: "Manage your organization configuration and resources.",
  };

  const closeMenuOnSelect = (link: ReactElement) =>
    isMobile ? (
      <SheetClose key={link.key} asChild>
        {link}
      </SheetClose>
    ) : (
      link
    );

  const sidebar = (
    <Sidebar
      aria-label="Organization settings"
      className={cn(
        isMobile ? "flex-1" : cn("w-60 shrink-0 border-r bg-white", appDarkModeClasses.sidebarEdge),
        appDarkModeClasses.surface,
      )}
    >
      <SidebarBody>
        <SidebarSection className="px-4 py-2.5">
          {closeMenuOnSelect(
            <Link
              to={homeHref}
              className="block h-7 w-7"
              aria-label={factoriesEnabled ? "Go to Workspaces" : "Go to Apps"}
            >
              <img
                src={SuperplaneLogo}
                alt="SuperPlane"
                className="h-7 w-7 object-contain dark:brightness-0 dark:invert"
              />
            </Link>,
          )}
        </SidebarSection>
        <SidebarSection className={cn("border-t p-4", appDarkModeClasses.sidebarDivider)}>
          <div>
            <p className="inline rounded bg-gray-800 px-1 py-0.5 text-[11px] font-semibold uppercase tracking-wide text-gray-100 dark:bg-gray-300 dark:text-gray-950">
              Org
            </p>
            <p className="mt-2 truncate text-sm font-semibold text-gray-800 dark:text-gray-100">{organizationName}</p>
            <div className="mt-3 flex flex-col">
              {organizationLinks.map((link) => {
                const allowed = canAccessLink(link);

                if (!allowed) {
                  return (
                    <PermissionTooltip
                      key={link.id}
                      allowed={false}
                      message={`You don't have permission to view ${link.label.toLowerCase()}.`}
                      className="w-full"
                    >
                      <button
                        type="button"
                        disabled
                        className={cn(
                          "group flex w-full items-center gap-2 rounded-md px-1.5 py-1 text-sm font-medium transition-colors",
                          "cursor-not-allowed text-gray-500 opacity-60 hover:bg-transparent hover:text-gray-500 dark:text-gray-400 dark:hover:bg-transparent dark:hover:text-gray-400",
                        )}
                      >
                        <link.Icon size={16} className="text-gray-500 dark:text-gray-400" />
                        <span className="truncate">{link.label}</span>
                        <Lock size={12} className="ml-auto text-gray-400" />
                      </button>
                    </PermissionTooltip>
                  );
                }

                if (link.href) {
                  return closeMenuOnSelect(
                    <Link key={link.id} to={link.href} className={settingsSidebarNavLinkClass(isLinkActive(link))}>
                      <link.Icon size={16} className={settingsSidebarNavIconClass(isLinkActive(link))} />
                      <span className="truncate">{link.label}</span>
                    </Link>,
                  );
                }

                return (
                  <button
                    key={link.id}
                    type="button"
                    onClick={link.action}
                    className={settingsSidebarNavLinkClass(isLinkActive(link))}
                  >
                    <link.Icon size={16} className={settingsSidebarNavIconClass(isLinkActive(link))} />
                    <span className="truncate">{link.label}</span>
                  </button>
                );
              })}
            </div>
          </div>
        </SidebarSection>

        <SidebarSection className={cn("border-t p-4", appDarkModeClasses.sidebarDivider)}>
          <div>
            <p className="inline rounded bg-sky-500 px-1 py-0.5 text-[11px] font-semibold uppercase tracking-wide text-white dark:bg-sky-300 dark:text-sky-950">
              You
            </p>
            <div className="mt-2">
              <p className="truncate text-sm font-semibold text-gray-800 dark:text-gray-100">{userName}</p>
              <p className="truncate text-[13px] font-medium text-gray-500 dark:text-gray-400">{userEmail}</p>
            </div>
            <div className="mt-3 flex flex-col">
              {userLinks.map((link) =>
                link.href ? (
                  closeMenuOnSelect(
                    <Link key={link.id} to={link.href} className={settingsSidebarNavLinkClass(isLinkActive(link))}>
                      <link.Icon size={16} className={settingsSidebarNavIconClass(isLinkActive(link))} />
                      <span className="truncate">{link.label}</span>
                    </Link>,
                  )
                ) : (
                  <button
                    key={link.id}
                    type="button"
                    onClick={link.action}
                    className={settingsSidebarNavLinkClass(isLinkActive(link))}
                  >
                    <link.Icon size={16} className={settingsSidebarNavIconClass(isLinkActive(link))} />
                    <span className="truncate">{link.label}</span>
                  </button>
                ),
              )}
              <ThemePreferenceControl />
            </div>
          </div>
        </SidebarSection>
      </SidebarBody>
    </Sidebar>
  );

  return (
    <div className="flex h-dvh bg-gray-50 md:h-screen dark:bg-gray-900">
      {!isMobile && sidebar}
      <div
        className={cn(
          "min-w-0 flex-1 overflow-auto bg-slate-100 md:[scrollbar-gutter:stable]",
          appDarkModeClasses.surface,
        )}
      >
        <div
          className={cn(
            "mx-auto w-full px-4 pt-4 pb-8 md:px-8 md:pt-10",
            isIntegrationSetupRoute ? "max-w-6xl" : "max-w-3xl",
          )}
        >
          {isMobile && (
            <Sheet>
              <SheetTrigger asChild>
                <Button type="button" variant="outline" className="mb-4 h-11" aria-label="Open settings menu">
                  <Menu className="size-4" aria-hidden="true" />
                  Settings menu
                </Button>
              </SheetTrigger>
              <SheetContent
                side="left"
                className={cn(
                  "flex max-w-80 flex-col gap-0 p-0 [&>button.absolute]:top-2 [&>button.absolute]:right-2 [&>button.absolute]:grid [&>button.absolute]:size-11 [&>button.absolute]:place-items-center",
                  appDarkModeClasses.surface,
                )}
              >
                <SheetTitle className="px-4 py-4 pr-14">Organization settings</SheetTitle>
                <SheetDescription className="sr-only">Select a settings page to open.</SheetDescription>
                {sidebar}
              </SheetContent>
            </Sheet>
          )}
          {!isFleetDetail && (
            <div className="pb-8">
              <h1 className={cn("!text-2xl font-medium text-gray-900", appDarkModeClasses.textPrimary)}>
                {activeMeta.title}
              </h1>
              <p className={cn("mt-2 text-sm text-gray-800", appDarkModeClasses.textSecondary)}>
                {activeMeta.description}
              </p>
            </div>
          )}
          <Routes>
            <Route
              path="fleets"
              element={
                <RequirePermission resource="org" action="read">
                  <OrganizationFleets
                    key={organizationId}
                    organizationId={organizationId}
                    basePath={`/${organizationId}/settings/fleets`}
                  />
                </RequirePermission>
              }
            />
            <Route
              path="fleets/:fleetId"
              element={
                <RequirePermission resource="org" action="read">
                  <OrganizationFleetDetails
                    organizationId={organizationId}
                    basePath={`/${organizationId}/settings/fleets`}
                  />
                </RequirePermission>
              }
            />
            <Route
              path="fleets/:fleetId/runners/:runnerId"
              element={
                <RequirePermission resource="org" action="read">
                  <Navigate to="../.." relative="path" replace />
                </RequirePermission>
              }
            />
            <Route path="" element={<Navigate to="general" replace />} />
            <Route
              path="general"
              element={
                <RequirePermission resource="org" action="read">
                  {organization ? (
                    <General organization={organization} />
                  ) : (
                    <div className="flex justify-center items-center h-32">
                      <p className="text-gray-500 dark:text-gray-400">Loading...</p>
                    </div>
                  )}
                </RequirePermission>
              }
            />
            <Route
              path="members"
              element={
                <RequirePermission resource="members" action="read">
                  <Members organizationId={organizationId || ""} />
                </RequirePermission>
              }
            />
            <Route
              path="sso"
              element={
                <RequirePermission resource="sso" action="read">
                  <SsoSettingsScreen organizationId={organizationId || ""} />
                </RequirePermission>
              }
            />
            <Route
              path="groups"
              element={
                <RequirePermission resource="groups" action="read">
                  <Groups organizationId={organizationId || ""} />
                </RequirePermission>
              }
            />
            <Route
              path="roles"
              element={
                <RequirePermission resource="roles" action="read">
                  <Roles organizationId={organizationId || ""} />
                </RequirePermission>
              }
            />
            <Route
              path="integrations"
              element={
                <RequirePermission resource="integrations" action="read">
                  <Integrations organizationId={organizationId || ""} />
                </RequirePermission>
              }
            />
            <Route
              path="integrations/:integrationName/setup"
              element={
                <RequireAnyPermission
                  checks={[
                    { resource: "integrations", action: "create" },
                    { resource: "integrations", action: "update" },
                  ]}
                >
                  <IntegrationSetup organizationId={organizationId || ""} />
                </RequireAnyPermission>
              }
            />
            <Route
              path="integrations/:integrationId"
              element={
                <IntegrationSetupReturn organizationId={organizationId || ""}>
                  <RequirePermission resource="integrations" action="read">
                    <IntegrationDetailsRoute organizationId={organizationId || ""} />
                  </RequirePermission>
                </IntegrationSetupReturn>
              }
            />
            <Route
              path="secrets"
              element={
                <RequirePermission resource="secrets" action="read">
                  <Secrets organizationId={organizationId || ""} />
                </RequirePermission>
              }
            />
            <Route
              path="groups/:groupName/members"
              element={
                <RequirePermission resource="groups" action="read">
                  <GroupMembersPage />
                </RequirePermission>
              }
            />
            <Route
              path="create-group"
              element={
                <RequirePermission resource="groups" action="create">
                  <CreateGroupPage />
                </RequirePermission>
              }
            />
            <Route
              path="secrets/:secretId"
              element={
                <RequirePermission resource="secrets" action="read">
                  <SecretDetail organizationId={organizationId || ""} />
                </RequirePermission>
              }
            />
            <Route
              path="api-keys"
              element={
                <RequirePermission resource="api_keys" action="read">
                  <APIKeys organizationId={organizationId || ""} />
                </RequirePermission>
              }
            />
            <Route
              path="api-keys/:id"
              element={
                <RequirePermission resource="api_keys" action="read">
                  <APIKeyDetail organizationId={organizationId || ""} />
                </RequirePermission>
              }
            />
            <Route
              path="create-role"
              element={
                <RequirePermission resource="roles" action="create">
                  <CreateRolePage />
                </RequirePermission>
              }
            />
            <Route
              path="create-role/:roleName"
              element={
                <RequirePermission resource="roles" action="read">
                  <CreateRolePage />
                </RequirePermission>
              }
            />
            <Route path="profile" element={<Profile />} />
            <Route
              path="notifications"
              element={
                <RequireExperimentalFeature featureId={FEATURE_FACTORIES}>
                  <Notifications />
                </RequireExperimentalFeature>
              }
            />
          </Routes>
        </div>
      </div>
    </div>
  );
}
