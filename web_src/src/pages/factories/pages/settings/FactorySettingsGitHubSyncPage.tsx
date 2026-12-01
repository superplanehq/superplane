import { ChevronDown, GitBranch } from "lucide-react";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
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
import { cn } from "@/lib/utils";
import { useState, type ReactNode } from "react";
import { factoryConfigurationFailure } from "../../lib/factoryConfigurationSource";

import { factoryRouteSegment, factorySettingsSectionPath } from "../../lib/factoryPagePaths";
import { useGitHubOnboarding } from "../onboarding/useGitHubOnboarding";
import { IntegrationChoiceIcon } from "../onboarding/onboardingSteps";
import { FactorySettingsCard } from "./FactorySettingsCard";
import { useFactoriesLayout } from "../../layout/factoriesLayoutContext";
import { GitHubSyncSourceForm } from "./GitHubSyncSourceForm";
import { GitHubSyncStatus } from "./GitHubSyncStatus";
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

type RunSyncAction = (action: () => Promise<unknown>) => Promise<void>;

function canEditSync(props: GitHubSyncSettingsProps): boolean {
  const busy = Boolean(props.saving || props.syncing || props.disabling);
  return props.canUpdate && !busy && !props.loading;
}

export function GitHubSyncSettings(props: GitHubSyncSettingsProps) {
  const [open, setOpen] = useState(false);
  const [actionError, setActionError] = useState("");
  const enabled = Boolean(props.source?.enabled);
  const runAction: RunSyncAction = async (action) => {
    setActionError("");
    try {
      await action();
    } catch (error) {
      setActionError(getApiErrorMessage(error, "Could not update GitHub sync. Try again."));
    }
  };
  return (
    <>
      <GitHubSyncOverview
        settings={props}
        onOpen={() => {
          setActionError("");
          setOpen(true);
        }}
      >
        <GitHubSyncStatusCard settings={props} actionError={actionError} runAction={runAction} />
      </GitHubSyncOverview>
      <Dialog
        open={open}
        onOpenChange={(nextOpen) => {
          if (!props.saving) setOpen(nextOpen);
        }}
      >
        <DialogContent className="max-h-[85vh] w-[calc(100%-2rem)] overflow-y-auto p-8 sm:max-w-2xl">
          <DialogHeader>
            <DialogTitle>{enabled ? "Edit sync source" : "Sync with GitHub"}</DialogTitle>
            <DialogDescription>Choose the repository, branch, and YAML file to sync.</DialogDescription>
          </DialogHeader>
          <GitHubSyncSourceEditor
            settings={props}
            actionError={actionError}
            onCancel={() => setOpen(false)}
            onSave={(selection) =>
              runAction(async () => {
                await props.onConfigure(selection);
                setOpen(false);
              })
            }
          />
        </DialogContent>
      </Dialog>
    </>
  );
}

function canConfigureSync(settings: GitHubSyncSettingsProps) {
  return settings.canUpdate && settings.configurationAvailable !== false;
}

function GitHubSyncOverview({
  settings: props,
  onOpen,
  children,
}: {
  settings: GitHubSyncSettingsProps;
  onOpen: () => void;
  children: ReactNode;
}) {
  const enabled = Boolean(props.source?.enabled);
  const repository = props.source?.source?.repository;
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
        <PermissionTooltip allowed={props.canUpdate} message={AGENT_RESOURCES_COPY.noUpdatePermission}>
          <Button type="button" size="sm" disabled={!canEditSync(props) || !canConfigureSync(props)} onClick={onOpen}>
            {enabled ? "Edit source" : "Configure sync"}
          </Button>
        </PermissionTooltip>
      }
    >
      {repository ? <GitHubSyncSummary source={props.source}>{children}</GitHubSyncSummary> : null}
      {!enabled && !props.loading && !repository ? (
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
  onCancel: () => void;
  onSave: (selection: GitHubSyncSelection) => Promise<void>;
}) {
  return (
    <>
      {actionError ? (
        <p role="alert" className="text-[13px] text-destructive">
          {actionError}
        </p>
      ) : null}
      {settings.statusError ? <SyncStatusError settings={settings} /> : null}
      <GitHubSyncSourceForm
        {...settings}
        disabled={!canEditSync(settings) || settings.configurationAvailable === false || Boolean(settings.statusError)}
        onCancel={onCancel}
        onSave={onSave}
      />
      {settings.source?.source?.repository ? (
        <details className="text-[13px]">
          <summary className="cursor-pointer text-muted-foreground">Current sync status</summary>
          <div className="mt-3">
            <GitHubSyncStatus source={settings.source} />
          </div>
        </details>
      ) : null}
    </>
  );
}

