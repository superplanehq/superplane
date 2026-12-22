import type { FactoriesFactoryConfigurationSource, FactoriesFactoryConfigurationSourceSnapshot } from "@/api-client";

export type FactoryConfigurationSourceState = FactoriesFactoryConfigurationSource & {
  unresolvedFailure?: FactoriesFactoryConfigurationSource;
};

export function factoryConfigurationFailure(source?: FactoryConfigurationSourceState) {
  if (!source?.enabled) return undefined;
  if (source.diagnosticAttempt) {
    const attempt = source.diagnosticAttempt;
    return {
      ...source,
      source: attempt.source,
      latestAttempt: attempt,
      attemptedCommit: attempt.commit,
      diagnostics: attempt.diagnostics,
    };
  }
  if (source.status === "failed") return source;
  if (source.unresolvedFailure) return source.unresolvedFailure;
  // The server retains diagnostics while a retry is pending, including after reload.
  if (source.diagnostics?.length) return source;
  return undefined;
}

export function factoryConfigurationWebhookError(source?: FactoryConfigurationSourceState): string | undefined {
  if (!source?.enabled || source.webhookStatus === "ready") return undefined;
  if (source.webhookError) return source.webhookError;
  if (source.webhookStatus === "failed") return "SuperPlane could not set up automatic sync.";
  return undefined;
}

export function factoryConfigurationWebhookStatus(source?: FactoryConfigurationSourceState): string {
  if (!source?.enabled) return "disabled";
  return source.webhookStatus || "missing";
}

export function factoryConfigurationSourceFileUrl(
  source?: FactoriesFactoryConfigurationSourceSnapshot,
  commit?: string,
): string | undefined {
  if (!source?.repository || !source.manifestPath || !(commit || source.branch)) return undefined;
  const repository = source.repository.split("/").map(encodeURIComponent).join("/");
  const path = source.manifestPath.split("/").map(encodeURIComponent).join("/");
  const revision = encodeURIComponent(commit || source.branch || "");
  return source.provider === "bitbucket"
    ? `https://bitbucket.org/${repository}/src/${revision}/${path}`
    : `https://github.com/${repository}/blob/${revision}/${path}`;
}

export function factoryConfigurationCommitUrl(source?: FactoriesFactoryConfigurationSourceSnapshot, commit?: string) {
  if (!source?.repository || !commit) return undefined;
  const repository = source.repository.split("/").map(encodeURIComponent).join("/");
  return source.provider === "bitbucket"
    ? `https://bitbucket.org/${repository}/commits/${encodeURIComponent(commit)}`
    : `https://github.com/${repository}/commit/${encodeURIComponent(commit)}`;
}

export function factoryConfigurationFolderUrl(
  source?: FactoriesFactoryConfigurationSourceSnapshot,
): string | undefined {
  if (!source?.repository || !source.branch) return undefined;
  const repository = source.repository.split("/").map(encodeURIComponent).join("/");
  const branch = encodeURIComponent(source.branch);
  return factoryConfigurationSourceProvider(source) === "bitbucket"
    ? `https://bitbucket.org/${repository}/src/${branch}/.superplane/`
    : `https://github.com/${repository}/tree/${branch}/.superplane`;
}

export function factoryConfigurationSourceProvider(
  source?: FactoriesFactoryConfigurationSourceSnapshot,
): "github" | "bitbucket" {
  return source?.provider === "bitbucket" ? "bitbucket" : "github";
}

export function factoryConfigurationSourceProviderName(source?: FactoriesFactoryConfigurationSourceSnapshot): string {
  return factoryConfigurationSourceProvider(source) === "bitbucket" ? "Bitbucket" : "GitHub";
}
