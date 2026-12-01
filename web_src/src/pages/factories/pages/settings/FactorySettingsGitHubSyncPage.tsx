import { GitBranch } from "lucide-react";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Link } from "@/components/Link/link";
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
import { useState } from "react";
import { factoryConfigurationFailure } from "../../lib/factoryConfigurationSource";

import { factoryAgentPath, factoryRouteSegment, factorySettingsSectionPath } from "../../lib/factoryPagePaths";
import { useGitHubOnboarding } from "../onboarding/useGitHubOnboarding";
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
      repositoriesHref={`${factoryAgentPath(organizationId, factoryRouteSegment(factory))}#agent-cross-repo`}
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
  const [editing, setEditing] = useState(false);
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
  const showForm = !enabled || editing;
  return (
    <>
      <GitHubSyncOverview
        settings={props}
        onOpen={() => {
          setEditing(false);
          setActionError("");
          setOpen(true);
        }}
      />
      <Dialog
        open={open}
        onOpenChange={(nextOpen) => {
          if (!props.saving) setOpen(nextOpen);
        }}
      >
        <DialogContent className="max-h-[85vh] overflow-y-auto">
          <DialogHeader>
            <DialogTitle>{showForm ? (enabled ? "Edit sync source" : "Sync with GitHub") : "GitHub sync"}</DialogTitle>
            <DialogDescription>
              {showForm
                ? "Choose the repository, branch, and YAML file to sync."
                : "Manage the source and check the latest sync."}
            </DialogDescription>
          </DialogHeader>
          {showForm ? (
            <GitHubSyncSourceEditor
              settings={props}
              actionError={actionError}
              onCancel={() => (enabled ? setEditing(false) : setOpen(false))}
              onSave={(selection) =>
                runAction(async () => {
                  await props.onConfigure(selection);
                  setEditing(false);
                  setOpen(false);
                })
              }
            />
          ) : (
            <GitHubSyncStatusCard
              settings={{
                ...props,
                onDisable: async () => {
                  await props.onDisable();
                  setOpen(false);
                },
              }}
              actionError={actionError}
              runAction={runAction}
              onEditSource={() => setEditing(true)}
            />
          )}
          <GitHubSyncConfigurationHelp repositoriesHref={props.repositoriesHref} onNavigate={() => setOpen(false)} />
        </DialogContent>
      </Dialog>
    </>
  );
}

function canConfigureSync(settings: GitHubSyncSettingsProps) {
  return settings.canUpdate && settings.configurationAvailable !== false;
}

function GitHubSyncOverview({ settings: props, onOpen }: { settings: GitHubSyncSettingsProps; onOpen: () => void }) {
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
        <PermissionTooltip allowed={enabled || props.canUpdate} message={AGENT_RESOURCES_COPY.noUpdatePermission}>
          <Button
            type="button"
            size="sm"
            disabled={props.loading || (!enabled && !canConfigureSync(props))}
            onClick={onOpen}
          >
            {enabled ? "Manage sync" : "Configure sync"}
          </Button>
        </PermissionTooltip>
      }
    >
      {repository ? <GitHubSyncSummary source={props.source} /> : null}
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

function GitHubSyncSummary({ source }: Pick<GitHubSyncSettingsProps, "source">) {
  const failed = Boolean(factoryConfigurationFailure(source));
  const labels: Record<string, string> = {
    disabled: "Disabled",
    pending: "Pending",
    syncing: "Syncing",
    successful: "Last sync succeeded",
    failed: "Sync failed",
  };
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border pt-3 text-[12px]">
      <p className="min-w-0 break-all text-muted-foreground">
        {source?.source?.repository} · {source?.source?.branch}
      </p>
      <p role="status" className={failed ? "text-destructive" : "text-muted-foreground"}>
        {labels[source?.status ?? "pending"] ?? "Pending"}
        {failed && source?.status !== "failed" ? " · Previous sync failed" : null}
      </p>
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
  onEditSource,
}: {
  settings: GitHubSyncSettingsProps;
  actionError: string;
  runAction: RunSyncAction;
  onEditSource: () => void;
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
        {settings.statusError ? <SyncStatusError settings={settings} /> : null}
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
        {enabled ? (
          <GitHubSyncRecoveryControls settings={settings} runAction={runAction} onEditSource={onEditSource} />
        ) : null}
        {enabled ? (
          <p className="text-muted-foreground">Disabling sync keeps the current workspace configuration.</p>
        ) : null}
      </div>
    </div>
  );
}

function GitHubSyncRecoveryControls({
  settings,
  runAction,
  onEditSource,
}: {
  settings: GitHubSyncSettingsProps;
  runAction: RunSyncAction;
  onEditSource: () => void;
}) {
  const canEdit = canEditSync(settings);
  return (
    <div className="flex flex-wrap gap-2">
      <LoadingButton
        size="sm"
        loading={settings.syncing}
        disabled={!canEdit}
        onClick={() => void runAction(settings.onSync)}
      >
        Sync now
      </LoadingButton>
      <Button
        size="sm"
        variant="outline"
        disabled={!canEdit || settings.configurationAvailable === false}
        onClick={onEditSource}
      >
        Edit source
      </Button>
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

function GitHubSyncConfigurationHelp(props: { repositoriesHref: string; onNavigate: () => void }) {
  return (
    <details className="text-[12px]">
      <summary className="cursor-pointer text-muted-foreground">How GitHub sync works</summary>
      <div className="mt-3 space-y-3 leading-5 text-muted-foreground">
        <p>
          Enabling sync immediately applies the selected file. Each successful sync applies the workspace name, stages,
          automations, and settings declared in YAML.
        </p>
        <p>
          You can edit the workspace while sync is enabled. A later successful sync can overwrite manual changes covered
          by YAML.
        </p>
        <p>
          YAML does not change workspace repositories.{" "}
          <Link href={props.repositoriesHref} className="underline" onClick={props.onNavigate}>
            Manage repository settings
          </Link>
          .
        </p>
        <p>
          After a repository change, refresh the informational repositories section from a new export, or omit that
          section.
        </p>
        <details>
          <summary className="cursor-pointer text-foreground">YAML format and shared files</summary>
          <p className="mt-2">
            Start with a CLI workspace export. Keep stage and automation IDs stable when you rename them.
          </p>
          <p>
            Automation paths resolve relative to the workspace file. Multiple workspaces can reference the same
            automation file.
          </p>
          <pre className="mt-3 overflow-x-auto rounded-md bg-muted p-3 text-foreground">{`apiVersion: v2
kind: Factory
name: Delivery
stages:
  - id: review
    name: Review
    automations:
      - id: review-task
        name: Review task
        uses: ./automations/review.yml`}</pre>
          <p className="mt-2">
            This excerpt shows the format. Use the complete export to preserve all required stages and automations.
          </p>
        </details>
      </div>
    </details>
  );
}
