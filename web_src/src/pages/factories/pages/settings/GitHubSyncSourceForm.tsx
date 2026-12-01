import { factoriesListFactoryConfigurationSourceBranches } from "@/api-client";
import { useQuery } from "@tanstack/react-query";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { repositoryBranchChoices } from "@/lib/repositoryBranchChoices";
import { getApiErrorMessage } from "@/lib/errors";
import { Link } from "@/components/Link/link";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { LoadingButton } from "@/components/ui/loading-button";
import { useEffect, useState } from "react";

import { RepositoryPicker } from "../onboarding/onboardingSteps";
import type { GitHubSyncSelection, GitHubSyncSettingsProps } from "./githubSyncSettingsTypes";
import { BranchPicker } from "./BranchPicker";

type SourceFormProps = Pick<
  GitHubSyncSettingsProps,
  | "source"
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
  const savedRepositoryId = props.source?.source?.repositoryId ?? "";
  const savedBranch = props.source?.source?.branch ?? "";
  const savedPath = props.source?.source?.manifestPath || ".superplane/main.yml";
  const saved = {
    repositoryId: savedRepositoryId,
    repository: savedRepository,
    branch: savedBranch,
    manifestPath: savedPath,
  };
  const savedVersion = JSON.stringify(saved);
  const [baseline, setBaseline] = useState(savedVersion);
  const [draft, setDraft] = useState(saved);
  const dirty = JSON.stringify(draft) !== baseline;
  const sourceChanged = savedVersion !== baseline;
  useEffect(() => {
    if (dirty || !sourceChanged) return;
    setDraft({
      repositoryId: savedRepositoryId,
      repository: savedRepository,
      branch: savedBranch,
      manifestPath: savedPath,
    });
    setBaseline(savedVersion);
  }, [dirty, sourceChanged, savedVersion, savedRepositoryId, savedRepository, savedBranch, savedPath]);
  const selected = props.repositories.find((candidate) =>
    draft.repositoryId ? candidate.repositoryId === draft.repositoryId : candidate.fullName === draft.repository,
  );
  const selectRepository = (repository: string) => {
    const choice = props.repositories.find((candidate) => candidate.fullName === repository);
    setDraft((current) => ({
      ...current,
      repositoryId: choice?.repositoryId ?? "",
      repository,
      branch: choice?.defaultBranch ?? "",
    }));
  };
  return { draft, setDraft, selected, selectRepository, hasNewerSource: dirty && sourceChanged };
}

function sourceDraftIsValid(model: ReturnType<typeof useGitHubSyncSourceDraft>, disabled: boolean): boolean {
  if (disabled || model.hasNewerSource || !model.selected?.repositoryId) return false;
  return Boolean(model.draft.branch.trim() && model.draft.manifestPath.trim());
}

export function GitHubSyncSourceForm(props: SourceFormProps) {
  const model = useGitHubSyncSourceDraft(props);
  const { draft, setDraft, selected } = model;
  const canSave = sourceDraftIsValid(model, props.disabled);

  return (
    <div data-testid="factory-settings-github-sync-source">
      <form
        className="space-y-5"
        onSubmit={(event) => {
          event.preventDefault();
          if (!canSave) return;
          void props.onSave({
            repositoryId: Number(selected?.repositoryId),
            branch: draft.branch.trim(),
            manifestPath: draft.manifestPath.trim(),
          });
        }}
      >
        <p className="text-[12px] text-muted-foreground">Choose a GitHub repository with write access.</p>
        {model.hasNewerSource ? (
          <p role="alert" className="text-[12px] text-destructive">
            This source changed. Your draft is kept. Copy your changes, then reopen source editing before saving.
          </p>
        ) : null}
        <GitHubRepositoryAvailability {...props} />
        <GitHubSyncRepositoryFields settings={props} model={model} />
        <GitHubSyncManifestPathField
          value={draft.manifestPath}
          disabled={props.disabled}
          onChange={(manifestPath) => setDraft((current) => ({ ...current, manifestPath }))}
        />
        <p className="text-[12px] text-muted-foreground">
          Enabling sync applies this file immediately. You can still edit the workspace. A later successful sync can
          overwrite manual changes covered by YAML. Failed syncs preserve the current configuration.
        </p>
        <div className="flex gap-2">
          <LoadingButton type="submit" loading={props.saving} disabled={!canSave}>
            {props.source?.enabled ? "Save source" : "Enable sync"}
          </LoadingButton>
          {props.onCancel ? (
            <Button type="button" variant="outline" disabled={props.saving} onClick={props.onCancel}>
              Cancel
            </Button>
          ) : null}
        </div>
      </form>
    </div>
  );
}

function GitHubSyncRepositoryFields({
  settings,
  model,
}: {
  settings: SourceFormProps;
  model: ReturnType<typeof useGitHubSyncSourceDraft>;
}) {
  const { draft, setDraft, selected } = model;
  const repositoryNames = settings.repositories.flatMap((candidate) =>
    candidate.fullName ? [candidate.fullName] : [],
  );
  const branches = useQuery({
    queryKey: ["factory-configuration-branches", settings.organizationId, settings.factoryId, selected?.repositoryId],
    queryFn: async () => {
      const response = await factoriesListFactoryConfigurationSourceBranches(
        withOrganizationHeader({
          organizationId: settings.organizationId,
          path: { factoryId: settings.factoryId },
          query: { repositoryId: selected?.repositoryId },
        }),
      );
      return response.data?.branches ?? [];
    },
    enabled: !settings.disabled && Boolean(selected?.repositoryId),
    retry: false,
  });
  return (
    <>
      <RepositoryPicker
        host="github"
        repos={repositoryNames}
        selectedRepo={selected?.fullName ?? draft.repository}
        disabled={settings.disabled}
        onSelect={model.selectRepository}
      />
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
    </>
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
  >,
) {
  return (
    <>
      {props.repositoriesLoading ? <p role="status">Loading repositories...</p> : null}
      <div className="space-y-2 text-[12px]">
        {props.repositoriesUnavailable ? (
          <p>GitHub repositories are unavailable. Check your connection or refresh the list.</p>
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

function GitHubSyncManifestPathField(props: { value: string; disabled: boolean; onChange: (path: string) => void }) {
  return (
    <div className="space-y-2">
      <Label htmlFor="github-sync-path">Factory YAML path</Label>
      <Input
        id="github-sync-path"
        value={props.value}
        onChange={(event) => props.onChange(event.target.value)}
        disabled={props.disabled}
        required
      />
      <p className="text-[12px] text-muted-foreground">
        Path from the repository root, for example .superplane/main.yml.
      </p>
    </div>
  );
}
