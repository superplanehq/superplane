import { useState } from "react";
import { Clock3, GitBranch, GitMerge, GitPullRequest, GitPullRequestClosed, Info, Layers, Percent } from "lucide-react";
import type { FactoriesFactoryMetricVelocityPeriod } from "@/api-client";
import { Badge } from "@/components/ui/badge";
import { Checkbox } from "@/components/ui/checkbox";
import { HoverCard, HoverCardContent, HoverCardTrigger } from "@/components/ui/hover-card";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { dateLabel, formatCount, formatRate } from "./metricsReport";
import {
  legacyActivity,
  mergeDuration,
  pullRequestActivity,
  type PRSource,
  type PRTotals,
} from "./pullRequestActivity";
import { VelocityActivityChart } from "./VelocityActivityChart";

type DeliveryProps = { current: FactoriesFactoryMetricVelocityPeriod };
const originNames = { created: "Created", imported: "Imported", linked: "Task-linked", github: "GitHub only" };

function originHelp(source: PRSource, legacy: boolean) {
  if (source === "github") return "The PR has no task in this workspace.";
  if (source === "linked") {
    return "Includes created and imported PRs. GitHub lists the token owner as the author when SuperPlane opens a PR.";
  }
  if (source === "created") {
    return legacy ? "The PR links to an existing task." : "SuperPlane opened the PR for an existing task.";
  }
  return legacy ? "SuperPlane created a task from the PR." : "The workspace linked an existing PR to a task.";
}

function HelpLabel({ label, help }: { label: string; help: string }) {
  return (
    <Tooltip delayDuration={250}>
      <TooltipTrigger asChild>
        <span tabIndex={0} className="cursor-help">
          {label}
        </span>
      </TooltipTrigger>
      <TooltipContent className="max-w-60">{help}</TooltipContent>
    </Tooltip>
  );
}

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

const storageKey = "sp:metrics:velocity:pr-sources";
const defaultSources = { created: true, imported: false, linked: true, github: true };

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

