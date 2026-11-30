import type { FactoryConfigurationSourceState } from "../lib/factoryConfigurationSource";
import { Link } from "@/components/Link/link";
import { Button } from "@/components/ui/button";
import { WorkspaceWarning } from "./WorkspaceWarning";

export function FactoryConfigurationSyncError({
  source,
  settingsUrl,
}: {
  source?: FactoryConfigurationSourceState;
  settingsUrl: string;
}) {
  if (!source?.enabled || (source.status !== "failed" && !source.unresolvedFailure)) return null;
  return (
    <div className="shrink-0 p-3">
      <WorkspaceWarning
        title="GitHub configuration sync failed"
        description={
          source.successfulAt
            ? "This workspace retains its last applied configuration."
            : "No sync has succeeded. This workspace retains its existing configuration."
        }
      >
        <div className="mt-4 flex flex-wrap items-center gap-2">
          <Button asChild size="sm" variant="outline">
            <Link href={settingsUrl}>View sync errors</Link>
          </Button>
        </div>
      </WorkspaceWarning>
    </div>
  );
}
