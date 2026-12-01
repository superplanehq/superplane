import { ChevronRight, Search } from "lucide-react";
import { useSearchParams } from "react-router";
import type { FactoriesFactoryStageRun } from "@/api-client";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useFactoryStageRunHistory } from "@/hooks/useFactoryStageRuns";
import { useOptionalFactoriesLayout } from "../../layout/factoriesLayoutContext";
import { useStageRuns } from "./stageRunsContext";
import { StageRunStatus } from "./StageRunPresentation";
import { AutomationSparkle } from "./StageRunSymbols";
import {
  STAGE_RUN_STATUSES,
  stageRunActor,
  stageRunDuration,
  stageRunTime,
  stageRunStageName,
} from "../../lib/stageRunPresentation";

export function StageRunHistory({ stageKey }: { stageKey: string }) {
  const board = useStageRuns()!;
  const [params, setParams] = useSearchParams();
  const status = params.get("stageRunStatus") || "all";
  const automationId = params.get("stageRunAutomation") || "all";
  const search = params.get("stageRunSearch") || "";
  const query = useFactoryStageRunHistory(board.organizationId, board.factoryId, {
    stageKey,
    lineId: board.lineId,
    status,
    automationId: automationId === "all" ? undefined : automationId,
    search,
  });
  const runs = query.data?.pages.flatMap((page) => page?.runs ?? []) ?? [];
  const { automations = [], totalCount = 0 } = query.data?.pages[0] ?? {};
  const hasFilters = Boolean(search || status !== "all" || automationId !== "all");
  const setFilter = (key: string, value: string) =>
    setParams(
      (current) => {
        const next = new URLSearchParams(current);
        next.set(key, value);
        return next;
      },
      { replace: true },
    );
  const stageName = stageRunStageName(board.stages, stageKey);
  return (
    <>
      <StageHistoryBreadcrumb stageName={stageName} />
      <h2 className="mt-[15px] mb-[14px] text-[26px] font-semibold leading-[35px] tracking-[-0.035em]">Run history</h2>
      <StageHistoryFilters
        automationId={automationId}
        status={status}
        search={search}
        automations={automations}
        setFilter={setFilter}
      />
      <div className="mt-[14px] min-h-56 overflow-x-auto">
        <table
          className="stage-run-history-table w-full min-w-[50rem] text-left text-sm"
          aria-label={`${stageName} runs`}
        >
          <thead className="bg-muted/50 text-muted-foreground">
            <tr>
              {["Automation", "Trigger", "Started", "Run status", "Task outcome", "Duration"].map((label) => (
                <th key={label} scope="col" className="px-3 py-2 font-medium">
                  {label}
                </th>
              ))}
              <th scope="col" className="w-8">
                <span className="sr-only">Run details</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {runs.map((run) => (
              <StageHistoryRow key={run.run?.id} run={run} />
            ))}
          </tbody>
        </table>
        <StageHistoryState
          pending={query.isPending}
          error={query.isError}
          count={runs.length}
          hasFilters={hasFilters}
          retry={() => void query.refetch()}
          clear={() => board.openHistory(stageKey)}
        />
      </div>
      {query.hasNextPage && (
        <Button variant="ghost" disabled={query.isFetchingNextPage} onClick={() => void query.fetchNextPage()}>
          {query.isFetchingNextPage ? "Loading more runs…" : "Load more runs"}
        </Button>
      )}
      <StageHistoryFooter count={totalCount} />
    </>
  );
}

function StageHistoryFooter({ count }: { count: number }) {
  return (
    <p className="pt-3 text-xs text-muted-foreground">
      {count} {count === 1 ? "run" : "runs"} · All times local
    </p>
  );
}

function StageHistoryBreadcrumb({ stageName }: { stageName: string }) {
  const factoryName = useOptionalFactoriesLayout()?.factory?.name;
  return (
    <p className="flex items-center gap-2 text-sm text-muted-foreground">
      <AutomationSparkle className="size-3.5" aria-hidden />
      {factoryName ? `${factoryName} / ${stageName}` : stageName}
    </p>
  );
}

