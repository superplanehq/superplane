import { useBrokenIntegrationsBanner } from "../lib/useBrokenIntegrationsBanner";
import { SubscriptionActionProvider } from "../subscriptions/SubscriptionActionProvider";
import type { FactoriesFactory } from "@/api-client";
import { Link } from "@/components/Link/link";
import { Button } from "@/components/ui/button";
import { useAccount } from "@/contexts/useAccount";
import { usePermissions } from "@/contexts/usePermissions";
import { useFactories, useFactory } from "@/hooks/useFactoryData";
import { useWorkspaceConfigurationStatus } from "@/hooks/useWorkspaceConfigurationStatus";
import { FactoryConfigurationSyncError } from "../components/FactoryConfigurationSyncError";
import { useFactoryWebsocket } from "@/hooks/useFactoryWebsocket";
import { usePageTitle } from "@/hooks/usePageTitle";
import { useWorkspaceLoading } from "@/hooks/useWorkspaceLoading";
import { WORKSPACE_LOADING_COPY } from "@/lib/workspaceLoadingCopy";
import { AlertTriangle } from "lucide-react";
import { useEffect, useMemo, type ReactNode } from "react";
import { Navigate, Outlet, useLocation, useMatch, useParams } from "react-router";
import { CreateWorkOrderDialog } from "../CreateWorkOrderDialog";
import {
  factoryRouteNeedsCanonicalRedirect,
  factoryRouteSegment,
  replaceFactoryKeySegment,
  resolveFactoryByKey,
} from "../lib/factoryKeyResolution";
import { factoryAgentPath, factoryListPath, firstFactoryLineId } from "../lib/factoryPagePaths";
import { clearLastVisitedFactory, recordLastVisitedFactory } from "../lib/lastVisitedFactory";
import { useFactoriesThemeClass } from "../lib/useFactoriesThemeClass";
import { useOnboardingStorybook } from "../pages/onboarding/useOnboardingStorybook";
import { needsFactoryWebOnboarding } from "../pages/onboarding/onboardingStatus";
import { FactoriesLayoutContext } from "./factoriesLayoutContext";
import { FactoriesSidebar } from "./FactoriesSidebar";
import { useCreateWorkOrderDialogState } from "./useCreateWorkOrderDialogState";
import { WorkspaceLoadingScreen } from "./WorkspaceLoadingScreen";

function isOnboardingSidebarHidden(pendingWorkspaceId: string | undefined, factoryId: string) {
  return Boolean(pendingWorkspaceId && pendingWorkspaceId === factoryId);
}

function workspaceLayoutKeys(factory: { key?: string; urlId?: string } | null | undefined, fallbackKey: string) {
  return {
    slug: factory?.key ?? fallbackKey,
    routeSegment: factoryRouteSegment(factory) || fallbackKey,
  };
}

function useWorkspaceActivityRoute() {
  const board = useMatch("/:organizationId/workspaces/:factoryKey");
  const legacyBoard = useMatch("/:organizationId/workspaces/:factoryKey/lines/:lineId");
  const task = useMatch("/:organizationId/workspaces/:factoryKey/task/:orderNumber");
  return Boolean(board || legacyBoard || task);
}

/**
 * Hide workspace chrome while onboarding runs so the setup wizard matches the
 * onboarding design. Storybook uses its pending pointer; production checks the
 * server-backed onboarding state for admins who run setup.
 */
function shouldHideOnboardingSidebar(args: {
  storybookPendingWorkspaceId: string | undefined;
  hasStorybookOnboarding: boolean;
  factoryId: string;
  canConfigure: boolean;
  factory: FactoriesFactory | null;
}): boolean {
  if (isOnboardingSidebarHidden(args.storybookPendingWorkspaceId, args.factoryId)) {
    return true;
  }
  return !args.hasStorybookOnboarding && args.canConfigure && needsFactoryWebOnboarding(args.factory);
}

export function FactoriesLayout({ children }: { children?: ReactNode }) {
  const { organizationId, factoryKey } = useParams<{ organizationId: string; factoryKey: string }>();

  if (!organizationId || !factoryKey) {
    return null;
  }

  return (
    <FactoriesLayoutResolver organizationId={organizationId} factoryKey={factoryKey}>
      {children}
    </FactoriesLayoutResolver>
  );
}

