import { ChevronDown, GitBranch, RefreshCw } from "lucide-react";
import { PermissionTooltip } from "@/components/PermissionGate";
import { Button } from "@/components/ui/button";
import { LoadingButton } from "@/components/ui/loading-button";
import { usePermissions } from "@/contexts/usePermissions";
import {
  useConfigureFactoryConfigurationSource,
  useDisableFactoryConfigurationSource,
  useFactoryConfigurationSource,
  useSyncFactoryConfigurationNow,
} from "@/hooks/useFactoryData";
import { useExperimentalFeature } from "@/hooks/useExperimentalFeature";
import { FEATURE_FACTORY_AS_CODE } from "@/lib/experimentalFeatures";
import { getApiErrorMessage } from "@/lib/errors";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/ui/collapsible";
import { useState, type ReactNode } from "react";
import { factoryConfigurationFailure } from "../../lib/factoryConfigurationSource";

import { factoryRouteSegment, factorySettingsSectionPath } from "../../lib/factoryPagePaths";
import { useGitHubOnboarding } from "../onboarding/useGitHubOnboarding";
import { IntegrationChoiceIcon } from "../onboarding/onboardingSteps";
import { FactorySettingsCard } from "./FactorySettingsCard";
import { useFactoriesLayout } from "../../layout/factoriesLayoutContext";
import { GitHubSyncSourceForm } from "./GitHubSyncSourceForm";
import { GitHubAutomaticSyncStatus, GitHubSyncStatus } from "./GitHubSyncStatus";
import { AGENT_RESOURCES_COPY } from "./agentResourceCopy";
import type { GitHubSyncSelection, GitHubSyncSettingsProps } from "./githubSyncSettingsTypes";
export type { GitHubSyncSelection } from "./githubSyncSettingsTypes";

export function WorkspaceGitHubSyncSection() {
  const { organizationId, factory, configurationSource } = useFactoriesLayout();
  const { has } = useExperimentalFeature(organizationId);
  const configurationAvailable = has(FEATURE_FACTORY_AS_CODE);
  if (!configurationAvailable && !(configurationSource ?? factory?.configurationSource)?.enabled) return null;
  return <WorkspaceGitHubSyncSettings configurationAvailable={configurationAvailable} />;
}

function WorkspaceGitHubSyncSettings({ configurationAvailable }: { configurationAvailable: boolean }) {
  const { organizationId, factoryId, factory, configurationSource } = useFactoriesLayout();
  const savedSource = configurationSource ?? factory?.configurationSource;
  const { canAct, isLoading: permissionsLoading } = usePermissions();
  const status = useFactoryConfigurationSource(
    organizationId,
    factoryId,
    configurationAvailable || Boolean(savedSource?.enabled),
  );
  const catalog = useGitHubOnboarding(organizationId, { poll: false, pollWhileSynchronizing: true });
  const configure = useConfigureFactoryConfigurationSource(organizationId, factoryId);
  const sync = useSyncFactoryConfigurationNow(organizationId, factoryId);
  const disable = useDisableFactoryConfigurationSource(organizationId, factoryId);

  return (
    <GitHubSyncSettings
      organizationId={organizationId}
      factoryId={factoryId}
      source={status.data ?? savedSource}
      loading={status.isPending && (configurationAvailable || Boolean(savedSource?.enabled))}
      statusError={status.isError ? getApiErrorMessage(status.error, "Could not load sync status.") : undefined}
      onRefreshStatus={() => void status.refetch()}
      {...repositoryCatalogProps(catalog)}
      configurationAvailable={configurationAvailable}
      canUpdate={!permissionsLoading && canAct("factories", "update")}
      saving={configure.isPending}
      syncing={sync.isPending}
      disabling={disable.isPending}
      onConfigure={(selection) =>
        configure.mutateAsync({
          ...selection,
          lineId: status.data?.source?.lineId || savedSource?.source?.lineId,
        })
      }
      onSync={() => sync.mutateAsync()}
      onDisable={() => disable.mutateAsync()}
      connectionsHref={factorySettingsSectionPath(
        organizationId,
        factoryRouteSegment(factory),
        "organization",
        "integrations",
      )}
    />
  );
}

function repositoryCatalogProps(catalog: ReturnType<typeof useGitHubOnboarding>) {
  return {
    repositories: catalog.data?.repositories ?? [],
    repositoriesLoading: catalog.isPending,
    repositoriesUnavailable: catalog.isError || !catalog.data?.repositories?.length,
    repositoriesError: catalog.refresh.isError
      ? getApiErrorMessage(catalog.refresh.error, "Could not refresh repositories. Try again.")
      : undefined,
    refreshingRepositories: catalog.refresh.isPending || catalog.data?.synchronizing,
    onRefreshRepositories: () => void catalog.refresh.mutate(undefined),
  };
}

