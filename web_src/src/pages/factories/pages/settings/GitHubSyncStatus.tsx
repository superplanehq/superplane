import type { FactoriesFactoryConfigurationDiagnostic, FactoriesFactoryConfigurationSource } from "@/api-client";
import {
  factoryConfigurationSourceFileUrl,
  factoryConfigurationFailure,
  factoryConfigurationWebhookError,
  factoryConfigurationWebhookStatus,
  type FactoryConfigurationSourceState,
} from "../../lib/factoryConfigurationSource";

type SyncStatusProps = { source?: FactoryConfigurationSourceState };

export function GitHubSyncStatus({ source }: SyncStatusProps) {
  const labels: Record<string, string> = {
    disabled: "Disabled",
    pending: "Pending",
    syncing: "Syncing",
    successful: "Successful",
    failed: "Failed",
  };
  const status = source?.enabled ? (source.status ?? "pending") : "disabled";
  const failure = factoryConfigurationFailure(source);
  return (
    <div className="space-y-3">
      <p role="status" className="font-medium">
        Last YAML sync: {labels[status] ?? status}
      </p>
      <GitHubAutomaticSyncStatus source={source} />
      <SyncSourceLinks source={source} />
      {failure ? (
        <div role="alert" className="space-y-2">
          <p className="text-destructive">
            The last sync failed. The workspace keeps its current configuration, including manual changes.
          </p>
          <p>Fix the errors below, then select Sync now. To use a different file, select Edit source.</p>
        </div>
      ) : null}
      <SyncDiagnostics source={failure ?? source} />
      <details>
        <summary className="cursor-pointer text-muted-foreground">Sync details</summary>
        <div className="mt-3 space-y-3">
          <SuccessfulSyncCheck source={source} />
          <LatestAttemptedCommit source={source} />
          <SyncOutcomeNotes source={source} status={status} />
        </div>
      </details>
    </div>
  );
}

export function GitHubAutomaticSyncStatus({ source, compact = false }: SyncStatusProps & { compact?: boolean }) {
  const status = factoryConfigurationWebhookStatus(source);
  const error = factoryConfigurationWebhookError(source);
  const labels: Record<string, string> = {
    disabled: "Disabled",
    missing: "Not configured",
    pending: "Setup pending",
    provisioning: "Setup in progress",
    ready: "Ready",
    failed: "Setup failed",
  };
  return (
    <div className="space-y-1">
      <p role="status" className={error ? "text-destructive" : "text-muted-foreground"}>
        Automatic sync: {labels[status] ?? labels.missing}
      </p>
      {!compact && error ? (
        <div role="alert" className="space-y-1 text-destructive">
          <p>{error}</p>
          <p>Select Sync now to retry setup. Manual YAML sync remains available.</p>
        </div>
      ) : null}
      {!compact && status === "missing" ? (
        <p className="text-muted-foreground">Automatic sync is not configured. Select Sync now to set it up.</p>
      ) : null}
    </div>
  );
}

function SyncSourceLinks({ source }: SyncStatusProps) {
  const snapshot = source?.source;
  if (!snapshot?.repository) return null;
  const repositoryUrl = `https://github.com/${snapshot.repository}`;
  return (
    <dl className="grid gap-2 sm:grid-cols-[auto_1fr]">
      <dt className="text-muted-foreground">Repository</dt>
      <dd>
        <a href={repositoryUrl} target="_blank" rel="noreferrer" className="underline">
          {snapshot.repository}
        </a>
      </dd>
      <dt className="text-muted-foreground">Watched branch</dt>
      <dd>
        <a
          href={`${repositoryUrl}/tree/${encodeURIComponent(snapshot.branch ?? "")}`}
          target="_blank"
          rel="noreferrer"
          className="underline"
        >
          {snapshot.branch}
        </a>
      </dd>
      <dt className="text-muted-foreground">Factory YAML</dt>
      <dd>
        <a
          href={factoryConfigurationSourceFileUrl(snapshot)}
          target="_blank"
          rel="noreferrer"
          className="break-all underline"
        >
          {snapshot.manifestPath}
        </a>
      </dd>
    </dl>
  );
}