/**
 * Resolves the `:factoryKey` route segment to a real factory before handing
 * off to `FactoriesLayoutContent`. Keeps the id/key resolution — and its
 * loading/not-found/redirect states — out of the main layout body.
 */
function FactoriesLayoutResolver({
  organizationId,
  factoryKey,
  children,
}: {
  organizationId: string;
  factoryKey: string;
  children?: ReactNode;
}) {
  const location = useLocation();
  const {
    data: factories = [],
    isLoading: factoriesLoading,
    isFetching: factoriesFetching,
  } = useFactories(organizationId);
  // `isFetching` (not just `isLoading`) so a just-created workspace — whose
  // list invalidation is still in flight when we navigate to its new key —
  // shows the loading state instead of flashing "workspace not found".
  const resolution = resolveFactoryByKey(factories, factoryKey, factoriesLoading || factoriesFetching);

  if (factoryRouteNeedsCanonicalRedirect(resolution, factoryKey)) {
    const target = replaceFactoryKeySegment(
      location.pathname,
      organizationId,
      factoryKey,
      factoryRouteSegment(resolution.factory),
    );
    return <Navigate to={`${target}${location.search}`} replace />;
  }

  if (resolution.status === "not-found") {
    return <FactoriesLayoutError organizationId={organizationId} />;
  }

  if (resolution.status === "loading" || !resolution.factory?.id) {
    return <FactoriesLayoutLoading />;
  }

  return (
    <FactoriesLayoutContent
      organizationId={organizationId}
      factoryId={resolution.factory.id}
      factoryKey={resolution.factory.key ?? factoryKey}
      factories={factories}
    >
      {children}
    </FactoriesLayoutContent>
  );
}

