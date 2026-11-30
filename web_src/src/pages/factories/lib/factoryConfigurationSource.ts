import type { FactoriesFactoryConfigurationSource, FactoriesFactoryConfigurationSourceSnapshot } from "@/api-client";

export type FactoryConfigurationSourceState = FactoriesFactoryConfigurationSource & {
  unresolvedFailure?: FactoriesFactoryConfigurationSource;
};

export function factoryConfigurationSourceFileUrl(
  source?: FactoriesFactoryConfigurationSourceSnapshot,
  commit?: string,
): string | undefined {
  if (!source?.repository || !source.manifestPath || !(commit || source.branch)) return undefined;
  const repository = source.repository.split("/").map(encodeURIComponent).join("/");
  const path = source.manifestPath.split("/").map(encodeURIComponent).join("/");
  return `https://github.com/${repository}/blob/${encodeURIComponent(commit || source.branch || "")}/${path}`;
}
