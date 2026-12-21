import { useMemo } from "react";

import { useIntegration, useIntegrationResources } from "@/hooks/useIntegrations";
import { githubHostFromIntegration } from "@/lib/githubHost";

import { useGitHubOnboarding } from "../onboarding/useGitHubOnboarding";
import type { VcsHostId } from "../onboarding/onboardingFixtures";

type RepositoryWorkspace = {
  onboarding?: {
    vcsIntegrationId?: string;
    vcsProvider?: string;
    appRepositoryId?: string;
    backlogRepositoryId?: string;
  } | null;
};

type NamedResource = {
  name?: string | null;
  id?: string | null;
};

type CatalogRepository = {
  fullName?: string | null;
};

/**
 * The API serializes int64 repository IDs as strings with EmitUnpopulated,
 * so an unset ID arrives as "0", which is truthy in JavaScript. Enterprise
 * workspaces can also store IDs, so check the connection before using the catalog.
 */
function hasCatalogRepositoryId(id: string | null | undefined): boolean {
  return Boolean(id && id !== "0");
}

function workspaceRepositoryHost(factory: RepositoryWorkspace | null | undefined): {
  integrationId: string;
  bitbucket: boolean;
  host: VcsHostId;
} {
  const onboarding = factory?.onboarding;
  const bitbucket = onboarding?.vcsProvider === "bitbucket";
  return {
    integrationId: onboarding?.vcsIntegrationId ?? "",
    bitbucket,
    host: bitbucket ? "bitbucket" : "github",
  };
}

function workspaceUsesCatalogRepository(factory: RepositoryWorkspace | null | undefined): boolean {
  const onboarding = factory?.onboarding;
  return hasCatalogRepositoryId(onboarding?.appRepositoryId) || hasCatalogRepositoryId(onboarding?.backlogRepositoryId);
}

function canGrantRepositoryAccess(
  bitbucket: boolean,
  isPublicGitHub: boolean,
  integration: ReturnType<typeof useIntegration>["data"],
) {
  return bitbucket || (isPublicGitHub && integration?.spec?.configuration?.privateApp !== true);
}

function catalogRepositoryNames(repositories: CatalogRepository[] | undefined): string[] {
  return (repositories ?? []).map((repository) => repository.fullName ?? "");
}

function integrationRepositoryNames(resources: NamedResource[] | undefined): string[] {
  return (resources ?? []).map((resource) => resource.name ?? resource.id ?? "");
}

function sortedRepositoryNames(names: string[]): string[] {
  return names
    .filter((repository): repository is string => Boolean(repository))
    .sort((left, right) => left.localeCompare(right));
}

/** Repositories the workspace can choose, the same list as workspace repository settings. */
export function useWorkspaceRepositoryChoices(organizationId: string, factory: RepositoryWorkspace | null | undefined) {
  const { integrationId, bitbucket, host } = workspaceRepositoryHost(factory);
  const integration = useIntegration(organizationId, bitbucket ? "" : integrationId);
  const resources = useIntegrationResources(organizationId, integrationId, "repository");
  const githubOnboarding = useGitHubOnboarding(organizationId, { poll: false });
  const hasCatalogRepository = workspaceUsesCatalogRepository(factory);
  const integrationUnresolved = Boolean(
    !bitbucket && integrationId && hasCatalogRepository && !integration.data?.metadata?.integrationName,
  );
  const isPublicGitHub =
    integration.data?.metadata?.integrationName === "github" && !githubHostFromIntegration(integration.data);
  const usesCatalogRepository = isPublicGitHub && hasCatalogRepository;
  const catalogRepositories = isPublicGitHub ? githubOnboarding.data?.repositories : undefined;
  const repositories = useMemo(() => {
    if (integrationUnresolved) return [];
    const names = usesCatalogRepository
      ? catalogRepositoryNames(catalogRepositories)
      : integrationRepositoryNames(resources.data);
    return sortedRepositoryNames(names);
  }, [catalogRepositories, integrationUnresolved, resources.data, usesCatalogRepository]);
  const repositoryQuery = integrationUnresolved ? integration : usesCatalogRepository ? githubOnboarding : resources;
  const { isLoading, isError } = repositoryListStatus(integrationUnresolved, repositoryQuery, repositories.length);

  return {
    host,
    bitbucket,
    integrationId,
    repositories,
    isLoading,
    isError,
    catalogRepositories,
    usesCatalogRepository,
    canGrantAccess: canGrantRepositoryAccess(bitbucket, isPublicGitHub, integration.data),
    retryRepositories: () => void repositoryQuery.refetch(),
  };
}

function repositoryListStatus(
  integrationUnresolved: boolean,
  query: { isPending: boolean; isError: boolean; isFetching: boolean },
  count: number,
) {
  if (count > 0) return { isLoading: false, isError: false };
  const isError = integrationUnresolved ? !query.isPending : query.isError;
  return { isLoading: query.isPending || (isError && query.isFetching), isError };
}
