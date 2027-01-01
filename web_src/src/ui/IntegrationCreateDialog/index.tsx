import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Settings } from "lucide-react";
import type { ReactNode } from "react";
import { useCallback, useEffect, useEffectEvent, useMemo, useState } from "react";
import { ConfigurationFieldRenderer } from "@/ui/configurationFieldRenderer";
import { IntegrationIcon } from "@/ui/componentSidebar/integrationIcons";
import { IntegrationInstructions } from "@/ui/IntegrationInstructions";
import { hiddenFieldsForHostedJira } from "@/lib/integrations";
import { configurationWithSetupReturnPath } from "@/lib/integrationSetupReturn";
import { integrationDetailPath, useIntegrationsBasePath } from "@/lib/integrationSettingsPaths";
import { getIntegrationTypeDisplayName } from "@/lib/integrationDisplayName";
import { getApiErrorMessage } from "@/lib/errors";
import { getIntegrationWebhookUrl } from "@/lib/integrationUtils";
import { showErrorToast, showSuccessToast } from "@/lib/toast";
import { cn } from "@/lib/utils";
import { useUpdateIntegration } from "@/hooks/useIntegrations";
import { Alert, AlertDescription, AlertTitle } from "@/ui/alert";
import {
  legacySetupForm,
  selectCreateStepFields,
  selectVisibleFields,
  selectWebhookStepFields,
} from "./configurationFields";
import { createWithGeneratedName, useGeneratedIntegrationName } from "./generatedName";
import { IntegrationCreateDialogFooter } from "./IntegrationCreateDialogFooter";
import { IntegrationNameField } from "./IntegrationNameField";
import { GitHubAppSetupDialogOrFallback } from "@/ui/GitHubAppSetupDialog";
import { navigateSetupTab, openSetupTab, useBrowserActionSetup } from "./useBrowserActionSetup";
import type {
  ConfigurationField,
  IntegrationsIntegrationDefinition,
  OrganizationsCreateIntegrationResponse,
  OrganizationsIntegration,
} from "@/api-client";

export type IntegrationCreatePayload = {
  integrationName: string;
  name: string;
  configuration?: Record<string, unknown>;
};

export interface IntegrationCreateDialogProps {
  open: boolean;
  appearance?: "legacy" | "factories";
  onOpenChange: (open: boolean) => void;
  integrationDefinition: IntegrationsIntegrationDefinition | null | undefined;
  organizationId: string;
  /** Called to create the integration. Returns the API response (integration id, browser action, webhook url, etc.). */
  onCreateIntegration: (payload: IntegrationCreatePayload) => Promise<OrganizationsCreateIntegrationResponse>;
  /** Optional: called when dialog closes so parent can reset mutation state. */
  onReset?: () => void;
  defaultName?: string;
  integrationHomeHref?: string;
  onCreated?: (integrationId: string, instanceName: string) => void;
  /** Canvas callers pass the user's integration update permission to keep GitHub App setup in the dialog. */
  canRestartGitHubAppSetup?: boolean;
  /** Called when create returns a capability-based setup step that must continue in the setup wizard. */
  onCapabilitySetupRequired?: (integrationName: string, integrationId: string) => void;
  /** If set, instructions are truncated at this heading (e.g. "## Webhook integration") so only the part before is shown in the create step. */
  instructionsEndBeforeHeading?: string;
  /** If set, only these configuration field names are shown in the initial create step; the rest are shown in the webhook completion step. */
  initialStepFieldNames?: string[];
  /** Configuration field names this flow never shows, e.g. optional keys that would distract during onboarding. */
  hiddenFieldNames?: string[];
  /** Optional custom description for the webhook completion step. */
  webhookStepDescription?: ReactNode;
  /** Pre-created integration state for resuming a flow started inline (e.g. browser action after inline creation). */
  initialIntegration?: OrganizationsIntegration;
  initialWebhookSetup?: { id: string; webhookUrl: string; config: Record<string, unknown> };
  /** Where to send the browser after the external provider redirects back (e.g. workspace setup). */
  setupReturnTo?: string;
  /** Names already taken in the organization, used to keep generated names unique. */
  existingIntegrationNames?: Set<string>;
}