function FactoriesLayoutContent({
  organizationId,
  factoryId,
  factoryKey,
  factories,
  children,
}: {
  organizationId: string;
  factoryId: string;
  factoryKey: string;
  factories: FactoriesFactory[];
  children?: ReactNode;
}) {
  useFactoriesThemeClass();
  const { account } = useAccount();
  const { canAct } = usePermissions();
  const { data: describedFactory, error: factoryError } = useFactory(organizationId, factoryId);
  const factory = describedFactory ?? factories.find((item) => item.id === factoryId);
  const configurationSource = useWorkspaceConfigurationStatus(organizationId, factoryId, factory);
  const { slug, routeSegment } = workspaceLayoutKeys(factory, factoryKey);
  const brokenIntegrationsBanner = useBrokenIntegrationsBanner(
    organizationId,
    factoryId,
    routeSegment,
    useWorkspaceActivityRoute(),
  );
  const { createWorkOrderOpen, openCreateWorkOrder, closeCreateWorkOrder, completeCreateWorkOrder } =
    useCreateWorkOrderDialogState(
      organizationId,
      routeSegment,
      canAct("work_orders", "create"),
      firstFactoryLineId(factory),
    );
  useFactoryWebsocket(organizationId, factoryId);

  const storybookOnboarding = useOnboardingStorybook();

  // Once `factory` has loaded, the `<Outlet/>` below mounts a leaf page that
  // owns the full, specific title itself (see `usePageTitle` call sites under
  // `pages/factories/pages/`). React fires a newly-mounted child's effects
  // before its parent's, so if this effect stayed enabled it would run right
  // after the leaf's and clobber it back down to just the factory name on
  // every first render (e.g. a hard reload straight to a task
  // permalink). Disable it as soon as there's a leaf to hand off to; keep it
  // enabled only for the loading/error baseline rendered before that.
  const pageTitle = useMemo(() => (factory?.name ? [factory.name] : ["Workspaces"]), [factory?.name]);
  usePageTitle(pageTitle, { enabled: !factory });

  useEffect(() => {
    if (account?.id && factory?.id) {
      recordLastVisitedFactory(account.id, organizationId, factory.id);
    }
  }, [account?.id, organizationId, factory?.id]);

  // A stale last-visited pointer would send us back here in a loop after the
  // error state's "Back to workspaces" link. Clear it as soon as the URL's
  // factoryId is confirmed unreachable.
  useEffect(() => {
    if (account?.id && factoryError) {
      clearLastVisitedFactory(account.id, organizationId, factoryId);
    }
  }, [account?.id, factoryError, factoryId, organizationId]);

  const canCreateWorkOrder = canAct("work_orders", "create");

  const layoutContextValue = useMemo(
    () => ({
      organizationId,
      factoryId,
      factoryKey: slug,
      routeSegment,
      factory: factory ?? null,
      configurationSource,
      factories,
      openCreateWorkOrder,
    }),
    [organizationId, factoryId, slug, routeSegment, factory, factories, openCreateWorkOrder, configurationSource],
  );

  if (factoryError) {
    return <FactoriesLayoutError organizationId={organizationId} />;
  }

  if (!factory) {
    return <FactoriesLayoutLoading />;
  }

  // Incomplete workspaces show only the setup wizard, without workspace
  // chrome, so the production flow matches the onboarding design.
  const hideSidebar = shouldHideOnboardingSidebar({
    storybookPendingWorkspaceId: storybookOnboarding?.pending?.workspaceId,
    hasStorybookOnboarding: Boolean(storybookOnboarding),
    factoryId,
    canConfigure: canAct("factories", "update"),
    factory,
  });

  return (
    <FactoriesLayoutContext.Provider value={layoutContextValue}>
      <SubscriptionActionProvider>
        <div className="flex h-screen w-full bg-background text-foreground" data-testid="factories-layout">
          {hideSidebar ? null : (
            <FactoriesSidebar
              organizationId={organizationId}
              factoryKey={routeSegment}
              factory={factory}
              factories={factories}
            />
          )}
          <div className="flex min-h-0 min-w-0 flex-1 flex-col">
            <FactoryConfigurationSyncError
              source={configurationSource}
              settingsUrl={`${factoryAgentPath(organizationId, routeSegment)}#github-sync`}
            />
            {brokenIntegrationsBanner ? <div className="shrink-0 p-4">{brokenIntegrationsBanner}</div> : null}
            <main className="relative min-h-0 min-w-0 flex-1 overflow-y-auto bg-background">
              {children ?? <Outlet />}
            </main>
          </div>
        </div>

        {canCreateWorkOrder ? (
          <CreateWorkOrderDialog
            open={createWorkOrderOpen}
            onClose={closeCreateWorkOrder}
            onCreated={completeCreateWorkOrder}
          />
        ) : null}
      </SubscriptionActionProvider>
    </FactoriesLayoutContext.Provider>
  );
}

export function FactoriesLayoutLoading() {
  const overlayHandles = useWorkspaceLoading(WORKSPACE_LOADING_COPY.workspace, true);
  if (overlayHandles) {
    return null;
  }
  return <WorkspaceLoadingScreen message={WORKSPACE_LOADING_COPY.workspace} />;
}

export function FactoriesLayoutError({ organizationId, onRetry }: { organizationId: string; onRetry?: () => void }) {
  return (
    <div
      className="flex min-h-screen items-center justify-center bg-background px-6 text-foreground"
      data-testid="factories-layout-error"
    >
      <div className="max-w-md rounded-lg border border-border bg-card p-8 text-center">
        <div className="mx-auto mb-4 flex h-10 w-10 items-center justify-center rounded-full bg-destructive/10 text-destructive">
          <AlertTriangle className="h-5 w-5" aria-hidden />
        </div>
        <h1 className="text-[16px] font-semibold tracking-[-0.01em] text-foreground">
          {onRetry ? "Could not load workspaces" : "This workspace can't be opened"}
        </h1>
        <p className="mt-2 text-[13px] text-muted-foreground">
          {onRetry ? "Retry to open this workspace." : "It may have been deleted or you may not have access to it."}
        </p>
        {onRetry && (
          <Button className="mr-2 mt-6" onClick={onRetry}>
            Retry
          </Button>
        )}
        <Link
          href={factoryListPath(organizationId)}
          className="mt-6 inline-flex items-center justify-center rounded-md bg-primary px-4 py-2 text-[13px] font-medium text-primary-foreground hover:opacity-90"
        >
          Back to workspaces
        </Link>
      </div>
    </div>
  );
}
