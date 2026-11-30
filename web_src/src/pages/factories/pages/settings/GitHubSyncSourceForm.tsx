import type { FactoriesFactoryConfigurationSourceSnapshot, MeVcsProviderRepository } from "@/api-client";
import { Link } from "@/components/Link/link";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { LoadingButton } from "@/components/ui/loading-button";
import { useEffect, useState } from "react";

import { RepositoryPicker } from "../onboarding/onboardingSteps";
import type { GitHubSyncSelection, GitHubSyncSettingsProps } from "./githubSyncSettingsTypes";
import { RepositoryBranchField } from "./WorkspaceRepositoryFields";

type SourceFormProps = Pick<
  GitHubSyncSettingsProps,
  | "source"
  | "organizationId"
  | "repositories"
  | "repositoriesLoading"
  | "repositoriesUnavailable"
  | "onRefreshRepositories"
  | "connectionsHref"
  | "canUpdate"
  | "saving"
> & {
  disabled: boolean;
  onCancel?: () => void;
  onSave: (selection: GitHubSyncSelection) => Promise<void>;
};

function sourceConnectionId(
  source: FactoriesFactoryConfigurationSourceSnapshot | undefined,
  repository: MeVcsProviderRepository | undefined,
): string {
  if (!source || !repository?.installationId) return "";
  if (repository.installationId !== source.installationId) return "";
  return source.integrationId ?? "";
}

function useGitHubSyncSourceDraft(props: SourceFormProps) {
  const savedRepository = props.source?.source?.repository ?? "";
  const savedBranch = props.source?.source?.branch ?? "";
  const savedPath = props.source?.source?.manifestPath || ".superplane/main.yml";
  const [draft, setDraft] = useState({ repository: savedRepository, branch: savedBranch, manifestPath: savedPath });
  useEffect(() => {
    setDraft({ repository: savedRepository, branch: savedBranch, manifestPath: savedPath });
  }, [savedRepository, savedBranch, savedPath]);
  const selected = props.repositories.find((candidate) => candidate.fullName === draft.repository);
  const selectRepository = (repository: string) => {
    const branch = props.repositories.find((candidate) => candidate.fullName === repository)?.defaultBranch ?? "";
    setDraft((current) => ({ ...current, repository, branch }));
  };
  return { draft, setDraft, selected, selectRepository };
}

function sourceDraftIsValid(model: ReturnType<typeof useGitHubSyncSourceDraft>, disabled: boolean): boolean {
  if (disabled || !model.selected?.repositoryId) return false;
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
        <GitHubRepositoryAvailability {...props} />
        <GitHubSyncRepositoryFields settings={props} model={model} />
        <GitHubSyncManifestPathField
          value={draft.manifestPath}
          disabled={props.disabled}
          onChange={(manifestPath) => setDraft((current) => ({ ...current, manifestPath }))}
        />
        <p className="text-[12px] text-muted-foreground">
          Sync replaces the workspace configuration and turns off manual editing. If sync fails, the current
          configuration stays.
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
  const integrationId = sourceConnectionId(settings.source?.source, selected);
  return (
    <>
      <RepositoryPicker
        host="github"
        repos={repositoryNames}
        selectedRepo={draft.repository}
        disabled={settings.disabled}
        onSelect={model.selectRepository}
      />
      <RepositoryBranchField
        id="github-sync-branch"
        label="Branch"
        organizationId={settings.organizationId}
        integrationId={integrationId}
        repository={draft.repository}
        branch={draft.branch}
        defaultBranch={selected?.defaultBranch ?? ""}
        disabled={settings.disabled || !selected}
        onChange={(branch) => setDraft((current) => ({ ...current, branch }))}
      />
    </>
  );
}

function GitHubRepositoryAvailability(
  props: Pick<
    SourceFormProps,
    "repositoriesLoading" | "repositoriesUnavailable" | "connectionsHref" | "canUpdate" | "onRefreshRepositories"
  >,
) {
  return (
    <>
      {props.repositoriesLoading ? <p role="status">Loading repositories...</p> : null}
      {props.repositoriesUnavailable ? (
        <div className="space-y-2 text-[12px]">
          <p>GitHub repositories are unavailable. Check your connection or refresh the list.</p>
          <div className="flex flex-wrap items-center gap-3">
            <Link href={props.connectionsHref} className="underline">
              Manage connections
            </Link>
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={!props.canUpdate}
              onClick={props.onRefreshRepositories}
            >
              Refresh repositories
            </Button>
          </div>
        </div>
      ) : null}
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