function SuccessfulSyncCheck({ source }: SyncStatusProps) {
  if (!source?.successfulCommit)
    return (
      <p className="text-muted-foreground">No successful sync yet. The workspace retains its existing configuration.</p>
    );
  const repository = source.successfulSource?.repository || source.source?.repository;
  const href = repository ? `https://github.com/${repository}/commit/${source.successfulCommit}` : undefined;
  return (
    <p>
      Last successful check:{" "}
      <a href={href} target="_blank" rel="noreferrer" className="font-mono underline">
        {source.successfulCommit.slice(0, 8)}
      </a>
      {source.successfulAt ? (
        <>
          {" "}
          · <time dateTime={source.successfulAt}>{new Date(source.successfulAt).toLocaleString()}</time>
        </>
      ) : null}
    </p>
  );
}

function LatestAttemptedCommit({ source }: SyncStatusProps) {
  if (!source) return null;
  const commit = source.latestAttempt?.commit || source.attemptedCommit;
  if (!commit) return null;
  const repository = source.latestAttempt?.source?.repository || source.source?.repository;
  const href = repository ? `https://github.com/${repository}/commit/${commit}` : undefined;
  return (
    <p>
      Latest attempted commit:{" "}
      <a href={href} target="_blank" rel="noreferrer" className="font-mono underline">
        {commit.slice(0, 8)}
      </a>
    </p>
  );
}

function SyncDiagnostics({ source }: { source?: FactoriesFactoryConfigurationSource }) {
  const diagnostics = source?.diagnostics?.length ? source.diagnostics : (source?.latestAttempt?.diagnostics ?? []);
  if (!diagnostics.length) return null;
  return (
    <ul
      aria-label="Sync diagnostics"
      tabIndex={0}
      className="max-h-60 space-y-2 overflow-y-auto rounded-md bg-muted p-3"
    >
      {diagnostics.map((diagnostic, index) => (
        <SyncDiagnostic key={index} source={source} diagnostic={diagnostic} />
      ))}
    </ul>
  );
}

function diagnosticCoordinates(diagnostic: FactoriesFactoryConfigurationDiagnostic): string {
  if (!diagnostic.line) return "";
  if (!diagnostic.column) return `:${diagnostic.line}`;
  return `:${diagnostic.line}:${diagnostic.column}`;
}

function diagnosticLocation(
  source: FactoriesFactoryConfigurationSource | undefined,
  diagnostic: FactoriesFactoryConfigurationDiagnostic,
) {
  const context = source ?? {};
  const snapshot = context.latestAttempt?.source || context.source;
  const path = diagnostic.path || snapshot?.manifestPath || "";
  const commit = context.latestAttempt?.commit || context.attemptedCommit;
  const fileUrl = commit ? factoryConfigurationSourceFileUrl({ ...snapshot, manifestPath: path }, commit) : undefined;
  const lineAnchor = diagnostic.line ? `#L${diagnostic.line}` : "";
  return {
    label: `${path}${diagnosticCoordinates(diagnostic)}`,
    href: fileUrl ? `${fileUrl}${lineAnchor}` : undefined,
  };
}

function SyncDiagnostic({
  source,
  diagnostic,
}: {
  source?: FactoriesFactoryConfigurationSource;
  diagnostic: FactoriesFactoryConfigurationDiagnostic;
}) {
  const location = diagnosticLocation(source, diagnostic);
  return (
    <li>
      <p className="font-mono text-[12px]">
        {location.href ? (
          <a className="underline" target="_blank" rel="noreferrer" href={location.href}>
            {location.label}
          </a>
        ) : (
          location.label
        )}
        {diagnostic.field && diagnostic.field !== "$" ? ` · ${diagnostic.field}` : ""}
      </p>
      <p className="whitespace-pre-wrap break-words">{diagnostic.message}</p>
    </li>
  );
}

function SyncOutcomeNotes({ source, status }: SyncStatusProps & { status: string }) {
  const noConfigurationChanges =
    status === "successful" && source?.latestAttempt?.outcome === "successful" && !source.latestAttempt.changes?.length;
  return (
    <>
      {noConfigurationChanges ? <p>No configuration changes were needed.</p> : null}
      {status === "successful" ? (
        <p className="text-muted-foreground">
          The last checked commit succeeded. Select Sync now to check the source again. New pushes trigger a check when
          automatic sync is ready.
        </p>
      ) : null}
      {source?.enabled ? (
        <p className="text-muted-foreground">
          Configuration can apply before external provisioning finishes. Check automation provisioning errors if setup
          remains incomplete.
        </p>
      ) : null}
    </>
  );
}
