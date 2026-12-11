import { factoriesListFactoryConfigurationSourceBranches, type MeVcsProviderRepository } from "@/api-client";
import { useQuery } from "@tanstack/react-query";
import { ExternalLink } from "lucide-react";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { repositoryBranchChoices } from "@/lib/repositoryBranchChoices";
import { getApiErrorMessage } from "@/lib/errors";
import { Link } from "@/components/Link/link";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Label } from "@/components/ui/label";
import { LoadingButton } from "@/components/ui/loading-button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useEffect, useState } from "react";

import {
  factoryConfigurationSourceFileUrl,
  factoryConfigurationSourceProvider,
} from "../../lib/factoryConfigurationSource";
import { RepositoryPicker } from "../onboarding/onboardingSteps";
import type { GitHubSyncSelection, GitHubSyncSettingsProps } from "./githubSyncSettingsTypes";
import { BranchPicker } from "./BranchPicker";
import { RepositoryAccessFooter } from "./WorkspaceRepositoriesSection";

type SourceFormProps = Pick<
  GitHubSyncSettingsProps,
  | "source"
  | "provider"
  | "onProviderChange"
  | "organizationId"
  | "factoryId"
  | "repositories"
  | "repositoriesLoading"
  | "repositoriesUnavailable"
  | "repositoriesError"
  | "refreshingRepositories"
  | "onRefreshRepositories"
  | "connectionsHref"
  | "canUpdate"
  | "saving"
> & {
  disabled: boolean;
  onCancel?: () => void;
  onSave: (selection: GitHubSyncSelection) => Promise<void>;
};

function useGitHubSyncSourceDraft(props: SourceFormProps) {
  const savedRepository = props.source?.source?.repository ?? "";
  const savedProvider = factoryConfigurationSourceProvider(props.source?.source);
  const savedRepositoryId =
    (savedProvider === "bitbucket" ? props.source?.source?.repositoryExternalId : props.source?.source?.repositoryId) ??
    "";
  const savedBranch = props.source?.source?.branch ?? "";
  const savedPath = props.source?.source?.manifestPath || ".superplane/main.yml";
  const saved = {
    provider: savedProvider,
    repositoryId: savedRepositoryId,
    repository: savedRepository,
    branch: savedBranch,
    manifestPath: savedPath,
  };
  const savedVersion = JSON.stringify(saved);
  const [baseline, setBaseline] = useState(savedVersion);
  const [draft, setDraft] = useState(saved);
  const { onProviderChange } = props;
  useEffect(() => {
    onProviderChange?.(draft.provider);
  }, [draft.provider, onProviderChange]);
  const dirty = JSON.stringify(draft) !== baseline;
  const sourceChanged = savedVersion !== baseline;
  useEffect(() => {
    if (dirty || !sourceChanged) return;
    setDraft({
      provider: savedProvider,
      repositoryId: savedRepositoryId,
      repository: savedRepository,
      branch: savedBranch,
      manifestPath: savedPath,
    });
    setBaseline(savedVersion);
  }, [dirty, sourceChanged, savedVersion, savedRepositoryId, savedRepository, savedBranch, savedPath, savedProvider]);
  const selected = props.repositories.find((candidate) => {
    if (draft.repositoryId) return sourceRepositoryId(draft.provider, candidate) === draft.repositoryId;
    return candidate.fullName === draft.repository;
  });
  const selectRepository = (repository: string) => {
    const choice = props.repositories.find((candidate) => candidate.fullName === repository);
    setDraft((current) => ({
      ...current,
      provider: props.provider ?? savedProvider,
      repositoryId: sourceRepositoryId(props.provider ?? savedProvider, choice),
      repository,
      branch:
        repository.toLowerCase() === current.repository.toLowerCase() ||
        sourceRepositoryId(props.provider ?? savedProvider, choice) === current.repositoryId
          ? current.branch
          : (choice?.defaultBranch ?? ""),
    }));
  };
  return { draft, setDraft, selected, selectRepository, dirty, hasNewerSource: dirty && sourceChanged };
}

function sourceRepositoryId(provider: string, repository?: MeVcsProviderRepository) {
  return (provider === "bitbucket" ? repository?.externalId : repository?.repositoryId) ?? "";
}

function sourceDraftIsValid(model: ReturnType<typeof useGitHubSyncSourceDraft>, disabled: boolean): boolean {
  if (disabled || model.hasNewerSource || !sourceRepositoryId(model.draft.provider, model.selected)) return false;
  return Boolean(model.draft.branch.trim() && model.draft.manifestPath.trim());
}

function repositoryRecoveryIsNeeded(settings: SourceFormProps, selectedRepositoryUnavailable: boolean): boolean {
  return Boolean(
    settings.repositoriesLoading ||
      settings.repositoriesUnavailable ||
      settings.repositoriesError ||
      selectedRepositoryUnavailable,
  );
}