const NO_EXISTING_NAMES: Set<string> = new Set();
const NO_HIDDEN_FIELDS: string[] = [];

function useDialogDisplay(
  organizationId: string,
  definition: IntegrationsIntegrationDefinition | null | undefined,
  endBeforeHeading: string | undefined,
  integrationId?: string,
  fallbackHref?: string,
) {
  const basePath = useIntegrationsBasePath(organizationId);
  const providerName = definition?.name;
  const raw = definition?.instructions?.trim() ?? "";
  const index = endBeforeHeading ? raw.indexOf(endBeforeHeading) : -1;
  return {
    displayName: getIntegrationTypeDisplayName(undefined, providerName) || providerName,
    resolvedHomeHref: integrationId && organizationId ? integrationDetailPath(basePath, integrationId) : fallbackHref,
    selectedInstructions: index >= 0 ? raw.slice(0, index).trim() : raw,
  };
}

export function IntegrationCreateDialog({
  open,
  appearance = "legacy",
  onOpenChange,
  integrationDefinition,
  organizationId,
  onCreateIntegration,
  onReset,
  defaultName = "",
  integrationHomeHref,
  onCreated,
  canRestartGitHubAppSetup,
  onCapabilitySetupRequired,
  instructionsEndBeforeHeading,
  initialStepFieldNames,
  hiddenFieldNames = NO_HIDDEN_FIELDS,
  webhookStepDescription,
  initialIntegration,
  initialWebhookSetup,
  setupReturnTo,
  existingIntegrationNames = NO_EXISTING_NAMES,
}: IntegrationCreateDialogProps) {
  const [integrationName, setIntegrationName] = useState(defaultName);
  const [configuration, setConfiguration] = useState<Record<string, unknown>>({});
  const [pendingWebhookSetup, setPendingWebhookSetup] = useState<{
    id: string;
    webhookUrl: string;
    config: Record<string, unknown>;
  } | null>(null);
  const [isCreatePending, setIsCreatePending] = useState(false);
  const [createError, setCreateError] = useState<unknown>(null);
  const [createdIntegrationId, setCreatedIntegrationId] = useState<string | undefined>(undefined);

  const resolvedIntegrationId = pendingWebhookSetup?.id ?? createdIntegrationId ?? initialIntegration?.metadata?.id;
  const { displayName, resolvedHomeHref, selectedInstructions } = useDialogDisplay(
    organizationId,
    integrationDefinition,
    instructionsEndBeforeHeading,
    resolvedIntegrationId,
    integrationHomeHref,
  );
  const updateIntegrationMutation = useUpdateIntegration(organizationId, resolvedIntegrationId ?? "");

  const { createStepFields, webhookStepFields } = useMemo(() => {
    const visibleFields = selectVisibleFields(
      integrationDefinition?.configuration,
      hiddenFieldsForHostedJira(integrationDefinition, hiddenFieldNames),
    );
    return {
      createStepFields: selectCreateStepFields(visibleFields, initialStepFieldNames),
      webhookStepFields: selectWebhookStepFields(visibleFields, initialStepFieldNames),
    };
  }, [integrationDefinition, hiddenFieldNames, initialStepFieldNames]);

  const isGitHub = integrationDefinition?.name === "github";
  const {
    name: effectiveIntegrationName,
    baseName: githubBaseName,
    setCreatedName,
  } = useGeneratedIntegrationName({
    isGitHub,
    typedName: integrationName,
    owner: configuration.organization,
    existingNames: existingIntegrationNames,
  });

  const handleOpenChange = useCallback(
    (next: boolean) => {
      if (!next) {
        setIntegrationName("");
        setConfiguration({});
        setPendingWebhookSetup(null);
        setCreatedIntegrationId(undefined);
        setCreatedName(undefined);
        setCreateError(null);
        onReset?.();
      }
      onOpenChange(next);
    },
    [onOpenChange, onReset, setCreatedName],
  );

  const handleClose = useCallback(() => {
    handleOpenChange(false);
  }, [handleOpenChange]);

  const {
    browserAction,
    actionLaunched,
    checkingForm,
    restartNeeded,
    setRestartNeeded,
    setupError,
    resetBrowserAction,
    launchBrowserAction,
    saveBrowserActionConfig,
  } = useBrowserActionSetup({
    updateIntegrationMutation,
    configuration,
    organizationId,
    integrationId: resolvedIntegrationId,
    integrationName: effectiveIntegrationName,
    providerName: integrationDefinition?.name,
    returnTo: setupReturnTo,
    onCreated,
    handleClose,
  });

  const initializeDialog = useEffectEvent(() => {
    setIntegrationName(defaultName);
    setConfiguration({ ...initialIntegration?.spec?.configuration });
    resetBrowserAction(initialIntegration?.status?.browserAction);
    setPendingWebhookSetup(initialWebhookSetup ?? null);
    setCreatedIntegrationId(initialIntegration?.metadata?.id);
    setCreatedName(undefined);
  });
  useEffect(() => {
    if (open) initializeDialog();
    else resetBrowserAction();
  }, [open, resetBrowserAction]);

  const { setupFields, setupFieldsReady, canStart } = legacySetupForm(
    integrationDefinition?.name,
    createStepFields,
    browserAction,
    actionLaunched,
    configuration,
  );
  const opensSlackOnSubmit = appearance === "factories" && integrationDefinition?.name === "slack";

  const handleSubmit = useCallback(async () => {
    if (!integrationDefinition?.name || !organizationId) return;
    const definitionName = integrationDefinition.name;
    const nextName = effectiveIntegrationName.trim();
    if (!nextName) {
      showErrorToast("Integration name is required");
      return;
    }
    if (!canStart) {
      showErrorToast("Enter every required field.");
      return;
    }

    setCreateError(null);
    setIsCreatePending(true);
    let setupTab = opensSlackOnSubmit ? openSetupTab() : null;
    try {
      const createConfiguration = configurationWithSetupReturnPath(configuration, setupReturnTo);
      const save = async (): Promise<{ result: OrganizationsCreateIntegrationResponse; name: string }> => {
        // A resumed connection already exists, so a new create fails with a name conflict.
        if (resolvedIntegrationId) {
          const response = await updateIntegrationMutation.mutateAsync({
            name: isGitHub ? undefined : nextName,
            configuration: createConfiguration,
          });
          const integration = response.data?.integration;
          return { result: { integration }, name: integration?.metadata?.name || nextName };
        }
        if (isGitHub) {
          return createWithGeneratedName({
            baseName: githubBaseName,
            takenNames: existingIntegrationNames,
            create: (name) =>
              onCreateIntegration({ integrationName: definitionName, name, configuration: createConfiguration }),
          });
        }
        const result = await onCreateIntegration({
          integrationName: definitionName,
          name: nextName,
          configuration: createConfiguration,
        });
        return { result, name: nextName };
      };
      const created = await save();

      setCreatedName(created.name);
      const integration = created.result.integration;
      const browserAction = integration?.status?.browserAction;
      const webhookUrl = getIntegrationWebhookUrl(integration?.status?.metadata);

      if (integration?.status?.githubAppSetupRestartNeeded && integration.metadata?.id) {
        setCreatedIntegrationId(integration.metadata.id);
        setRestartNeeded(true);
        return;
      }

      // Capability-based integrations (e.g. GitHub) return a setup wizard step, not a
      // browserAction. Hand off to the setup wizard instead of closing into a dead end.
      if (integration?.status?.setupState?.currentStep && integration.metadata?.id) {
        const setupName = integration.metadata.integrationName || integrationDefinition.name;
        onCapabilitySetupRequired?.(setupName, integration.metadata.id);
        handleClose();
        return;
      }

      if (browserAction) {
        if (integration?.metadata?.id) {
          setCreatedIntegrationId(integration.metadata.id);
        }
        const launched = navigateSetupTab(setupTab, browserAction);
        if (launched) setupTab = null;
        resetBrowserAction(browserAction, launched);
        return;
      }
      // Save succeeds even when setup fails. Keep the connection so the next submit updates it.
      if (integration?.status?.state === "error") {
        if (integration.metadata?.id) setCreatedIntegrationId(integration.metadata.id);
        throw {
          message: integration.status.stateDescription || "Setup failed. Check the configuration and try again.",
        };
      }
      if (isGitHub && canRestartGitHubAppSetup !== undefined && integration?.status?.state !== "ready") {
        throw { message: "GitHub App setup is not complete." };
      }
      if (integration?.metadata?.id && webhookUrl) {
        setPendingWebhookSetup({
          id: integration.metadata.id,
          webhookUrl,
          config: { ...configuration },
        });
        return;
      }
      handleClose();
      if (integration?.metadata?.id) {
        onCreated?.(integration.metadata.id, integration.metadata.name || created.name);
      }
    } catch (error) {
      setCreateError(error);
      showErrorToast(getApiErrorMessage(error, "Failed to create integration"));
    } finally {
      setupTab?.close();
      setIsCreatePending(false);
    }
  }, [
    integrationDefinition?.name,
    organizationId,
    effectiveIntegrationName,
    canStart,
    opensSlackOnSubmit,
    configuration,
    existingIntegrationNames,
    githubBaseName,
    isGitHub,
    canRestartGitHubAppSetup,
    onCreateIntegration,
    handleClose,
    onCreated,
    onCapabilitySetupRequired,
    resetBrowserAction,
    setRestartNeeded,
    setCreatedName,
    setupReturnTo,
    resolvedIntegrationId,
    updateIntegrationMutation,
  ]);

  const handleCompleteWebhookSetup = useCallback(async () => {
    if (!pendingWebhookSetup) return;

    try {
      await updateIntegrationMutation.mutateAsync({
        configuration: { ...pendingWebhookSetup.config, ...configuration },
      });
      handleClose();
      onCreated?.(pendingWebhookSetup.id, effectiveIntegrationName);
    } catch {
      showErrorToast("Failed to complete setup");
    }
  }, [pendingWebhookSetup, configuration, updateIntegrationMutation, handleClose, onCreated, effectiveIntegrationName]);

  if (!integrationDefinition) return null;
  const createDialog = (
    <Dialog open={open} onOpenChange={isCreatePending && opensSlackOnSubmit ? undefined : handleOpenChange}>
      <DialogContent
        className={cn(
          "max-h-[80vh] overflow-y-auto",
          appearance === "legacy" && "sm:max-w-2xl border-0 dark:border dark:border-gray-700/70",
        )}
        showCloseButton={!isCreatePending && !updateIntegrationMutation.isPending}
      >
        <DialogHeader>
          <div className="flex items-center gap-3">
            <IntegrationIcon
              integrationName={integrationDefinition.name}
              iconSlug={integrationDefinition.icon}
              className="h-6 w-6 text-gray-500 dark:text-gray-400"
            />
            <div className="flex items-center gap-2">
              <DialogTitle>
                {pendingWebhookSetup
                  ? "Complete webhook setup"
                  : `${appearance === "factories" ? "Connect" : "Configure"} ${displayName}`}
              </DialogTitle>
              {resolvedHomeHref && (
                <a
                  href={resolvedHomeHref}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex h-4 w-4 items-center justify-center text-gray-500 hover:text-gray-800 transition-colors"
                  aria-label="Open integration settings"
                >
                  <Settings className="h-4 w-4" />
                </a>
              )}
            </div>
          </div>
          {!pendingWebhookSetup && (
            <IntegrationInstructions
              description={selectedInstructions}
              browserAction={browserAction}
              providerName={integrationDefinition.name}
              onFollowAction={launchBrowserAction}
              actionDisabled={checkingForm}
              actionLaunched={actionLaunched}
              className="mt-2"
            />
          )}
        </DialogHeader>

        <div className="space-y-4 ph-no-capture">
          {pendingWebhookSetup ? (
            <>
              {webhookStepDescription ?? (
                <p className="text-sm text-gray-800 dark:text-gray-200">
                  Copy the webhook URL below and complete the required steps in your integration provider. Then enter
                  any required secrets below.
                </p>
              )}
              <div>
                <Label className="text-gray-800 dark:text-gray-100 mb-2">Webhook URL</Label>
                <div className="flex gap-2">
                  <Input type="text" readOnly value={pendingWebhookSetup.webhookUrl} className="font-mono text-sm" />
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={async () => {
                      try {
                        await navigator.clipboard.writeText(pendingWebhookSetup.webhookUrl);
                        showSuccessToast("Copied to clipboard");
                      } catch {
                        showErrorToast("Failed to copy to clipboard");
                      }
                    }}
                  >
                    Copy
                  </Button>
                </div>
              </div>
              {webhookStepFields.map((field: ConfigurationField) => (
                <ConfigurationFieldRenderer
                  key={field.name}
                  field={field}
                  value={configuration[field.name!]}
                  onChange={(value) =>
                    setConfiguration((prev) => ({
                      ...prev,
                      [field.name!]: value,
                    }))
                  }
                  allValues={configuration}
                  organizationId={organizationId}
                />
              ))}
            </>
          ) : (
            <>
              {!browserAction && !isGitHub && (
                <IntegrationNameField value={integrationName} onChange={setIntegrationName} />
              )}
              {setupFields.length > 0 && (
                <div className="space-y-4">
                  {setupFields.map((field: ConfigurationField) => {
                    if (!field.name) return null;
                    return (
                      <ConfigurationFieldRenderer
                        key={field.name}
                        field={field}
                        value={configuration[field.name]}
                        onChange={(value) =>
                          setConfiguration((prev) => ({
                            ...prev,
                            [field.name || ""]: value,
                          }))
                        }
                        allValues={configuration}
                        organizationId={organizationId}
                      />
                    );
                  })}
                </div>
              )}
            </>
          )}
        </div>

        <IntegrationCreateDialogFooter
          appearance={appearance}
          openProviderName={opensSlackOnSubmit ? displayName : undefined}
          pendingWebhookSetup={pendingWebhookSetup}
          hasBrowserAction={!!browserAction}
          canSaveBrowserAction={!browserAction?.url || actionLaunched}
          mutationPending={updateIntegrationMutation.isPending}
          isCreatePending={isCreatePending}
          canSubmit={browserAction ? setupFieldsReady : Boolean(effectiveIntegrationName.trim()) && canStart}
          onCompleteWebhookSetup={handleCompleteWebhookSetup}
          onBrowserActionConfigSave={saveBrowserActionConfig}
          onSubmit={handleSubmit}
          onClose={handleClose}
        />

        {setupError ? (
          <Alert variant="destructive">
            <AlertTitle>Unable to complete setup</AlertTitle>
            <AlertDescription>{setupError}</AlertDescription>
          </Alert>
        ) : createError ? (
          <Alert variant="destructive" className="mt-4">
            <AlertTitle>Unable to create integration</AlertTitle>
            <AlertDescription>Failed to create integration: {getApiErrorMessage(createError)}</AlertDescription>
          </Alert>
        ) : null}
      </DialogContent>
    </Dialog>
  );
  return (
    <GitHubAppSetupDialogOrFallback
      open={open}
      organizationId={organizationId}
      integrationId={resolvedIntegrationId}
      browserAction={isGitHub ? browserAction : undefined}
      needsRestart={restartNeeded || initialIntegration?.status?.githubAppSetupRestartNeeded === true}
      canRestart={canRestartGitHubAppSetup}
      settingsHref={resolvedHomeHref}
      onOpenChange={handleOpenChange}
      onCreated={onCreated}
    >
      {createDialog}
    </GitHubAppSetupDialogOrFallback>
  );
}
