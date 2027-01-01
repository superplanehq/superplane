import { useCallback, useEffect, useMemo, useState } from "react";
import { Loader2, Settings, TriangleAlert } from "lucide-react";
import { Button } from "@/components/ui/button";
import { LoadingButton } from "@/components/ui/loading-button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { usePermissions } from "@/contexts/usePermissions";
import { IntegrationIcon } from "@/ui/componentSidebar/integrationIcons";
import { getIntegrationTypeDisplayName } from "@/lib/integrationDisplayName";
import { ConfigurationFieldRenderer } from "@/ui/configurationFieldRenderer";
import { getApiErrorMessage } from "@/lib/errors";
import { IntegrationInstructions } from "@/ui/IntegrationInstructions";
import { GitHubAppSetupDialog } from "@/ui/GitHubAppSetupDialog";
import { useIntegration, useUpdateIntegration, useAvailableIntegrations } from "@/hooks/useIntegrations";
import { integrationDetailPath, useIntegrationsBasePath } from "@/lib/integrationSettingsPaths";
import { showErrorToast } from "@/lib/toast";
import type { ConfigurationField, OrganizationsIntegration } from "@/api-client";

interface ConfigureIntegrationDialogProps {
  integrationId: string | null;
  organizationId: string;
  onClose: () => void;
}

/**
 * Standalone configure integration dialog.
 * Same UI as the one in ComponentSidebar but can be mounted anywhere.
 */
export function ConfigureIntegrationDialog({
  integrationId,
  organizationId,
  onClose,
}: ConfigureIntegrationDialogProps) {
  const { data: integration, isLoading } = useIntegration(organizationId, integrationId ?? "");
  const status = integration?.status;
  if (integrationId && (status?.githubAppSetupRestartNeeded || status?.browserAction?.expiresAt)) {
    return (
      <ConfigureGitHubAppSetup
        key={integrationId}
        organizationId={organizationId}
        integrationId={integrationId}
        status={status}
        onClose={onClose}
      />
    );
  }

  return (
    <IntegrationConfigurationForm
      organizationId={organizationId}
      integrationId={integrationId}
      integration={integration}
      isLoading={isLoading}
      onClose={onClose}
    />
  );
}

function ConfigureGitHubAppSetup({
  organizationId,
  integrationId,
  status,
  onClose,
}: ConfigureIntegrationDialogProps & {
  integrationId: string;
  status: NonNullable<OrganizationsIntegration["status"]>;
}) {
  const { canAct } = usePermissions();
  return (
    <GitHubAppSetupDialog
      organizationId={organizationId}
      integrationId={integrationId}
      browserAction={status.browserAction}
      needsRestart={status.githubAppSetupRestartNeeded === true}
      canRestart={canAct("integrations", "update")}
      onOpenChange={(open) => !open && onClose()}
    />
  );
}