export function GitHubSyncSourceForm(props: SourceFormProps) {
  const model = useGitHubSyncSourceDraft(props);
  const { draft, setDraft, selected } = model;
  const [pickingRepository, setPickingRepository] = useState(!draft.repository);
  const selectedRepositoryUnavailable = Boolean(draft.repository && !selected && !props.repositoriesLoading);
  const repositoriesNeedAttention = repositoryRecoveryIsNeeded(props, selectedRepositoryUnavailable);
  const canSave =
    !pickingRepository && sourceDraftIsValid(model, props.disabled) && (!props.source?.enabled || model.dirty);

  return (
    <div className="min-w-0" data-testid="factory-settings-github-sync-source">
      <form
        className="flex flex-col gap-4"
        onSubmit={(event) => {
          event.preventDefault();
          if (!canSave) return;
          void props.onSave({
            repositoryId: draft.provider === "bitbucket" ? 0 : Number(selected?.repositoryId),
            ...(draft.provider === "bitbucket" ? { provider: draft.provider, repository: selected?.fullName } : {}),
            branch: draft.branch.trim(),
            manifestPath: draft.manifestPath.trim(),
          });
        }}
      >
        {model.hasNewerSource ? (
          <p role="alert" className="text-[12px] text-destructive">
            This source changed. Your draft is kept. Copy your changes, then reopen source editing before saving.
          </p>
        ) : null}
        <div className="flex items-center justify-between gap-3">
          <p className="min-w-0 truncate text-[13px] font-medium">{draft.repository}</p>
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={props.disabled}
            onClick={() => setPickingRepository(true)}
          >
            Change repository
          </Button>
        </div>
        <GitHubSyncBranchField settings={props} model={model} />
        <GitHubSyncManifestPathField
          value={draft.manifestPath}
          disabled={props.disabled}
          savedFileUrl={factoryConfigurationSourceFileUrl(props.source?.source)}
          onChange={(manifestPath) => setDraft((current) => ({ ...current, manifestPath }))}
        />
        {repositoriesNeedAttention && !pickingRepository ? (
          <GitHubRepositoryAvailability {...props} selectedRepositoryUnavailable={selectedRepositoryUnavailable} />
        ) : null}
        <div className="flex justify-end gap-2">
          {props.onCancel ? (
            <Button type="button" variant="outline" disabled={props.saving} onClick={props.onCancel}>
              Cancel
            </Button>
          ) : null}
          <LoadingButton type="submit" loading={props.saving} disabled={!canSave}>
            {props.source?.enabled ? "Save source" : "Enable sync"}
          </LoadingButton>
        </div>
      </form>
      <GitHubSyncRepositoryDialog
        settings={props}
        model={model}
        open={pickingRepository}
        onOpenChange={setPickingRepository}
        selectedRepositoryUnavailable={selectedRepositoryUnavailable}
      />
    </div>
  );
}

function GitHubSyncRepositoryDialog({
  settings,
  model,
  open,
  onOpenChange,
  selectedRepositoryUnavailable,
}: {
  settings: SourceFormProps;
  model: ReturnType<typeof useGitHubSyncSourceDraft>;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  selectedRepositoryUnavailable: boolean;
}) {
  const { draft, selected } = model;
  const repositoryNames = settings.repositories.flatMap((candidate) =>
    candidate.fullName ? [candidate.fullName] : [],
  );
  return (
    <Dialog
      open={open}
      onOpenChange={(nextOpen) => {
        if (settings.saving) return;
        onOpenChange(nextOpen);
        if (!nextOpen && !draft.repository) settings.onCancel?.();
      }}
    >
      <DialogContent className="max-h-[85vh] w-[calc(100%-2rem)] min-w-0 overflow-y-auto p-8 sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{draft.repository ? "Change repository" : "Choose repository"}</DialogTitle>
          <DialogDescription>Choose a repository with write access.</DialogDescription>
        </DialogHeader>
        <div className="flex min-w-0 flex-col gap-6">
          <div className="space-y-2">
            <Label htmlFor="sync-provider">Provider</Label>
            <Select
              value={settings.provider ?? draft.provider}
              disabled={settings.disabled}
              onValueChange={(provider: "github" | "bitbucket") => {
                model.setDraft((current) => ({ ...current, provider, repositoryId: "", repository: "", branch: "" }));
              }}
            >
              <SelectTrigger id="sync-provider">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="github">GitHub</SelectItem>
                <SelectItem value="bitbucket">Bitbucket</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <RepositoryPicker
            host={settings.provider ?? factoryConfigurationSourceProvider(settings.source?.source)}
            repos={repositoryNames}
            selectedRepo={selected?.fullName ?? draft.repository}
            listClassName="max-h-96 min-h-72"
            disabled={settings.disabled}
            onSelect={(repository) => {
              model.selectRepository(repository);
              onOpenChange(false);
            }}
          />
          <RepositoryAccessFooter
            organizationId={settings.organizationId}
            bitbucket={(settings.provider ?? draft.provider) === "bitbucket"}
            disabled={settings.disabled}
          />
          {repositoryRecoveryIsNeeded(settings, selectedRepositoryUnavailable) ? (
            <GitHubRepositoryAvailability {...settings} selectedRepositoryUnavailable={selectedRepositoryUnavailable} />
          ) : null}
        </div>
      </DialogContent>
    </Dialog>
  );
}

