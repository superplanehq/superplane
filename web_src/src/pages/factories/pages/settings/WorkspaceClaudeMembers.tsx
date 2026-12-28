import type { FactoriesClaudeUsageWindow } from "@/api-client";
import { useFactoryClaudeUsage } from "@/hooks/useFactoryClaudeUsage";
import { ClaudeQuotaRemaining, ClaudeQuotaWindow } from "./ClaudeQuotaWindow";
import { WorkspaceSubscriptionMembers, type WorkspaceSubscriptionMemberProps } from "./WorkspaceSubscriptionMembers";

export function WorkspaceClaudeMembers(props: WorkspaceSubscriptionMemberProps) {
  const query = useFactoryClaudeUsage(props.organizationId, props.factoryId);
  return (
    <WorkspaceSubscriptionMembers
      {...props}
      provider="claude"
      query={query}
      members={query.data?.members ?? []}
      renderUsage={(member) => <ClaudeUsageSummary windows={member.windows ?? []} />}
      renderDetails={(member) => <ClaudeUsageDetails windows={member.windows ?? []} />}
    />
  );
}

function ClaudeUsageSummary({ windows }: { windows: FactoriesClaudeUsageWindow[] }) {
  return windows.length === 0 ? (
    <p className="text-sm text-muted-foreground">No usage reported yet</p>
  ) : (
    <div className={`flex flex-col justify-center ${windows.length > 1 ? "gap-2" : "min-h-10"}`}>
      {windows.map((window) => (
        <ClaudeQuotaRemaining key={window.id} window={window} />
      ))}
    </div>
  );
}

function ClaudeUsageDetails({ windows }: { windows: FactoriesClaudeUsageWindow[] }) {
  return windows.length > 0 ? (
    <div className="space-y-3 px-2 py-1.5 text-sm text-muted-foreground">
      {windows.map((window) => (
        <ClaudeQuotaWindow key={window.id} window={window} />
      ))}
    </div>
  ) : (
    <p className="px-2 py-1.5 text-sm text-muted-foreground">No usage reported yet</p>
  );
}
