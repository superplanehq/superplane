import type { FactoryConfigurationSourceState } from "../lib/factoryConfigurationSource";
import { Link } from "@/components/Link/link";

export function FactoryConfigurationSyncError({
  source,
  settingsUrl,
}: {
  source?: FactoryConfigurationSourceState;
  settingsUrl: string;
}) {
  if (!source?.enabled || (source.status !== "failed" && !source.unresolvedFailure)) return null;
  return (
    <div role="alert" className="shrink-0 border-b border-destructive/30 bg-destructive/10 px-4 py-3 text-sm">
      <p className="font-medium">GitHub configuration sync failed</p>
      <p>
        {source.successfulAt
          ? "This workspace retains its last applied configuration."
          : "No sync has succeeded. This workspace retains its existing configuration."}
      </p>
      <Link href={settingsUrl}>View sync errors and recovery controls</Link>
    </div>
  );
}
