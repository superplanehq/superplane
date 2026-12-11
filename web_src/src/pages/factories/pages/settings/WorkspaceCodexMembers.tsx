import { useQuery } from "@tanstack/react-query";
import { factoriesListFactoryCodexUsage, type FactoriesCodexMemberUsage } from "@/api-client";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { CodexQuotaRemaining, CodexQuotaWindow } from "./CodexQuotaWindow";
import { CodexCreditsRemaining } from "./CodexCreditsRemaining";
import { WorkspaceSubscriptionMembers, type WorkspaceSubscriptionMemberProps } from "./WorkspaceSubscriptionMembers";

export function WorkspaceCodexMembers(props: WorkspaceSubscriptionMemberProps) {
  const { organizationId, factoryId } = props;
  const query = useQuery({
    queryKey: ["factories", organizationId, factoryId, "codex-usage"],
    queryFn: async ({ signal }) => {
      const response = await factoriesListFactoryCodexUsage(
        withOrganizationHeader({ organizationId, path: { factoryId }, signal }),
      );
      if (!response.data) throw new Error("Could not load connected ChatGPT members.");
      return response.data.members ?? [];
    },
  });
  return (
    <WorkspaceSubscriptionMembers
      {...props}
      provider="codex"
      query={query}
      members={query.data ?? []}
      renderUsage={(member) => <UsageSummary limits={member.limits} />}
      renderDetails={(member) => <CodexUsageDetails limits={member.limits ?? []} />}
    />
  );
}

function CodexUsageDetails({ limits }: { limits: NonNullable<FactoriesCodexMemberUsage["limits"]> }) {
  return limits.length > 0 ? (
    limits.map((limit, index) => (
      <div key={limit.limitId ?? index} className="px-2 py-1.5 text-sm">
        <p className="font-medium">
          {limit.limitName || limit.limitId || "Codex"}
          {limit.planType ? ` · ${limit.planType}` : ""}
        </p>
        <div className="mt-2 space-y-3 text-muted-foreground">
          {limit.primary ? <CodexQuotaWindow window={limit.primary} label="Primary window" /> : null}
          {limit.secondary ? <CodexQuotaWindow window={limit.secondary} label="Secondary window" /> : null}
          {limit.credits || limit.individualLimit ? (
            <CodexCreditsRemaining credits={limit.credits} individualLimit={limit.individualLimit} />
          ) : null}
          {!limit.primary && !limit.secondary && !limit.credits && !limit.individualLimit ? (
            <p>Usage unavailable</p>
          ) : null}
        </div>
      </div>
    ))
  ) : (
    <p className="px-2 py-1.5 text-sm text-muted-foreground">Usage unavailable</p>
  );
}

function UsageSummary({ limits }: { limits: FactoriesCodexMemberUsage["limits"] }) {
  const windows = (limits ?? [])
    .flatMap((limit, index) => [
      limit.primary
        ? { key: `${limit.limitId ?? index}-primary`, window: limit.primary, label: "Primary window" }
        : null,
      limit.secondary
        ? { key: `${limit.limitId ?? index}-secondary`, window: limit.secondary, label: "Secondary window" }
        : null,
    ])
    .filter((item) => item !== null);
  const balances = (limits ?? []).flatMap((limit, index) =>
    limit.credits || limit.individualLimit ? [{ key: `${limit.limitId ?? index}-credits`, limit }] : [],
  );
  const rowCount = windows.length + balances.length;
  if (rowCount === 0) return <p className="text-sm text-muted-foreground">Usage unavailable</p>;

  return (
    <div className={`flex flex-col justify-center ${rowCount > 1 ? "gap-2" : "min-h-10"}`}>
      {windows.map((item) => (
        <CodexQuotaRemaining key={item.key} window={item.window} label={item.label} />
      ))}
      {balances.map((balance) => (
        <CodexCreditsRemaining
          key={balance.key}
          credits={balance.limit.credits}
          individualLimit={balance.limit.individualLimit}
          showResetTime={false}
        />
      ))}
    </div>
  );
}