async function runAction(action: () => Promise<unknown>, setError: (message: string) => void) {
  setError("");
  try {
    await action();
  } catch (error) {
    setError(getApiErrorMessage(error, "Could not update GitHub sync. Try again."));
  }
}

function canEditSync(props: GitHubSyncSettingsProps): boolean {
  const busy = Boolean(props.saving || props.syncing || props.disabling);
  return props.canUpdate && !busy && !props.loading;
}

export function GitHubSyncSettings(props: GitHubSyncSettingsProps) {
  const [configuring, setConfiguring] = useState(false);
  // Polling must preserve drafts; reset the editor only after its own successful save.
  const [sourceSaveCount, setSourceSaveCount] = useState(0);
  const [sourceError, setSourceError] = useState("");
  const [syncError, setSyncError] = useState("");
  const savedSource = props.source?.source;
  const repository = savedSource?.repository;
  const sourceEditor = (
    <GitHubSyncSourceEditor
      key={sourceSaveCount}
      settings={props}
      actionError={sourceError}
      onCancel={repository ? undefined : () => setConfiguring(false)}
      onSave={(selection) =>
        runAction(async () => {
          await props.onConfigure(selection);
          setSourceSaveCount((count) => count + 1);
          setConfiguring(false);
        }, setSourceError)
      }
    />
  );

  return (
    <FactorySettingsCard
      id="github-sync"
      title="GitHub sync"
      titleClassName="text-sm font-semibold"
      description="Sync workspace configuration from a GitHub YAML file."
      icon={<GitBranch className="size-4" strokeWidth={1.75} aria-hidden />}
      iconClassName="border-border bg-muted/60 text-foreground"
      className="shadow-sm"
      data-testid="agent-github-sync"
      action={
        !repository ? (
          <PermissionTooltip allowed={props.canUpdate} message={AGENT_RESOURCES_COPY.noUpdatePermission}>
            <Button
              type="button"
              size="sm"
              disabled={!canEditSync(props) || props.configurationAvailable === false}
              onClick={() => {
                setSourceError("");
                setConfiguring(true);
              }}
            >
              Configure sync
            </Button>
          </PermissionTooltip>
        ) : undefined
      }
    >
      {repository ? (
        <div className="space-y-2">
          <GitHubSyncDisclosure
            title="Configuration source"
            icon={<IntegrationChoiceIcon name="github" size={16} />}
            summary={
              <span className="block truncate">{[repository, savedSource?.branch].filter(Boolean).join(" · ")}</span>
            }
            disabled={props.saving}
          >
            {sourceEditor}
          </GitHubSyncDisclosure>
          <GitHubSyncDisclosure
            title="Sync status"
            icon={<RefreshCw className="size-4 text-muted-foreground" aria-hidden />}
            summary={<GitHubSyncStatusSummary settings={props} />}
          >
            <GitHubSyncStatusCard
              settings={props}
              actionError={syncError}
              onSync={() => void runAction(props.onSync, setSyncError)}
              onDisable={() => void runAction(props.onDisable, setSyncError)}
            />
          </GitHubSyncDisclosure>
        </div>
      ) : (
        <>
          {configuring ? (
            <div className="min-w-0 rounded-lg border border-border bg-muted/30 px-3 py-3">{sourceEditor}</div>
          ) : null}
          {!props.source?.enabled && !props.loading && !configuring ? (
            <p role="status" className="text-[12px] text-muted-foreground">
              Sync is disabled.
            </p>
          ) : null}
          {props.loading ? (
            <p role="status" className="text-[13px] text-muted-foreground">
              Loading sync status...
            </p>
          ) : null}
          {props.statusError ? <SyncStatusError settings={props} /> : null}
        </>
      )}
    </FactorySettingsCard>
  );
}

function GitHubSyncSourceEditor({
  settings,
  actionError,
  onCancel,
  onSave,
}: {
  settings: GitHubSyncSettingsProps;
  actionError: string;
  onCancel?: () => void;
  onSave: (selection: GitHubSyncSelection) => Promise<void>;
}) {
  return (
    <>
      {actionError ? <SyncActionError message={actionError} /> : null}
      {settings.configurationAvailable === false ? (
        <p className="mb-3 text-[13px] text-muted-foreground">
          Enable Factory-as-Code in organization settings to change the source.
        </p>
      ) : null}
      <GitHubSyncSourceForm
        {...settings}
        disabled={!canEditSync(settings) || settings.configurationAvailable === false || Boolean(settings.statusError)}
        onCancel={onCancel}
        onSave={onSave}
      />
    </>
  );
}

