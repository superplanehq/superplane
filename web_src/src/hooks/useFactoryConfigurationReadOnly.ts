import { useContext } from "react";
import { useOptionalFactoriesLayout } from "@/pages/factories/layout/factoriesLayoutContext";
import { FactorySettingsLayoutContext } from "@/pages/factories/pages/settings/factorySettingsLayoutContext";

/** Sync status does not release YAML ownership, including after a failed attempt. */
export function useFactoryConfigurationReadOnly() {
  const layout = useOptionalFactoriesLayout();
  const settings = useContext(FactorySettingsLayoutContext);
  const source =
    layout?.configurationSource ?? layout?.factory?.configurationSource ?? settings?.factory.configurationSource;
  return Boolean(source?.enabled);
}

export function useCanEditCanvasDraft(canUpdateCanvas: boolean, canAct: (resource: string, action: string) => boolean) {
  const configurationReadOnly = useFactoryConfigurationReadOnly();
  return !configurationReadOnly && (canUpdateCanvas || canAct("canvases", "update_version"));
}
