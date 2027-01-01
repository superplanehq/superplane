import { useState } from "react";
import { Clock3, GitBranch, GitMerge, GitPullRequest, GitPullRequestClosed, Info, Layers, Percent } from "lucide-react";
import type { FactoriesFactoryMetricVelocityPeriod, FactoriesFactoryMetricVelocityPrs } from "@/api-client";
import { Badge } from "@/components/ui/badge";
import { HoverCard, HoverCardContent, HoverCardTrigger } from "@/components/ui/hover-card";
import { Checkbox } from "@/components/ui/checkbox";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import { factoryVCSProvider } from "@/pages/home/factories";
import { useOptionalFactoriesLayout } from "../../layout/factoriesLayoutContext";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { VelocityActivityChart, type PRSource } from "./VelocityActivityChart";
import { formatCount, formatRate, mergeDuration } from "./metricsReport";

const origins = ["workspace", "imported"] as const;
const sourceNames = { created: "Created", imported: "Imported", github: "GitHub only", bitbucket: "Bitbucket only" };

const deliveryRows = [
  { key: "total", label: "Total PRs", icon: Layers, format: formatCount },
  { key: "open", label: "Open", icon: GitPullRequest, format: formatCount },
  { key: "merged", label: "Merged", icon: GitMerge, format: formatCount },
  { key: "closed", label: "Closed", icon: GitPullRequestClosed, format: formatCount },
  { key: "mergeRate", label: "Merge rate", icon: Percent, format: formatRate },
  {
    key: "duration",
    label: "Median time to merge",
    icon: Clock3,
    format: mergeDuration,
  },
] as const;
const panel = cn(factoryCardClassName, "min-w-0 px-4 pt-4 pb-3 sm:px-5");

type DeliveryProps = { current: FactoriesFactoryMetricVelocityPeriod };

function deliveryTotals(group?: FactoriesFactoryMetricVelocityPrs) {
  const { open = 0, merged = 0, closed = 0 } = group?.status ?? {};
  const total = open + merged + closed;
  return {
    total,
    open,
    merged,
    closed,
    mergeRate: total ? merged / total : null,
    duration: group?.timedMerges ? (group.medianMergeMinutes ?? 0) : null,
  };
}

const storageKey = "sp:metrics:velocity:pr-sources";
const defaultSources = { created: true, imported: false, github: true, bitbucket: true };

function readSources(): Record<PRSource, boolean> {
  try {
    const stored = window.localStorage.getItem(storageKey);
    if (!stored) return defaultSources;
    const selection = JSON.parse(stored);
    const sources = { ...defaultSources };
    for (const source of Object.keys(sources) as PRSource[]) {
      if (typeof selection?.[source] === "boolean") sources[source] = selection[source];
    }
    return sources;
  } catch {
    // Use the defaults if storage is blocked or the saved JSON is invalid.
  }
  return defaultSources;
}

function usePRSources() {
  const [sources, setSources] = useState(readSources);
  function change(source: PRSource, checked: boolean) {
    const next = { ...sources, [source]: checked };
    setSources(next);
    try {
      window.localStorage.setItem(storageKey, JSON.stringify(next));
    } catch {
      // Keep the selection in memory when storage is unavailable.
    }
  }
  return { sources, change };
}

function RepositoryCount({ repositories }: { repositories: string[] }) {
  const [open, setOpen] = useState(false);
  const count = repositories.length;
  if (!count) return null;

  return (
    <HoverCard open={open} onOpenChange={setOpen} openDelay={150} closeDelay={100}>
      <HoverCardTrigger asChild>
        <Badge
          asChild
          variant="outline"
          className="ml-1 gap-1.5 text-muted-foreground hover:bg-muted hover:text-foreground"
        >
          <button
            type="button"
            aria-expanded={open}
            aria-description={repositories.join(", ")}
            onClick={() => setOpen(true)}
            onTouchStart={() => setOpen(true)}
          >
            <GitBranch aria-hidden />
            {count} {count === 1 ? "repo" : "repos"}
          </button>
        </Badge>
      </HoverCardTrigger>
      <HoverCardContent align="start" sideOffset={6} className="w-fit max-w-80 p-3">
        <p className="mb-2 text-xs font-medium text-muted-foreground">Included repositories</p>
        <ul className="max-h-56 space-y-1.5 overflow-y-auto text-[13px]">
          {repositories.map((repository) => (
            <li key={repository} className="flex items-center gap-2">
              <GitBranch aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
              <span className="break-all">{repository}</span>
            </li>
          ))}
        </ul>
      </HoverCardContent>
    </HoverCard>
  );
}