function GitHubSyncDisclosure({
  title,
  icon,
  summary,
  children,
  disabled,
}: {
  title: string;
  icon: ReactNode;
  summary: ReactNode;
  children: ReactNode;
  disabled?: boolean;
}) {
  return (
    <Collapsible disabled={disabled} className="overflow-hidden rounded-lg border border-border">
      <CollapsibleTrigger asChild>
        <Button
          type="button"
          variant="ghost"
          className="group h-auto w-full min-w-0 justify-start gap-2 rounded-none px-3 py-2.5 text-left font-normal hover:bg-accent/40 sm:gap-3"
        >
          {icon}
          <span className="shrink-0 text-[13px] font-medium">{title}</span>
          <div className="min-w-0 flex-1 whitespace-normal text-right text-[12px] text-muted-foreground">{summary}</div>
          <ChevronDown
            className="size-4 shrink-0 text-muted-foreground transition-transform group-data-[state=open]:rotate-180"
            aria-hidden
          />
        </Button>
      </CollapsibleTrigger>
      <CollapsibleContent className="min-w-0 border-t border-border bg-muted/30 px-3 py-3">
        {children}
      </CollapsibleContent>
    </Collapsible>
  );
}

function GitHubSyncStatusSummary({ settings }: { settings: GitHubSyncSettingsProps }) {
  const { source, statusError, loading } = settings;
  const failed = Boolean(factoryConfigurationFailure(source));
  const labels: Record<string, string> = {
    disabled: "Disabled",
    pending: "Pending",
    syncing: "Syncing",
    successful: "Last sync succeeded",
    failed: "Sync failed",
  };
  const status = source?.enabled ? (source.status ?? "pending") : "disabled";
  if (statusError)
    return (
      <span role="status" className="text-destructive">
        Status unavailable
      </span>
    );
  if (loading) return <span role="status">Loading...</span>;
  return (
    <div className="space-y-1">
      <span role="status" className={failed ? "text-destructive" : undefined}>
        {labels[status] ?? "Pending"}
        {failed && status !== "failed" ? " · Previous sync failed" : null}
      </span>
      <GitHubAutomaticSyncStatus source={source} compact />
    </div>
  );
}

function SyncStatusError({ settings }: { settings: GitHubSyncSettingsProps }) {
  return (
    <div role="alert" className="space-y-2 text-[13px] text-destructive">
      <p>{settings.statusError}</p>
      <Button variant="outline" size="sm" onClick={settings.onRefreshStatus}>
        Reload status
      </Button>
    </div>
  );
}

type SyncControlsProps = {
  settings: GitHubSyncSettingsProps;
  onSync: () => void;
  onDisable: () => void;
};

function SyncActionError({ message }: { message: string }) {
  return (
    <p role="alert" className="text-[13px] text-destructive">
      {message}
    </p>
  );
}

function GitHubSyncStatusCard({ actionError, ...controls }: SyncControlsProps & { actionError: string }) {
  const { settings } = controls;
  return (
    <div className="space-y-4 text-[13px]" data-testid="factory-settings-github-sync-status">
      {settings.statusError ? <SyncStatusError settings={settings} /> : null}
      {actionError ? <SyncActionError message={actionError} /> : null}
      <GitHubSyncStatus source={settings.source} />
      {!settings.canUpdate ? (
        <p className="text-muted-foreground">You need workspace edit permission to change or retry sync.</p>
      ) : null}
      {settings.source?.enabled ? <GitHubSyncRecoveryControls {...controls} /> : null}
    </div>
  );
}

function GitHubSyncRecoveryControls({ settings, onSync, onDisable }: SyncControlsProps) {
  const canEdit = canEditSync(settings);
  const syncInProgress = settings.source?.status === "pending" || settings.source?.status === "syncing";
  return (
    <div className="flex flex-wrap justify-end gap-2 border-t border-border pt-3">
      <LoadingButton size="sm" loading={settings.syncing} disabled={!canEdit || syncInProgress} onClick={onSync}>
        Sync now
      </LoadingButton>
      <LoadingButton size="sm" variant="outline" loading={settings.disabling} disabled={!canEdit} onClick={onDisable}>
        Disable sync
      </LoadingButton>
    </div>
  );
}