function GitHubSyncSummary({ source, children }: Pick<GitHubSyncSettingsProps, "source"> & { children: ReactNode }) {
  const [expanded, setExpanded] = useState(false);
  const syncSource = source?.source;
  const failed = Boolean(factoryConfigurationFailure(source));
  const labels: Record<string, string> = {
    disabled: "Disabled",
    pending: "Pending",
    syncing: "Syncing",
    successful: "Last sync succeeded",
    failed: "Sync failed",
  };
  const status = source?.enabled ? (source.status ?? "pending") : "disabled";
  const panelId = "github-sync-details";
  return (
    <div className="overflow-hidden rounded-lg border border-border">
      <Button
        type="button"
        variant="ghost"
        className="h-auto w-full min-w-0 justify-start gap-3 rounded-none px-3 py-2.5 text-left font-normal hover:bg-accent/40"
        aria-expanded={expanded}
        aria-controls={panelId}
        aria-label={`Manage sync for ${syncSource?.repository}`}
        onClick={() => setExpanded((current) => !current)}
      >
        <IntegrationChoiceIcon name="github" />
        <span className="min-w-0 flex-1 truncate text-[13px] font-medium">{syncSource?.repository}</span>
        <span className="max-w-[50%] shrink-0 truncate text-[12px] text-muted-foreground">
          {syncSource?.branch} ·{" "}
          <span role="status" className={failed ? "text-destructive" : undefined}>
            {labels[status] ?? "Pending"}
            {failed && status !== "failed" ? " · Previous sync failed" : null}
          </span>
        </span>
        <ChevronDown
          className={cn("size-4 shrink-0 text-muted-foreground transition-transform", expanded && "rotate-180")}
          aria-hidden
        />
      </Button>
      {expanded ? (
        <div id={panelId} className="border-t border-border bg-muted/30 px-3 py-3">
          {children}
        </div>
      ) : null}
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

function GitHubSyncStatusCard({
  settings,
  actionError,
  runAction,
}: {
  settings: GitHubSyncSettingsProps;
  actionError: string;
  runAction: RunSyncAction;
}) {
  const enabled = Boolean(settings.source?.enabled);
  return (
    <div data-testid="factory-settings-github-sync-status">
      <div className="space-y-4 text-[13px]">
        {settings.loading && !settings.source ? (
          <p role="status">Loading sync status...</p>
        ) : (
          <GitHubSyncStatus source={settings.source} />
        )}
        {settings.configurationAvailable === false ? (
          <p className="text-muted-foreground">Enable Factory-as-Code in organization settings to change the source.</p>
        ) : null}
        {!settings.canUpdate ? (
          <p className="text-muted-foreground">You need workspace edit permission to change or retry sync.</p>
        ) : null}
        {actionError ? (
          <p role="alert" className="text-destructive">
            {actionError}
          </p>
        ) : null}
        {enabled ? <GitHubSyncRecoveryControls settings={settings} runAction={runAction} /> : null}
      </div>
    </div>
  );
}

function GitHubSyncRecoveryControls({
  settings,
  runAction,
}: {
  settings: GitHubSyncSettingsProps;
  runAction: RunSyncAction;
}) {
  const canEdit = canEditSync(settings);
  const syncInProgress = settings.source?.status === "pending" || settings.source?.status === "syncing";
  return (
    <div className="flex flex-wrap justify-end gap-2 border-t border-border pt-3">
      <LoadingButton
        size="sm"
        loading={settings.syncing}
        disabled={!canEdit || syncInProgress}
        onClick={() => void runAction(settings.onSync)}
      >
        Sync now
      </LoadingButton>
      <LoadingButton
        size="sm"
        variant="outline"
        loading={settings.disabling}
        disabled={!canEdit}
        onClick={() => void runAction(settings.onDisable)}
      >
        Disable sync
      </LoadingButton>
    </div>
  );
}