function usePRSources(legacy: boolean) {
  const [sources, setSources] = useState(() => (legacy ? { ...defaultSources, imported: true } : readSources()));
  function change(source: PRSource, checked: boolean) {
    const next = { ...sources, [source]: checked };
    setSources(next);
    if (legacy) return;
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

type HeaderProps = ReturnType<typeof usePRSources> & {
  available: PRSource[];
  activity: DeliveryProps["current"]["prActivity"];
};

function ActivityHeader({ available, activity, sources, change }: HeaderProps) {
  const title = activity ? "PR activity" : "PRs by status";
  return (
    <div className="flex min-h-6 flex-wrap items-center justify-between gap-2">
      <div className="flex items-center gap-1.5">
        <h2 className="text-sm font-semibold">{title}</h2>
        <Tooltip>
          <TooltipTrigger asChild>
            <button type="button" aria-label={"About " + title} className="cursor-help text-muted-foreground">
              <Info className="size-3.5" />
            </button>
          </TooltipTrigger>
          <TooltipContent className="max-w-64">
            {activity
              ? "Bars group PRs by opening date. The median uses the last seven days of merges."
              : "Grouped by date first tracked."}
            {activity?.githubAvailable && " PRs without a workspace task appear only if they merged."}
          </TooltipContent>
        </Tooltip>
        {activity && <RepositoryCount repositories={activity.repositories ?? []} />}
      </div>
      <fieldset className="flex flex-wrap items-center gap-x-4 gap-y-2 text-xs text-muted-foreground">
        <legend className="sr-only">PR sources</legend>
        {available.map((source) => (
          <Tooltip key={source} delayDuration={350}>
            <TooltipTrigger asChild>
              <label className="flex cursor-pointer items-center gap-1.5 hover:text-foreground">
                <Checkbox
                  className="size-3.5 focus-visible:ring-2 focus-visible:ring-ring"
                  checked={sources[source]}
                  onChange={(event) => change(source, event.target.checked)}
                />
                {originNames[source]}
              </label>
            </TooltipTrigger>
            <TooltipContent className="max-w-60">{originHelp(source, !activity)}</TooltipContent>
          </Tooltip>
        ))}
      </fieldset>
    </div>
  );
}

interface TableProps {
  end?: string;
  groups: Partial<Record<PRSource, PRTotals>>;
  included: PRSource[];
  legacy: boolean;
}

function PullRequestDelivery({ end, groups, included, legacy }: TableProps) {
  const help = {
    duration: legacy
      ? "Time from when SuperPlane first tracks the PR until it merges."
      : "Time from opening the PR to merging it.",
    mergeRate: "The percentage of all PRs that merged. Open PRs count toward the total.",
  };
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
          <TooltipContent className="max-w-64">
            {end && `Status as of ${dateLabel(end, true)}. `}Closed excludes merged PRs.
          </TooltipContent>
        </Tooltip>
      </div>
      <table className="mt-2 w-full flex-1 text-right text-[13px] tabular-nums" aria-label="PR delivery">
        <thead className="text-xs text-muted-foreground">
          <tr className="[&>th]:py-2 [&>th]:font-medium">
            <th scope="col" className="text-left">
              Metric
            </th>
            {included.map((origin) => (
              <th key={origin} scope="col" className="whitespace-nowrap pl-2">
                <HelpLabel label={originNames[origin]} help={originHelp(origin, legacy)} />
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
                  {key === "mergeRate" || key === "duration" ? <HelpLabel label={label} help={help[key]} /> : label}
                </span>
              </th>
              {included.map((origin) => {
                const value = groups[origin]?.[key] ?? null;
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

function deliveryReport(current: FactoriesFactoryMetricVelocityPeriod, selected: PRSource[], available: PRSource[]) {
  if (!current.prActivity) {
    const { days, total, bySource } = legacyActivity(current, selected, available);
    return { days, bySource, legacyTotal: total, included: available };
  }
  const { days, bySource } = pullRequestActivity(current, selected);
  const missing = current.prActivity.githubIncomplete && !selected.some((source) => bySource[source]?.total);
  return { days, bySource, waiting: current.prActivity.githubPending, included: missing ? [] : selected };
}

function emptyChartMessage(selection: PRSource[], waiting?: boolean, githubTotal?: number) {
  if (!selection.length) return "Select a source to show PRs.";
  if (waiting) return "Waiting for GitHub PR data.";
  if (githubTotal) return "No GitHub-only PRs merged in this period.";
  return "No PR activity to show for this period.";
}

function shouldShowTrackedPRs({ prActivity, workspace, imported }: DeliveryProps["current"]) {
  // A partial sync can include one repository but omit linked PRs from another.
  if (!prActivity?.githubIncomplete) return false;
  return [workspace, imported].some((group) => group?.status?.open || group?.status?.merged || group?.status?.closed);
}

export function VelocityDelivery({ current }: DeliveryProps) {
  const trackedOnly = shouldShowTrackedPRs(current);
  const report = trackedOnly ? { ...current, prActivity: undefined } : current;
  const available: PRSource[] = current.prActivity?.linked ? ["linked"] : ["created", "imported"];
  if (report.prActivity?.githubAvailable) available.push("github");
  return (
    <>
      {current.prActivity?.githubIncomplete && (
        <p role="status" className="text-sm text-muted-foreground">
          {trackedOnly
            ? "GitHub history is incomplete. Only PRs linked to tasks appear here."
            : "SuperPlane has not synced all GitHub PRs for this period. Counts may be incomplete."}
        </p>
      )}
      <DeliveryPanels key={report.prActivity ? "pr-activity" : "legacy"} current={report} available={available} />
    </>
  );
}

function DeliveryPanels({ current, available }: DeliveryProps & { available: PRSource[] }) {
  const legacy = !current.prActivity;
  const preference = usePRSources(legacy);
  const selected = available.filter((source) => preference.sources[source]);
  const { waiting, days, bySource, legacyTotal, included } = deliveryReport(current, selected, available);
  const hasActivity = days.some(
    ({ bar, mergeTime }) => bar.open || bar.merged || bar.closed || bar.github || mergeTime !== null,
  );
  const end = current.days?.at(-1)?.date;

  return (
    <div
      className={cn(
        "grid gap-4",
        included.length > 0 &&
          (included.length === 3
            ? "lg:grid-cols-[minmax(0,2fr)_minmax(410px,1fr)]"
            : "lg:grid-cols-[minmax(0,2fr)_minmax(340px,1fr)]"),
      )}
    >
      <section className={panel} aria-label={legacy ? "PRs by status" : "PR activity"}>
        <ActivityHeader {...preference} available={available} activity={current.prActivity} />
        {hasActivity ? (
          <VelocityActivityChart points={days} selected={selected} legacyTotal={legacyTotal} />
        ) : (
          <p className="mt-4 grid h-[220px] place-items-center text-sm text-muted-foreground">
            {emptyChartMessage(selected, waiting, bySource.github?.total)}
          </p>
        )}
      </section>
      {included.length > 0 && <PullRequestDelivery end={end} groups={bySource} included={included} legacy={legacy} />}
    </div>
  );
}
