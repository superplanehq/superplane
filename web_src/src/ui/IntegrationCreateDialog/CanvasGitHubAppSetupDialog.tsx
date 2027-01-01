import { useState, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import type { OrganizationsBrowserAction, OrganizationsIntegration } from "@/api-client";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { LoadingButton } from "@/components/ui/loading-button";
import { useGitHubAppFormCheck } from "@/hooks/useGitHubAppFormCheck";
import { describeIntegration, integrationKeys, useUpdateIntegration } from "@/hooks/useIntegrations";
import { followBrowserAction } from "@/lib/browserAction";
import { getApiErrorMessage } from "@/lib/errors";
import { GitHubAppSetupPageDialog } from "@/ui/GitHubAppSetupPageLink";
import { IntegrationInstructions } from "@/ui/IntegrationInstructions";

type CanvasGitHubAppSetupDialogProps = {
  organizationId: string;
  integrationId: string;
  browserAction?: OrganizationsBrowserAction;
  needsRestart: boolean;
  canRestart: boolean;
  onOpenChange: (open: boolean) => void;
  onCreated?: (integrationId: string, instanceName: string) => void;
};

export function GitHubAppSetupDialog({
  open,
  integrationId,
  canRestart,
  settingsHref,
  children,
  ...props
}: Omit<CanvasGitHubAppSetupDialogProps, "integrationId" | "canRestart"> & {
  open: boolean;
  integrationId?: string;
  canRestart?: boolean;
  settingsHref?: string;
  children: ReactNode;
}) {
  if (open && integrationId && canRestart !== undefined && (props.needsRestart || props.browserAction?.url)) {
    return (
      <CanvasGitHubAppSetupDialog
        key={integrationId}
        {...props}
        integrationId={integrationId}
        canRestart={canRestart}
      />
    );
  }
  if (props.needsRestart && settingsHref) {
    return <GitHubAppSetupPageDialog open={open} onOpenChange={props.onOpenChange} href={settingsHref} />;
  }
  return children;
}

function CanvasGitHubAppSetupDialog({
  organizationId,
  integrationId,
  browserAction,
  needsRestart,
  canRestart,
  onOpenChange,
  onCreated,
}: CanvasGitHubAppSetupDialogProps) {
  const queryClient = useQueryClient();
  const restart = useUpdateIntegration(organizationId, integrationId);
  const [status, setStatus] = useState<OrganizationsIntegration["status"]>({
    browserAction: needsRestart ? undefined : browserAction,
    githubAppSetupRestartNeeded: needsRestart,
  });
  const [checkingConnection, setCheckingConnection] = useState(false);
  const [error, setError] = useState<string>();
  const refreshIntegration = async () => {
    const integration = await describeIntegration(organizationId, integrationId);
    setStatus(integration?.status);
    return integration;
  };
  const { checkForm, checkingForm } = useGitHubAppFormCheck(refreshIntegration);
  const { browserAction: action, githubAppSetupRestartNeeded, stateDescription } = status ?? {};
  const busy = checkingConnection || checkingForm || restart.isPending;

  const restartSetup = async () => {
    if (!canRestart) return;
    setError(undefined);
    try {
      const response = await restart.mutateAsync({ restartGithubAppSetup: true });
      setStatus(response.data?.integration?.status);
    } catch (error) {
      setError(getApiErrorMessage(error, "SuperPlane could not restart GitHub App setup. Try again."));
    }
  };

  const openGitHub = async () => {
    setError(undefined);
    const current = action?.expiresAt ? await checkForm() : action;
    if (current) followBrowserAction({ ...current, openInNewTab: true }, "github");
  };

  const checkConnection = async () => {
    setCheckingConnection(true);
    setError(undefined);
    try {
      const integration = await refreshIntegration();
      if (integration?.status?.state === "ready") {
        void queryClient.invalidateQueries({ queryKey: integrationKeys.connected(organizationId) });
        onOpenChange(false);
        onCreated?.(integrationId, integration.metadata?.name ?? "GitHub");
        return;
      }
      setError(integration ? "GitHub App setup is not complete." : "Integration not found");
    } catch (error) {
      setError(getApiErrorMessage(error, "SuperPlane could not check GitHub App setup. Try again."));
    } finally {
      setCheckingConnection(false);
    }
  };

  return (
    <Dialog open onOpenChange={busy ? undefined : onOpenChange}>
      <DialogContent showCloseButton={!busy}>
        <DialogHeader>
          <DialogTitle>GitHub App setup</DialogTitle>
        </DialogHeader>
        {githubAppSetupRestartNeeded ? (
          <p className="text-sm">
            {canRestart
              ? "Restart setup to get a new GitHub App form."
              : "Ask someone with permission to update integrations to restart GitHub App setup."}
          </p>
        ) : action ? (
          <>
            <IntegrationInstructions
              browserAction={action}
              providerName="github"
              onFollowAction={openGitHub}
              actionDisabled={busy}
            />
            <p className="text-sm">After you install the GitHub App, return to this dialog and check the connection.</p>
          </>
        ) : stateDescription ? (
          <p className="text-sm">{stateDescription}</p>
        ) : null}
        {error && (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        )}
        <DialogFooter>
          {githubAppSetupRestartNeeded && canRestart ? (
            <LoadingButton
              onClick={restartSetup}
              loading={restart.isPending}
              loadingText="Restarting setup..."
              disabled={busy}
            >
              Restart GitHub App setup
            </LoadingButton>
          ) : !githubAppSetupRestartNeeded ? (
            <LoadingButton
              onClick={checkConnection}
              loading={checkingConnection}
              loadingText="Checking connection..."
              disabled={busy}
            >
              Check connection
            </LoadingButton>
          ) : null}
          <Button variant="outline" onClick={() => onOpenChange(false)} disabled={busy}>
            Cancel
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