function GitHubSyncBranchField({
  settings,
  model,
}: {
  settings: SourceFormProps;
  model: ReturnType<typeof useGitHubSyncSourceDraft>;
}) {
  const { draft, setDraft, selected } = model;
  const branches = useQuery({
    queryKey: [
      "factory-configuration-branches",
      settings.organizationId,
      settings.factoryId,
      draft.provider,
      selected?.externalId ?? selected?.repositoryId,
    ],
    queryFn: async () => {
      const response = await factoriesListFactoryConfigurationSourceBranches(
        withOrganizationHeader({
          organizationId: settings.organizationId,
          path: { factoryId: settings.factoryId },
          query: { repositoryId: selected?.repositoryId, provider: draft.provider, repository: selected?.fullName },
        }),
      );
      return response.data?.branches ?? [];
    },
    enabled: !settings.disabled && Boolean(sourceRepositoryId(draft.provider, selected)),
    retry: false,
  });
  return (
    <div className="min-w-0 space-y-2">
      <Label htmlFor="github-sync-branch">Branch</Label>
      <BranchPicker
        id="github-sync-branch"
        branch={draft.branch}
        choices={repositoryBranchChoices(branches.data ?? [], draft.branch)}
        loading={branches.isLoading}
        disabled={settings.disabled || !selected}
        allowCustomBranch
        onChange={(branch) => setDraft((current) => ({ ...current, branch }))}
      />
      {branches.isError ? (
        <p role="alert" className="text-[12px] text-destructive">
          {getApiErrorMessage(branches.error, "Could not load branches. Enter a branch name or try again.")}
        </p>
      ) : null}
    </div>
  );
}

function GitHubRepositoryAvailability(
  props: Pick<
    SourceFormProps,
    | "repositoriesLoading"
    | "repositoriesUnavailable"
    | "repositoriesError"
    | "refreshingRepositories"
    | "connectionsHref"
    | "canUpdate"
    | "onRefreshRepositories"
  > & { selectedRepositoryUnavailable: boolean },
) {
  return (
    <>
      {props.repositoriesLoading ? <p role="status">Loading repositories...</p> : null}
      <div className="space-y-2 text-[12px]">
        {props.repositoriesUnavailable || props.selectedRepositoryUnavailable ? (
          <p>
            {props.selectedRepositoryUnavailable
              ? "The selected repository is unavailable."
              : "Repositories are unavailable."}{" "}
            Check your connection or refresh the list.
          </p>
        ) : null}
        {props.repositoriesError ? (
          <p role="alert" className="text-destructive">
            {props.repositoriesError}
          </p>
        ) : null}
        <div className="flex flex-wrap items-center gap-3">
          <Link href={props.connectionsHref} className="underline">
            Manage connections
          </Link>
          <LoadingButton
            type="button"
            variant="outline"
            size="sm"
            loading={props.refreshingRepositories}
            disabled={!props.canUpdate || props.refreshingRepositories}
            onClick={props.onRefreshRepositories}
          >
            Refresh repositories
          </LoadingButton>
        </div>
      </div>
    </>
  );
}

function GitHubSyncManifestPathField(props: {
  value: string;
  disabled: boolean;
  savedFileUrl?: string;
  onChange: (path: string) => void;
}) {
  return (
    <div className="space-y-2">
      <Label htmlFor="github-sync-path">Factory YAML path</Label>
      <div className="relative">
        <Input
          id="github-sync-path"
          value={props.value}
          onChange={(event) => props.onChange(event.target.value)}
          disabled={props.disabled}
          className={props.savedFileUrl ? "pr-9" : undefined}
          required
        />
        {props.savedFileUrl ? (
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                asChild
                variant="ghost"
                size="icon-xs"
                className="absolute top-1/2 right-0.5 -translate-y-1/2 rounded-md text-muted-foreground"
              >
                <a href={props.savedFileUrl} target="_blank" rel="noreferrer" aria-label="View YAML file in a new tab">
                  <ExternalLink className="size-4" aria-hidden />
                </a>
              </Button>
            </TooltipTrigger>
            <TooltipContent>View YAML file</TooltipContent>
          </Tooltip>
        ) : null}
      </div>
      <p className="text-[12px] text-muted-foreground">
        Path from the repository root, for example .superplane/main.yml.
      </p>
    </div>
  );
}