function IntegrationConfigurationForm({
  organizationId,
  integrationId,
  integration,
  isLoading,
  onClose,
}: ConfigureIntegrationDialogProps & { integration?: OrganizationsIntegration | null; isLoading: boolean }) {
  const integrationsBasePath = useIntegrationsBasePath(organizationId);
  const updateMutation = useUpdateIntegration(organizationId, integrationId ?? "");
  const { data: availableIntegrations } = useAvailableIntegrations({
    enabled: !!integrationId,
    organizationId,
  });

  const definition = useMemo(
    () =>
      integration?.metadata?.integrationName
        ? availableIntegrations?.find((d) => d.name === integration.metadata?.integrationName)
        : undefined,
    [availableIntegrations, integration?.metadata?.integrationName],
  );

  const [name, setName] = useState("");
  const [config, setConfig] = useState<Record<string, unknown>>({});

  useEffect(() => {
    if (integration?.spec?.configuration) {
      setConfig(integration.spec.configuration as Record<string, unknown>);
    }
  }, [integration?.spec?.configuration]);

  useEffect(() => {
    setName(integration?.metadata?.name || integration?.metadata?.integrationName || "");
  }, [integration?.metadata?.name, integration?.metadata?.integrationName]);

  const handleSubmit = useCallback(async () => {
    if (!integrationId) return;
    const trimmed = name.trim();
    if (!trimmed) {
      showErrorToast("Integration name is required");
      return;
    }
    try {
      await updateMutation.mutateAsync({ name: trimmed, configuration: config });
      onClose();
    } catch {
      showErrorToast("Failed to update integration");
    }
  }, [integrationId, name, config, updateMutation, onClose]);

  return (
    <Dialog open={!!integrationId} onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="sm:max-w-2xl max-h-[80vh] overflow-y-auto" showCloseButton={!updateMutation.isPending}>
        {isLoading ? (
          <div className="flex justify-center items-center py-12">
            <Loader2 className="w-8 h-8 animate-spin text-gray-500" />
          </div>
        ) : integrationId && integration ? (
          <>
            <IntegrationHeader
              integration={integration}
              href={integrationDetailPath(integrationsBasePath, integrationId)}
              iconSlug={definition?.icon}
            />

            <form
              onSubmit={(e) => {
                e.preventDefault();
                void handleSubmit();
              }}
              className="space-y-4"
            >
              <div>
                <Label className="text-gray-800 mb-2">
                  Integration Name
                  <span className="text-gray-800 ml-1">*</span>
                </Label>
                <Input
                  type="text"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="e.g., my-app-integration"
                />
                <p className="text-xs text-gray-500 mt-2">A unique name for this integration</p>
              </div>

              {definition?.configuration && definition.configuration.length > 0 ? (
                definition.configuration.map((field: ConfigurationField) => {
                  if (!field.name) return null;
                  return (
                    <ConfigurationFieldRenderer
                      key={field.name}
                      field={field}
                      value={config[field.name]}
                      onChange={(value) => setConfig((prev) => ({ ...prev, [field.name || ""]: value }))}
                      allValues={config}
                      organizationId={organizationId}
                      integrationId={integration.metadata?.id}
                    />
                  );
                })
              ) : (
                <p className="text-sm text-gray-500">No configuration fields available.</p>
              )}

              <DialogFooter className="gap-2 sm:justify-start pt-4">
                <LoadingButton
                  type="submit"
                  variant={integration.status?.browserAction?.url ? "outline" : "default"}
                  disabled={!name.trim()}
                  loading={updateMutation.isPending}
                  loadingText="Saving..."
                >
                  Save
                </LoadingButton>
                <Button type="button" variant="outline" onClick={onClose} disabled={updateMutation.isPending}>
                  Cancel
                </Button>
              </DialogFooter>

              {updateMutation.isError && <ConfigurationSaveError error={updateMutation.error} />}
            </form>
          </>
        ) : (
          <p>Integration not found</p>
        )}
      </DialogContent>
    </Dialog>
  );
}

function ConfigurationSaveError({ error }: { error: unknown }) {
  return (
    <div className="mt-4 p-3 bg-red-50 border border-red-200 rounded-md">
      <p className="text-sm text-red-800">Failed to update integration: {getApiErrorMessage(error)}</p>
    </div>
  );
}

function IntegrationHeader({
  integration,
  href,
  iconSlug,
}: {
  integration: OrganizationsIntegration;
  href: string;
  iconSlug?: string;
}) {
  return (
    <>
      <DialogHeader>
        <div className="flex items-center gap-3">
          <IntegrationIcon
            integrationName={integration.metadata?.integrationName}
            iconSlug={iconSlug}
            className="h-6 w-6 text-gray-500"
          />
          <div className="flex items-center gap-2">
            <DialogTitle>
              Configure{" "}
              {getIntegrationTypeDisplayName(undefined, integration.metadata?.integrationName) ||
                integration.metadata?.integrationName}
            </DialogTitle>
            <a
              href={href}
              target="_blank"
              rel="noopener noreferrer"
              className="inline-flex h-4 w-4 items-center justify-center text-gray-500 hover:text-gray-800 transition-colors"
              aria-label="Open integration settings"
            >
              <Settings className="h-4 w-4" />
            </a>
          </div>
        </div>
      </DialogHeader>

      {integration.status?.state === "error" && integration.status?.stateDescription && (
        <div className="flex items-start gap-2 text-sm text-red-700">
          <TriangleAlert className="h-4 w-4 mt-0.5 flex-shrink-0" />
          <p>{integration.status.stateDescription}</p>
        </div>
      )}

      <IntegrationInstructions
        browserAction={integration.status?.browserAction}
        providerName={integration.metadata?.integrationName}
        className="mb-6"
      />
    </>
  );
}
