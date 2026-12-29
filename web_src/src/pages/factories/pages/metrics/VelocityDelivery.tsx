import { useId, useState } from "react";
import { Clock3, GitBranch, GitMerge, GitPullRequest, GitPullRequestClosed, Info, Layers, Percent } from "lucide-react";
import { Bar, BarChart, CartesianGrid, XAxis, YAxis, useIsTooltipActive } from "recharts";
import type { FactoriesFactoryMetricVelocityPeriod, FactoriesFactoryMetricVelocityPrs } from "@/api-client";
import { formatCompactDuration } from "@/lib/duration";
import { Badge } from "@/components/ui/badge";
import { HoverCard, HoverCardContent, HoverCardTrigger } from "@/components/ui/hover-card";
import { Checkbox } from "@/components/ui/checkbox";
import { ChartContainer, ChartTooltip, ChartTooltipContent } from "@/components/ui/chart";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { dateLabel, formatCount, formatRate } from "./metricsReport";

const origins = ["workspace", "imported"] as const;
const sourceNames = { created: "Created", imported: "Imported", github: "GitHub only" };
type PRSource = keyof typeof sourceNames;

function GitHubIndicator() {
  return (
    <span
      aria-hidden
      className="size-2.5 rounded-xs border border-emerald-400 bg-[repeating-linear-gradient(135deg,transparent_0_2px,var(--color-emerald-400)_2px_3px)]"
    />
  );
}

const series = {
  github: { label: "GitHub only", color: "var(--color-emerald-400)", icon: GitHubIndicator },
  workspace: { label: "SuperPlane", color: "var(--color-emerald-500)" },
};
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
    format: (minutes: number) => formatCompactDuration(minutes * 60_000) || "<1m",
  },
] as const;
const panel = cn(factoryCardClassName, "min-w-0 px-4 pt-4 pb-3 sm:px-5");

function prCount(count: number) {
  return `${formatCount(count)} ${count === 1 ? "PR" : "PRs"}`;
}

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
const defaultSources = { created: true, imported: false, github: true };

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

function MergeBars({ github, workspace }: { github: boolean; workspace: boolean }) {
  const id = useId();
  const active = useIsTooltipActive();
  const bar = {
    stackId: "prs",
    maxBarSize: 44,
    isAnimationActive: false,
    opacity: active ? 0.35 : 1,
    activeBar: { opacity: 1 },
    className: "motion-safe:transition-opacity",
  };
  return (
    <>
      <defs>
        <pattern id={id} patternUnits="userSpaceOnUse" width={5} height={5} patternTransform="rotate(45)">
          <rect width={5} height={5} fill={series.github.color} fillOpacity={0.18} />
          <line x1={0} x2={0} y1={0} y2={5} stroke={series.github.color} strokeWidth={2} />
        </pattern>
      </defs>
      {github && <Bar {...bar} dataKey="github" fill={`url(#${id})`} stroke={series.github.color} />}
      {workspace && <Bar {...bar} dataKey="workspace" fill={series.workspace.color} />}
    </>
  );
}

function mergeCounts(current: FactoriesFactoryMetricVelocityPeriod, sources: Record<PRSource, boolean>) {
  const workspace = sources.created || sources.imported;
  const github = sources.github && Boolean(current.repositories?.length);
  const days = (current.days ?? []).map((day) => ({
    date: day.date,
    workspace: (sources.created ? (day.createdMerges ?? 0) : 0) + (sources.imported ? (day.importedMerges ?? 0) : 0),
    github: github ? (day.otherMerges ?? 0) : 0,
  }));
  const tracked = days.reduce((sum, day) => sum + day.workspace, 0);
  const other = days.reduce((sum, day) => sum + day.github, 0);
  return { workspace, github, days, tracked, other, total: tracked + other };
}

function PullRequestTrend({ current }: DeliveryProps) {
  const { sources, change } = usePRSources();
  const repositories = current.repositories ?? [];
  const available: PRSource[] = ["created", "imported"];
  if (repositories.length) available.push("github");
  const incomplete = sources.github && current.repositoryMergesIncomplete;
  const { workspace, github, days, tracked, other, total } = mergeCounts(current, sources);
  return (
    <section className={panel} aria-label="PRs merged">
      <div className="flex min-h-6 flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-1.5">
          <h2 className="text-sm font-semibold">PRs merged</h2>
          <Tooltip>
            <TooltipTrigger asChild>
              <button type="button" aria-label="About PRs merged" className="cursor-help text-muted-foreground">
                <Info className="size-3.5" />
              </button>
            </TooltipTrigger>
            <TooltipContent className="max-w-64">
              PRs by merge date, including PRs opened before this period.
              {repositories.length > 0 && " GitHub only counts PRs without a task in this workspace."}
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
          GitHub merge history is incomplete for this period.
        </p>
      )}
      {total > 0 && (
        <div className="mt-3 flex flex-wrap items-center gap-x-4 gap-y-1.5 text-xs tabular-nums text-muted-foreground">
          <span className="font-medium text-foreground">{prCount(total)}</span>
          {workspace && (
            <span className="inline-flex items-center gap-1.5">
              <span aria-hidden className="size-2.5 rounded-xs bg-emerald-500" />
              {series.workspace.label}
              <strong className="font-medium text-foreground">{formatCount(tracked)}</strong>
            </span>
          )}
          {github && (
            <span className="inline-flex items-center gap-1.5">
              <GitHubIndicator />
              {series.github.label}
              <strong className="font-medium text-foreground">{formatCount(other)}</strong>
            </span>
          )}
        </div>
      )}
      {total === 0 ? (
        <p className="mt-4 grid h-[185px] place-items-center text-sm text-muted-foreground">
          {workspace || github ? "No recorded merges for the selected sources." : "Select a source to show PRs."}
        </p>
      ) : (
        <ChartContainer config={series} className="mt-4 h-[185px] w-full aspect-auto">
          <BarChart
            key={github ? "with-github" : "tasks"}
            data={days}
            margin={{ top: 6, right: 8, left: 0, bottom: 0 }}
            barCategoryGap="16%"
          >
            <CartesianGrid vertical={false} strokeDasharray="3 4" />
            <XAxis
              dataKey="date"
              tickFormatter={(day) => dateLabel(day)}
              tickLine={false}
              axisLine={false}
              tickMargin={10}
              minTickGap={22}
              height={32}
              interval="preserveStartEnd"
            />
            <YAxis allowDecimals={false} tickLine={false} axisLine={false} width="auto" tickMargin={9} />
            <ChartTooltip
              cursor={{ fill: "var(--muted)", fillOpacity: 0.35 }}
              content={
                <ChartTooltipContent
                  labelFormatter={(day, items) => {
                    const count = items.reduce((sum, item) => sum + Number(item.value), 0);
                    return `${dateLabel(String(day), true)} · ${prCount(count)}`;
                  }}
                />
              }
            />
            <MergeBars workspace={workspace} github={github} />
          </BarChart>
        </ChartContainer>
      )}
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