function PullRequestTrend({ current }: DeliveryProps) {
  const provider = factoryVCSProvider(useOptionalFactoriesLayout()?.factory?.onboarding?.vcsProvider);
  const host = provider === "bitbucket" ? "Bitbucket" : "GitHub";
  const { sources, change } = usePRSources();
  const repositories = current.repositories ?? [];
  const available: PRSource[] = ["created", "imported"];
  if (repositories.length) available.push(provider);
  const incomplete = sources[provider] && current.repositoryMergesIncomplete;
  return (
    <section className={panel} aria-label="PR activity">
      <div className="flex min-h-6 flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-1.5">
          <h2 className="text-sm font-semibold">PR activity</h2>
          <Tooltip>
            <TooltipTrigger asChild>
              <button type="button" aria-label="About PR activity" className="cursor-help text-muted-foreground">
                <Info className="size-3.5" />
              </button>
            </TooltipTrigger>
            <TooltipContent className="max-w-64 space-y-1.5">
              <p>Each PR shows its status at the end of the period, grouped by the day SuperPlane first tracked it.</p>
              {repositories.length > 0 && <p>{host}-only PRs appear on their merge date.</p>}
              <p>The median includes only PRs that SuperPlane tracked before they merged.</p>
            </TooltipContent>
          </Tooltip>
          <RepositoryCount repositories={repositories} />
        </div>
        <fieldset className="flex flex-wrap items-center gap-4 text-xs text-muted-foreground">
          <legend className="sr-only">PR sources</legend>
          {available.map((source) => (
            <label key={source} className="flex cursor-pointer items-center gap-1.5 hover:text-foreground">
              <Checkbox
                className="size-3.5 focus-visible:ring-2 focus-visible:ring-ring"
                checked={sources[source]}
                onChange={(event) => change(source, event.target.checked)}
              />
              {sourceNames[source]}
            </label>
          ))}
        </fieldset>
      </div>
      {incomplete && (
        <p role="status" className="mt-3 text-xs text-muted-foreground">
          {host} merge history is incomplete for this period.
        </p>
      )}
      <VelocityActivityChart current={current} sources={sources} provider={provider} />
    </section>
  );
}

function PullRequestDelivery({ current }: DeliveryProps) {
  const totals = { workspace: deliveryTotals(current.workspace), imported: deliveryTotals(current.imported) };
  return (
    <section className={cn(panel, "flex flex-col")}>
      <div className="flex h-6 items-center gap-1.5">
        <h2 className="text-sm font-semibold">PR delivery</h2>
        <Tooltip>
          <TooltipTrigger asChild>
            <button type="button" aria-label="About PR delivery" className="cursor-help text-muted-foreground">
              <Info className="size-3.5" />
            </button>
          </TooltipTrigger>
          <TooltipContent className="max-w-64 space-y-1.5">
            <p>PRs that SuperPlane first tracked in this period. Status at the end of the period.</p>
            <p>Created PRs link to existing tasks. Imported PRs create new tasks.</p>
            <p>Time to merge starts when tracking begins.</p>
          </TooltipContent>
        </Tooltip>
      </div>
      <table className="mt-2 w-full flex-1 text-right text-[13px] tabular-nums" aria-label="PR delivery">
        <thead className="text-xs text-muted-foreground">
          <tr className="[&>th]:py-2 [&>th]:font-medium">
            <th scope="col" className="text-left">
              Metric
            </th>
            {origins.map((origin) => (
              <th key={origin} scope="col" className="pl-2">
                {origin === "workspace" ? sourceNames.created : sourceNames.imported}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {deliveryRows.map(({ key, label, icon: Icon, format }) => (
            <tr key={key} className="border-t border-border">
              <th scope="row" className="py-1.5 text-left font-normal">
                <span className="flex items-center gap-2">
                  <Icon className="size-4 shrink-0 text-muted-foreground" />
                  {label}
                </span>
              </th>
              {origins.map((origin) => {
                const value = totals[origin][key];
                return (
                  <td key={origin} className="pl-2 font-medium whitespace-nowrap">
                    {value === null ? "—" : format(value)}
                  </td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  );
}

export function VelocityDelivery({ current }: DeliveryProps) {
  return (
    <div className={cn("grid gap-4", current.hasTaskActivity && "lg:grid-cols-[minmax(0,2fr)_minmax(340px,1fr)]")}>
      <PullRequestTrend current={current} />
      {current.hasTaskActivity && <PullRequestDelivery current={current} />}
    </div>
  );
}