function StageHistoryRow({ run }: { run: FactoriesFactoryStageRun }) {
  const board = useStageRuns()!;
  const tasks = run.createdTasks ?? [];
  const date = run.run?.createdAt;
  const previousDay = date && new Date(date).toDateString() !== new Date(board.now).toDateString();
  const timestamp = previousDay ? new Date(date).toLocaleString() : stageRunTime(date, true);
  return (
    <tr
      className="cursor-pointer border-b border-border hover:bg-muted/30"
      onClick={(event) => {
        if (event.target instanceof Element && event.target.closest("button,a")) return;
        if (run.run?.id) board.openRun(run.run.id);
      }}
    >
      <td className="px-3 py-3">
        <Button
          variant="link"
          className="h-auto max-w-52 truncate p-0 text-sm font-normal text-foreground"
          onClick={() => run.run?.id && board.openRun(run.run.id)}
        >
          {run.automationName}
        </Button>
      </td>
      <td className="px-3 py-3 text-muted-foreground">{stageRunActor(run, board.userId)}</td>
      <td
        className="whitespace-nowrap px-3 py-3 tabular-nums text-muted-foreground"
        title={date ? new Date(date).toLocaleString() : undefined}
      >
        {timestamp}
      </td>
      <td className="px-3 py-3">
        <StageRunStatus status={run.status} />
      </td>
      <td className="px-3 py-3">
        {tasks.length ? (
          <Button
            variant="link"
            className="h-auto p-0 text-sm font-normal text-[var(--stage-run-blue)]"
            onClick={() => (tasks.length === 1 ? board.openTask(tasks[0]) : run.run?.id && board.openRun(run.run.id))}
          >
            {tasks.length === 1 ? "Open created task ↗" : `View ${tasks.length} tasks ↗`}
          </Button>
        ) : (
          <span className="text-muted-foreground">
            {run.run?.state !== "STATE_FINISHED"
              ? "—"
              : run.taskOutcome === "no-task"
                ? "No task created"
                : "Unavailable"}
          </span>
        )}
      </td>
      <td className="whitespace-nowrap px-3 py-3 tabular-nums text-muted-foreground">
        {stageRunDuration(run, board.now)}
      </td>
      <td className="pr-3 text-muted-foreground">
        <ChevronRight className="size-3" aria-hidden />
      </td>
    </tr>
  );
}

function StageHistoryFilters({
  automationId,
  status,
  search,
  automations,
  setFilter,
}: {
  automationId: string;
  status: string;
  search: string;
  automations: Array<{ id?: string; name?: string }>;
  setFilter: (key: string, value: string) => void;
}) {
  return (
    <div className="flex flex-wrap items-center gap-2">
      <Select value={automationId} onValueChange={(value) => setFilter("stageRunAutomation", value)}>
        <SelectTrigger aria-label="Filter by automation" className="h-8 w-auto min-w-32 gap-1 rounded-md text-sm">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="all">All automations</SelectItem>
          {automations.map(
            (automation) =>
              automation.id && (
                <SelectItem key={automation.id} value={automation.id}>
                  {automation.name}
                </SelectItem>
              ),
          )}
        </SelectContent>
      </Select>
      <Select value={status} onValueChange={(value) => setFilter("stageRunStatus", value)}>
        <SelectTrigger aria-label="Filter by run status" className="h-8 w-auto min-w-28 gap-1 rounded-md text-sm">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="all">All statuses</SelectItem>
          <SelectItem value="active">Active runs</SelectItem>
          {Object.entries(STAGE_RUN_STATUSES)
            .filter(([value]) => value !== "unknown")
            .map(([value, label]) => (
              <SelectItem key={value} value={value}>
                {label}
              </SelectItem>
            ))}
        </SelectContent>
      </Select>
      <div className="relative ml-auto w-full sm:w-40">
        <Label htmlFor="stage-run-search" className="sr-only">
          Search runs
        </Label>
        <Search className="pointer-events-none absolute left-2 top-2 size-4 text-muted-foreground" aria-hidden />
        <Input
          id="stage-run-search"
          placeholder="Search runs"
          value={search}
          onChange={(event) => setFilter("stageRunSearch", event.target.value)}
          className="h-8 rounded-md border-transparent bg-transparent pl-8 text-sm shadow-none focus-visible:border-ring"
        />
      </div>
    </div>
  );
}

function StageHistoryState({
  pending,
  error,
  count,
  hasFilters,
  retry,
  clear,
}: {
  pending: boolean;
  error: boolean;
  count: number;
  hasFilters: boolean;
  retry: () => void;
  clear: () => void;
}) {
  if (pending)
    return (
      <p role="status" className="py-12 text-center text-sm text-muted-foreground">
        Loading run history…
      </p>
    );
  if (error)
    return (
      <div role="alert" className="space-y-2 py-6 text-center text-sm">
        <p>Run history could not be refreshed.</p>
        <Button variant="outline" size="sm" onClick={retry}>
          Try again
        </Button>
      </div>
    );
  if (count) return null;
  return (
    <div className="space-y-2 py-12 text-center text-sm text-muted-foreground">
      <p>
        {hasFilters
          ? "No matching runs. Try different filters."
          : "No runs yet. Runs appear when a stage automation starts."}
      </p>
      {hasFilters && (
        <Button variant="ghost" size="sm" onClick={clear}>
          Clear filters
        </Button>
      )}
    </div>
  );
}
