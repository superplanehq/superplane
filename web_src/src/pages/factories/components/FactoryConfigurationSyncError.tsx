import { factoryConfigurationFailure, type FactoryConfigurationSourceState } from "../lib/factoryConfigurationSource";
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
  const failure = factoryConfigurationFailure(source);
  if (!failure) return null;
  const diagnostic = failure.diagnostics?.[0];
  return (
    <div className="shrink-0 p-3">
      <WorkspaceWarning
        title="GitHub configuration sync failed"
        description="The failed attempt did not change this workspace. You can continue editing."
      >
        {diagnostic ? (
          <p className="mt-2 break-words text-sm text-muted-foreground">
            {diagnostic.path}: {diagnostic.message}
          </p>
        ) : null}
        <div className="mt-4 flex flex-wrap items-center gap-2">
          <Button asChild size="sm" variant="outline">
            <Link href={settingsUrl}>View sync errors</Link>
          </Button>
        </div>
      </WorkspaceWarning>
    </div>
  );
}
