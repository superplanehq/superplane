import type { FactoriesFactoryConfigurationSourceSnapshot } from "@/api-client";
import {
  factoryConfigurationFailure,
  factoryConfigurationSourceProviderName,
  factoryConfigurationWebhookError,
  factoryConfigurationWebhookStatus,
  type FactoryConfigurationSourceState,
} from "../lib/factoryConfigurationSource";
import { Link } from "@/components/Link/link";
import { Button } from "@/components/ui/button";
import { WorkspaceWarning } from "./WorkspaceWarning";

function selectSyncWarningSource(
  needsWebhookSetup: boolean,
  currentSource?: FactoriesFactoryConfigurationSourceSnapshot,
  failedAttemptSource?: FactoriesFactoryConfigurationSourceSnapshot,
): FactoriesFactoryConfigurationSourceSnapshot | undefined {
  if (needsWebhookSetup) return currentSource;
  return failedAttemptSource ?? currentSource;
}

export function FactoryConfigurationSyncError({
  source,
  settingsUrl,
}: {
  source?: FactoryConfigurationSourceState;
  settingsUrl: string;
}) {
  const failure = factoryConfigurationFailure(source);
  const webhookError = factoryConfigurationWebhookError(source);
  const webhookMissing = factoryConfigurationWebhookStatus(source) === "missing";
  const needsWebhookSetup = Boolean(webhookError || webhookMissing);
  if (!failure && !needsWebhookSetup) return null;
  const providerName = factoryConfigurationSourceProviderName(
    selectSyncWarningSource(needsWebhookSetup, source?.source, failure?.source),
  );
  const diagnostic = failure?.diagnostics?.[0];
  return (
    <div className="shrink-0 p-3">
      <WorkspaceWarning
        title={
          needsWebhookSetup
            ? `${providerName} automatic sync is unavailable`
            : `${providerName} configuration sync failed`
        }
        description={
          needsWebhookSetup
            ? "Select Sync now in Repository sync settings to set up automatic sync. Manual YAML sync remains available."
            : "The failed attempt did not change this workspace. You can continue editing."
        }
      >
        {webhookError ? <p className="mt-2 break-words text-sm text-muted-foreground">{webhookError}</p> : null}
        {diagnostic ? (
          <p className="mt-2 break-words text-sm text-muted-foreground">
            {diagnostic.path}: {diagnostic.message}
          </p>
        ) : null}
        <div className="mt-4 flex flex-wrap items-center gap-2">
          <Button asChild size="sm" variant="outline">
            <Link href={settingsUrl}>{needsWebhookSetup ? "Sync now" : "View sync errors"}</Link>
          </Button>
        </div>
      </WorkspaceWarning>
    </div>
  );
}
