import { useState } from "react";
import type { FactoriesFactoryConfigurationSourceSnapshot } from "@/api-client";
import { getApiErrorMessage } from "@/lib/errors";
import { factoryConfigurationSourceProvider } from "../../lib/factoryConfigurationSource";
import { useBitbucketOnboarding } from "../onboarding/useBitbucketOnboarding";
import { useGitHubOnboarding } from "../onboarding/useGitHubOnboarding";

export function useConfigurationSourceRepositories(
  organizationId: string,
  source?: FactoriesFactoryConfigurationSourceSnapshot,
) {
  const [selectedProvider, onProviderChange] = useState<"github" | "bitbucket">();
  const provider = selectedProvider ?? factoryConfigurationSourceProvider(source);
  const github = useGitHubOnboarding(organizationId, { poll: false, pollWhileSynchronizing: true });
  const bitbucket = useBitbucketOnboarding(organizationId, { poll: false });
  return {
    provider,
    onProviderChange,
    ...(provider === "bitbucket"
      ? {
          repositories: bitbucket.data?.repositories ?? [],
          repositoriesLoading: bitbucket.isPending,
          repositoriesUnavailable: bitbucket.isError || !bitbucket.data?.repositories?.length,
          refreshingRepositories: bitbucket.isFetching,
          onRefreshRepositories: () => void bitbucket.refetch(),
        }
      : githubRepositoryCatalog(github)),
  };
}

function githubRepositoryCatalog(catalog: ReturnType<typeof useGitHubOnboarding>) {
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
