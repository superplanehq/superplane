import { ChevronDown, GitBranch, RefreshCw } from "lucide-react";
import { PermissionTooltip } from "@/components/PermissionGate";
import { Button } from "@/components/ui/button";
import { LoadingButton } from "@/components/ui/loading-button";
import { usePermissions } from "@/contexts/usePermissions";
import {
  useConfigureFactoryConfigurationSource,
  useCreateWorkOrder,
  useDisableFactoryConfigurationSource,
  useFactoryConfigurationSource,
  useSyncFactoryConfigurationNow,
} from "@/hooks/useFactoryData";
import { getApiErrorMessage } from "@/lib/errors";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/ui/collapsible";
import { useState, type ReactNode } from "react";
import { useNavigate } from "react-router";
import { factoryConfigurationFailure, factoryConfigurationSourceProvider } from "../../lib/factoryConfigurationSource";
import { factoryConfigurationRepairTask } from "../../lib/factoryConfigurationRepairTask";

import { factoryRouteSegment, factorySettingsSectionPath, workOrderOpenPath } from "../../lib/factoryPagePaths";
import { useConfigurationSourceRepositories } from "./useConfigurationSourceRepositories";
import { IntegrationChoiceIcon } from "../onboarding/onboardingSteps";
import { FactorySettingsCard } from "./FactorySettingsCard";
import { useFactoriesLayout } from "../../layout/factoriesLayoutContext";
import { GitHubSyncSourceForm } from "./GitHubSyncSourceForm";
import { GitHubAutomaticSyncStatus, GitHubSyncStatus } from "./GitHubSyncStatus";
import { AGENT_RESOURCES_COPY } from "./agentResourceCopy";
import type { GitHubSyncSelection, GitHubSyncSettingsProps } from "./githubSyncSettingsTypes";
export type { GitHubSyncSelection } from "./githubSyncSettingsTypes";

export function WorkspaceGitHubSyncSection() {
  const navigate = useNavigate();
  const { organizationId, factoryId, factory, configurationSource } = useFactoriesLayout();
  const savedSource = configurationSource ?? factory?.configurationSource;
  const { canAct, isLoading: permissionsLoading } = usePermissions();
  const status = useFactoryConfigurationSource(organizationId, factoryId);
  const repositories = useConfigurationSourceRepositories(organizationId, savedSource?.source);
  const configure = useConfigureFactoryConfigurationSource(organizationId, factoryId);
  const sync = useSyncFactoryConfigurationNow(organizationId, factoryId);
  const disable = useDisableFactoryConfigurationSource(organizationId, factoryId);
  const createTask = useCreateWorkOrder(organizationId, factoryId);
  const source = status.data ?? savedSource;

  return (
    <GitHubSyncSettings
      organizationId={organizationId}
      factoryId={factoryId}
      source={source}
      loading={status.isPending}
      statusError={status.isError ? getApiErrorMessage(status.error, "Could not load sync status.") : undefined}
      onRefreshStatus={() => void status.refetch()}
      {...repositories}
      canUpdate={!permissionsLoading && canAct("factories", "update")}
      canCreateTask={!permissionsLoading && canAct("work_orders", "create")}
      saving={configure.isPending}
      syncing={sync.isPending}
      disabling={disable.isPending}
      fixing={createTask.isPending}
      onConfigure={(selection) =>
        configure.mutateAsync({
          ...selection,
          lineId: status.data?.source?.lineId || savedSource?.source?.lineId,
        })
      }
      onSync={() => sync.mutateAsync()}
      onDisable={() => disable.mutateAsync()}
      onFix={async () => {
        if (!source || !factoryConfigurationFailure(source)) return;
        const task = await createTask.mutateAsync(factoryConfigurationRepairTask(source));
        navigate(workOrderOpenPath(organizationId, factoryRouteSegment(factory), task.number));
      }}
      connectionsHref={factorySettingsSectionPath(
        organizationId,
        factoryRouteSegment(factory),
        "organization",
        "integrations",
      )}
    />
  );
}

async function runAction(
  action: () => Promise<unknown>,
  setError: (message: string) => void,
  fallback = "Could not update configuration sync. Try again.",
) {
  setError("");
  try {
    await action();
  } catch (error) {
    setError(getApiErrorMessage(error, fallback));
  }
}

function canEditSync(props: GitHubSyncSettingsProps): boolean {
  return props.canUpdate && !syncActionPending(props) && !props.loading;
}

function syncActionPending(props: GitHubSyncSettingsProps): boolean {
  return Boolean(props.saving || props.syncing || props.disabling || props.fixing);
}

export function GitHubSyncSettings(props: GitHubSyncSettingsProps) {
  const [configuring, setConfiguring] = useState(false);
  // Polling must preserve drafts; reset the editor only after its own successful save.
  const [sourceSaveCount, setSourceSaveCount] = useState(0);
  const [sourceError, setSourceError] = useState("");
  const [syncError, setSyncError] = useState("");
  const savedSource = props.source?.source;
  const onFix = props.onFix;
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
      title="Repository sync"
      titleClassName="text-sm font-semibold"
      description="Sync workspace configuration from a GitHub or Bitbucket YAML file."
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
              disabled={!canEditSync(props)}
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
            icon={<IntegrationChoiceIcon name={factoryConfigurationSourceProvider(savedSource)} size={16} />}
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
              onFix={
                onFix
                  ? () => void runAction(onFix, setSyncError, "Could not create a repair task. Try again.")
                  : undefined
              }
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
      <GitHubSyncSourceForm
        {...settings}
        disabled={!canEditSync(settings) || Boolean(settings.statusError)}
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
  onFix?: () => void;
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

function GitHubSyncRecoveryControls({ settings, onSync, onDisable, onFix }: SyncControlsProps) {
  const canEdit = canEditSync(settings);
  const syncInProgress = settings.source?.status === "pending" || settings.source?.status === "syncing";
  const showFix = Boolean(onFix && factoryConfigurationFailure(settings.source));
  const canCreateRepairTask =
    settings.canCreateTask &&
    !settings.loading &&
    !settings.statusError &&
    !syncActionPending(settings) &&
    !syncInProgress;
  return (
    <div className="flex flex-wrap justify-end gap-2 border-t border-border pt-3">
      {showFix ? (
        <>
          <p className="basis-full text-muted-foreground">
            Create a task in this workspace with the YAML source and sync errors.
          </p>
          <PermissionTooltip allowed={Boolean(settings.canCreateTask)} message="You need permission to create tasks.">
            <LoadingButton size="sm" loading={settings.fixing} disabled={!canCreateRepairTask} onClick={onFix}>
              Fix now
            </LoadingButton>
          </PermissionTooltip>
        </>
      ) : null}
      <LoadingButton
        size="sm"
        variant={showFix ? "outline" : "default"}
        loading={settings.syncing}
        disabled={!canEdit || syncInProgress}
        onClick={onSync}
      >
        Sync now
      </LoadingButton>
      <LoadingButton size="sm" variant="outline" loading={settings.disabling} disabled={!canEdit} onClick={onDisable}>
        Disable sync
      </LoadingButton>
    </div>
  );
}
