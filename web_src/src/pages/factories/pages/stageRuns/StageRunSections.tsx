import { Activity, ChevronDown, ChevronRight, Columns3, History, Square } from "lucide-react";
import { useContext, type ReactNode } from "react";
import type { FactoriesFactoryStageRun, FactoriesFactoryStageRunSummary } from "@/api-client";
import type { ColumnAutomationDisclosureState } from "@/hooks/useColumnAutomationCollapsePreference";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { AutomationRowContext } from "../AutomationRowContext";
import { useStageRuns } from "./stageRunsContext";
import { StageRunIcon } from "./StageRunPresentation";
import { stageRunActor, stageRunDuration, stageRunTime } from "../../lib/stageRunPresentation";

export function StageRunSections({
  stageKey,
  title,
  count,
  disclosure,
  children,
  showAutomations = true,
}: {
  stageKey: string;
  title: string;
  count: number;
  disclosure?: ColumnAutomationDisclosureState;
  children: ReactNode;
  showAutomations?: boolean;
}) {
  const board = useStageRuns();
  const editing = Boolean(useContext(AutomationRowContext).move);
  if (editing || (!board && !showAutomations)) return children;
  const summary = board?.summaries.find((stage) => stage.stageKey === stageKey);
  return (
    <div className="text-xs">
      <div className="stage-section-heading flex items-center justify-between gap-2 border-t px-3">
        {showAutomations && <StageAutomationsToggle title={title} count={count} disclosure={disclosure} />}
        {board && (
          <Button
            variant="ghost"
            size="xs"
            className="ml-auto h-7 gap-1 px-0 text-xs font-normal text-muted-foreground"
            aria-label={`${title} run history`}
            onClick={() => board.openHistory(stageKey)}
          >
            <History className="size-[13px]" aria-hidden />
            Run history
          </Button>
        )}
      </div>
      {children}
      {board?.loading && (
        <p role="status" className="px-3 py-2 text-muted-foreground">
          Loading runs…
        </p>
      )}
      {board?.error && (
        <div role="alert" className="flex items-center justify-between gap-2 px-3 py-2 text-muted-foreground">
          Could not refresh runs.
          <Button variant="link" size="xs" onClick={board.retry}>
            Try again
          </Button>
        </div>
      )}
      {!!summary?.activeCount && <StageActiveRuns stageKey={stageKey} title={title} summary={summary} />}
    </div>
  );
}

function StageActiveRuns({
  stageKey,
  title,
  summary,
}: {
  stageKey: string;
  title: string;
  summary: FactoriesFactoryStageRunSummary;
}) {
  const board = useStageRuns()!;
  const open = board.activeOpen[stageKey] ?? true;
  return (
    <section aria-label={`${title} active runs`} className="stage-active-runs border-t">
      <Button
        variant="ghost"
        className="flex h-8 w-full justify-start gap-[7px] rounded-none px-3 text-xs text-blue-700 hover:bg-transparent dark:text-blue-300 dark:hover:bg-transparent"
        aria-expanded={open}
        aria-controls={`stage-active-${stageKey}`}
        onClick={() => board.setActiveOpen(stageKey, !open)}
      >
        <ChevronDown className={cn("size-3", !open && "-rotate-90")} aria-hidden />
        <Activity className="size-3.5" aria-hidden />
        Active runs
        <span className="ml-auto h-[18px] min-w-[22px] rounded-full bg-blue-500/15 px-1.5 text-center leading-[18px] tabular-nums dark:bg-blue-400/20">
          {summary.activeCount}
        </span>
      </Button>
      <div id={`stage-active-${stageKey}`} hidden={!open}>
        {summary.runs?.map((run) => (
          <StageActiveRunRow key={run.run?.id} run={run} />
        ))}
        {(summary.activeCount ?? 0) > 3 && (
          <Button
            variant="link"
            size="xs"
            className="stage-active-view-all h-8 w-full justify-start rounded-none border-t px-8 text-xs"
            onClick={() => board.openHistory(stageKey, true)}
          >
            View all {summary.activeCount} runs →
          </Button>
        )}
      </div>
    </section>
  );
}

function StageActiveRunRow({ run }: { run: FactoriesFactoryStageRun }) {
  const board = useStageRuns()!;
  const tasks = run.createdTasks ?? [];
  const openRun = () => {
    if (run.run?.id) board.openRun(run.run.id);
  };
  return (
    <div className="stage-active-row border-t px-3 py-[5px]">
      <Button
        variant="ghost"
        className="min-h-[39px] w-full justify-start gap-[7px] rounded-none p-0 text-left font-normal hover:bg-transparent dark:hover:bg-transparent"
        aria-label={`Open ${run.automationName} run started at ${stageRunTime(run.run?.createdAt, true)}`}
        onClick={openRun}
      >
        <span className="flex size-3.5 shrink-0 items-center">
          <StageRunIcon status={run.status} />
        </span>
        <span className="min-w-0 flex-1">
          <span className="stage-active-row-title block truncate text-sm font-[550] leading-[19px]">
            {run.automationName}
          </span>
          <span className="mt-0.5 block truncate text-xs leading-4 text-muted-foreground">
            {stageRunActor(run, board.userId)} · {stageRunTime(run.run?.createdAt)}
          </span>
        </span>
        <span className="shrink-0 text-xs tabular-nums text-blue-700 dark:text-blue-300">
          {run.status === "queued" ? "Queued" : stageRunDuration(run, board.now)}
        </span>
        <ChevronRight className="size-3 shrink-0 text-muted-foreground" aria-hidden />
      </Button>
      {tasks.length > 0 && (
        <Button
          variant="link"
          size="xs"
          className="ml-5 h-auto max-w-[calc(100%-1.25rem)] justify-start gap-1.5 px-0 py-1 text-xs text-emerald-700 dark:text-emerald-300"
          onClick={() => (tasks.length === 1 ? board.openTask(tasks[0]) : openRun())}
        >
          <Square className="size-2.5 shrink-0" aria-hidden />
          <span className="truncate">
            {tasks.length === 1 ? `Open task · ${tasks[0].title}` : `View ${tasks.length} tasks`}
          </span>
        </Button>
      )}
    </div>
  );
}

export function StageTasksHeading({ count }: { count: number }) {
  return (
    <div className="stage-section-heading flex items-center gap-[7px] border-t px-3 text-xs text-muted-foreground">
      <Columns3 className="size-[13px]" aria-hidden />
      <span className="font-semibold">Tasks</span>
      <span className="ml-auto font-medium tabular-nums">{count}</span>
    </div>
  );
}

function StageAutomationsToggle({
  title,
  count,
  disclosure,
}: {
  title: string;
  count: number;
  disclosure?: ColumnAutomationDisclosureState;
}) {
  return (
    <Button
      variant="ghost"
      size="xs"
      className="h-7 min-w-0 gap-[7px] px-0 text-xs font-semibold text-muted-foreground"
      aria-label={`${disclosure?.open ? "Collapse" : "Expand"} automations for ${title}`}
      aria-expanded={disclosure?.open ?? true}
      aria-controls={disclosure?.contentId}
      disabled={count === 0}
      onClick={() => disclosure?.setOpen(!disclosure.open)}
    >
      <ChevronDown className={cn("size-3", disclosure && !disclosure.open && "-rotate-90")} aria-hidden />
      Automations <span className="font-medium tabular-nums">{count}</span>
    </Button>
  );
}
