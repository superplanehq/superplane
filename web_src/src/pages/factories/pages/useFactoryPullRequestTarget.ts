import { useFactoriesLayout } from "../layout/factoriesLayoutContext";

export function useFactoryPullRequestTarget(lineId?: string) {
  const { factory, configurationSource } = useFactoriesLayout();
  if (!lineId) return;
  const sync = configurationSource ?? factory?.configurationSource;
  if (sync?.enabled) {
    const source = sync.source;
    if (!source || source.lineId !== lineId) return;
    return githubTarget(lineId, source.repository, source.branch, source.provider, true);
  }
  const setup = factory?.onboarding;
  return githubTarget(lineId, setup?.appRepository, setup?.defaultBranch, setup?.vcsProvider, false);
}

function githubTarget(
  lineId: string,
  repository: string | undefined,
  baseBranch: string | undefined,
  provider: string | undefined,
  synced: boolean,
) {
  if (!repository || !baseBranch || (provider && provider !== "github")) return;
  return { repository, baseBranch, lineId, synced };
}
