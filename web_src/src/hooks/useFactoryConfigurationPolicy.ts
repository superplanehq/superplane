import type { FactoriesFactory } from "@/api-client";
import { PermissionsContext } from "@/contexts/permissionsContextState";
import { useContext } from "react";
import { useOptionalFactoriesLayout } from "@/pages/factories/layout/factoriesLayoutContext";
import { factoryConfigurationSourceFileUrl } from "@/pages/factories/lib/factoryConfigurationSource";
import { factoryRouteSegment } from "@/pages/factories/lib/factoryKeyResolution";
import { factoryAgentPath } from "@/pages/factories/lib/factoryPagePaths";

function workspaceSource(
  factory: FactoriesFactory | null | undefined,
  layout: ReturnType<typeof useOptionalFactoriesLayout>,
) {
  if (factory?.id === layout?.factoryId) return layout?.configurationSource ?? factory?.configurationSource;
  return factory?.configurationSource;
}

function workspaceSettingsUrl(
  factory: FactoriesFactory | null | undefined,
  organizationId: string,
  fallbackRoute: string,
) {
  const routeSegment = factoryRouteSegment(factory) || fallbackRoute;
  return `${factoryAgentPath(organizationId, routeSegment)}#github-sync`;
}

export function useFactoryConfigurationPolicy(factory?: FactoriesFactory | null, organizationId?: string) {
  const layout = useOptionalFactoriesLayout();
  const { canAct, isLoading } = useContext(PermissionsContext);
  const workspace = factory === undefined ? layout?.factory : factory;
  const source = workspaceSource(workspace, layout);
  const isManaged = source?.enabled === true;

  return {
    isManaged,
    canEditConfiguration: !isLoading && canAct("factories", "update") && !isManaged,
    sourceUrl: factoryConfigurationSourceFileUrl(source?.source),
    settingsUrl: workspaceSettingsUrl(
      workspace,
      organizationId ?? layout?.organizationId ?? "",
      layout?.routeSegment ?? "",
    ),
    reason: "GitHub manages this configuration. Edit the source file or disable sync to change it here.",
  };
}
