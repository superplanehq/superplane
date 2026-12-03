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
  return `https://github.com/${repository}/blob/${encodeURIComponent(commit || source.branch || "")}/${path}`;
}
