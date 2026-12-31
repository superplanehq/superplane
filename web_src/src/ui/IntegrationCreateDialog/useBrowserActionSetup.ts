import { useCallback, useState } from "react";
import type { OrganizationsBrowserAction, OrganizationsIntegration } from "@/api-client";
import { describeIntegration, type useUpdateIntegration } from "@/hooks/useIntegrations";
import { useGitHubAppFormCheck } from "@/hooks/useGitHubAppFormCheck";
import { followBrowserAction, isRedirectBrowserAction, isTeamsManifestDownload } from "@/lib/browserAction";
import { getApiErrorMessage } from "@/lib/errors";
import { configurationWithSetupReturnPath, rememberIntegrationSetupReturn } from "@/lib/integrationSetupReturn";

interface UseBrowserActionSetupParams {
  updateIntegrationMutation: ReturnType<typeof useUpdateIntegration>;
  configuration: Record<string, unknown>;
  organizationId: string;
  integrationId: string | undefined;
  integrationName: string;
  providerName?: string;
  /** Where to send the browser after the external provider redirects back. */
  returnTo?: string;
  onCreated?: (integrationId: string, instanceName: string) => void;
  handleClose: () => void;
}

export function openSetupTab(): Window | null {
  // Reserve the tab during the click, before the server returns the manifest URL.
  const tab = window.open("about:blank", "_blank");
  if (tab) tab.opener = null;
  return tab;
}

export function navigateSetupTab(tab: Window | null, action: OrganizationsBrowserAction): boolean {
  if (!tab || tab.closed || !action.openInNewTab || !action.url?.startsWith("https://")) return false;
  tab.location.replace(action.url);
  return true;
}

function isNextAction(current: OrganizationsBrowserAction | undefined, next: OrganizationsBrowserAction): boolean {
  return (
    current?.url !== next.url ||
    current?.description !== next.description ||
    current?.openInNewTab !== next.openInNewTab ||
    current?.method !== next.method
  );
}

export function useBrowserActionSetup({
  updateIntegrationMutation,
  configuration,
  organizationId,
  integrationId,
  integrationName,
  providerName,
  returnTo,
  onCreated,
  handleClose,
}: UseBrowserActionSetupParams) {
  const [browserAction, setBrowserAction] = useState<OrganizationsBrowserAction | undefined>(undefined);
  const [actionLaunched, setActionLaunched] = useState(false);
  const [setupError, setSetupError] = useState<string>();
  const [restartNeeded, setRestartNeeded] = useState(false);
  const { checkForm, checkingForm } = useGitHubAppFormCheck(() =>
    integrationId ? describeIntegration(organizationId, integrationId) : Promise.resolve(null),
  );

  const resetBrowserAction = useCallback((next?: OrganizationsBrowserAction, launched = false) => {
    setBrowserAction(next);
    setActionLaunched(launched);
    setSetupError(undefined);
    setRestartNeeded(false);
  }, []);

  const launchBrowserAction = async () => {
    let action = browserAction;
    if (action?.expiresAt && integrationId) {
      const current = await checkForm();
      if (current === null) setRestartNeeded(true);
      if (!current) return;
      action = current;
    }
    const redirects = isRedirectBrowserAction(action, providerName);
    if (redirects) rememberIntegrationSetupReturn(organizationId, returnTo, integrationId);
    if (followBrowserAction(action, providerName) && !redirects) setActionLaunched(true);
  };

  const applySetupResult = (status: OrganizationsIntegration["status"], confirmsTeamsInstallation: boolean) => {
    if (status?.githubAppSetupRestartNeeded) {
      setRestartNeeded(true);
      return false;
    }
    const nextAction = status?.browserAction;
    const ready = status?.state === "ready";
    // Sentry can report ready before the manual webhook step. Teams can retain its ZIP after confirmation.
    const hasNextAction =
      nextAction && !(confirmsTeamsInstallation && ready) && isNextAction(browserAction, nextAction);
    if (hasNextAction) resetBrowserAction(nextAction);

    if (status?.state === "error") {
      setSetupError(status.stateDescription || "Check the configuration and try again.");
      return false;
    }
    if (hasNextAction) return false;
    if (!ready) setSetupError("Setup is not complete. Check the instructions and try again.");
    return ready;
  };

  const saveBrowserActionConfig = async () => {
    if (!integrationId) return;
    const confirmsTeamsInstallation = actionLaunched && isTeamsManifestDownload(browserAction);
    setSetupError(undefined);
    try {
      const response = await updateIntegrationMutation.mutateAsync({
        configuration: configurationWithSetupReturnPath(
          confirmsTeamsInstallation ? { installed: "true" } : configuration,
          returnTo,
        ),
      });
      const integration = response.data?.integration;
      if (!applySetupResult(integration?.status, confirmsTeamsInstallation)) return;

      handleClose();
      onCreated?.(integrationId, integration?.metadata?.name || integrationName);
    } catch (error) {
      setSetupError(getApiErrorMessage(error, "SuperPlane could not save the configuration. Try again."));
    }
  };

  return {
    browserAction,
    actionLaunched,
    checkingForm,
    restartNeeded,
    setRestartNeeded,
    setupError,
    resetBrowserAction,
    launchBrowserAction,
    saveBrowserActionConfig,
  };
}
