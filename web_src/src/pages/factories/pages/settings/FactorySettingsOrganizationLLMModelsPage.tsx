import { Link } from "react-router";
import { factoryRouteSegment, factorySettingsSectionPath } from "../../lib/factoryPagePaths";
import { isSubscriptionTarget } from "./useModelSourceSwitch";
import { usePageTitle } from "@/hooks/usePageTitle";
import { Button } from "@/components/ui/button";

import { ClaudeSubscriptionAccessNotice } from "../../subscriptions/ClaudeSubscriptionAccessNotice";
import { FactorySettingsCard, FactorySettingsPageFrame } from "./FactorySettingsCard";
import { ModelSourceBody } from "./llmModelSourceBody";
import { ORGANIZATION_LLM_MODELS_COPY as COPY } from "./organizationLLMModelsCopy";
import { useWorkspaceModelSettings } from "./useWorkspaceModelSettings";
import { workspaceModelSourceLabel } from "./workspaceModelSource";
import { WorkspaceModelSourceDialog } from "./workspaceModelSourceSwitch";
import { WorkspaceClaudeMembers } from "./WorkspaceClaudeMembers";
import { WorkspaceCodexMembers } from "./WorkspaceCodexMembers";
import { WorkspaceCursorMembers } from "./WorkspaceCursorMembers";

export function FactorySettingsOrganizationLLMModelsPage() {
  const settings = useWorkspaceModelSettings();
  usePageTitle([COPY.pageTitle, "Settings", settings.factory.name ?? "Workspace"]);
  return (
    <FactorySettingsPageFrame title={COPY.pageTitle} subtitle={COPY.pageSubtitle}>
      {settings.canRead ? (
        <WorkspaceModelSettings settings={settings} />
      ) : (
        <p role="status" className="text-[13px] text-muted-foreground">
          {settings.permissionsLoading
            ? "Loading permissions..."
            : "You do not have permission to view workspace models."}
        </p>
      )}
      <WorkspaceModelSourceDialog settings={settings} />
    </FactorySettingsPageFrame>
  );
}

function WorkspaceModelSettings({ settings }: { settings: ReturnType<typeof useWorkspaceModelSettings> }) {
  if (settings.sourceAccess?.message) return <ClaudeSubscriptionAccessNotice {...settings.sourceAccess} />;
  const sourceUnavailable = settings.switchFrom === "unavailable";
  const sourceLabel = sourceUnavailable ? "Model source unavailable" : workspaceModelSourceLabel(settings.source);
  return (
    <div className="flex flex-col gap-4" data-testid="factory-settings-llm-models">
      <FactorySettingsCard>
        <div className="flex items-center justify-between gap-4">
          <div className="min-w-0 space-y-1">
            <p className="text-xs text-muted-foreground">Model source</p>
            <p
              role="status"
              aria-label={sourceUnavailable ? sourceLabel : `${sourceLabel} is active`}
              className="text-sm font-medium"
            >
              {sourceLabel}
            </p>
          </div>
          <Button
            ref={settings.changeSourceButtonRef}
            type="button"
            variant="outline"
            size="sm"
            className="shrink-0"
            aria-label="Change model source"
            disabled={!settings.canUpdate || settings.switcher.saving}
            onClick={() => settings.switcher.openDialog()}
          >
            Change
          </Button>
        </div>
      </FactorySettingsCard>
      <FactorySettingsCard data-testid="llm-models-list">
        {!sourceUnavailable && settings.switcher.switchedNotice ? (
          <p role="status" className="mb-4 text-xs text-muted-foreground">
            {settings.switcher.switchedNotice}
          </p>
        ) : null}
        {sourceUnavailable ? (
          <p>
            Select another model source to run tasks.{" "}
            {settings.source === "cursor-subscription" && <CursorAccountLink settings={settings} />}
          </p>
        ) : (
          <ModelSourceBody
            {...settings}
            canUpdate={
              settings.canUpdate &&
              !settings.switcher.saving &&
              (!settings.subscriptionSelected || settings.subscription.offered)
            }
          />
        )}
      </FactorySettingsCard>
      {!sourceUnavailable && <SubscriptionMembers settings={settings} />}
    </div>
  );
}

function SubscriptionMembers({ settings }: { settings: ReturnType<typeof useWorkspaceModelSettings> }) {
  const source = settings.source;
  if (!isSubscriptionTarget(source)) return null;
  const props = {
    onboarding: settings.factory.onboarding,
    organizationId: settings.organizationId,
    factoryId: settings.factoryId,
    canUpdate:
      settings.canUpdate &&
      !settings.switcher.saving &&
      !(source === "cursor-subscription" && settings.switcher.revokedCursorSetup) &&
      settings.subscription.offered,
    defaultOwnerId: settings.factory.onboarding?.codexDefaultOwnerId,
    onChangeDefaultOwner: (ownerId: string) => settings.switcher.openDialog(source, ownerId),
  };
  if (source === "cursor-subscription") {
    return <WorkspaceCursorMembers {...props} accountLink={<CursorAccountLink settings={settings} />} />;
  }
  const Members = source === "claude-subscription" ? WorkspaceClaudeMembers : WorkspaceCodexMembers;
  return <Members {...props} />;
}

function CursorAccountLink({ settings }: { settings: ReturnType<typeof useWorkspaceModelSettings> }) {
  return (
    <Link
      className="underline underline-offset-2"
      to={factorySettingsSectionPath(
        settings.organizationId,
        factoryRouteSegment(settings.factory) || settings.factoryId,
        "account",
        "cursor",
      )}
    >
      Manage your Grok Build connection
    </Link>
  );
}
