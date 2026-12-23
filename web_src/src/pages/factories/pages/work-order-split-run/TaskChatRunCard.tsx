import { ChevronRight, CircleCheck, CircleSlash, CircleX, Play } from "lucide-react";

import type { FactoriesTaskChatMessage } from "@/api-client";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

import { taskChatFullTime, taskChatShortTime } from "./taskChatTime";
import { taskChatRunCard, type TaskChatRunCard, type TaskChatRunStarter } from "./taskChatModel";

type RunHref = (runId: string, canvasId: string) => string | null;

/** One run event as a compact line in the timeline: what happened, who started it, and when. */
/**
 * One run as a compact line in the timeline: its latest state, who started
 * it, and when. A failed run shows why. The entry updates in place as the
 * run moves on.
 */
export function TaskChatRunEvent({
  message,
  start = message,
  active,
  runHref,
  onOpenRun,
  onRetry,
}: {
  message: FactoriesTaskChatMessage;
  start?: FactoriesTaskChatMessage;
  active: boolean;
  runHref?: RunHref;
  onOpenRun?: (runId: string) => boolean;
  /** Asks the assistant to run the automation again. Set only when the user can start runs. */
  onRetry?: (run: TaskChatRetryRun) => void;
}) {
  const card = taskChatRunCard(message);
  if (!card) return null;
  const startCard = taskChatRunCard(start) ?? card;
  const { openRun, href } = runTarget(card, runHref, onOpenRun);
  const hasDetails = card.checks.length > 0 || card.artifacts.length > 0 || Boolean(href) || Boolean(openRun);
  const meta = [starterLabel(startCard.startedBy), taskChatShortTime(start.createdAt)].filter(Boolean).join(" · ");
  const line = (
    <span className="flex min-w-0 items-start gap-2">
      <RunEventIcon card={card} active={active} />
      <span className="min-w-0 flex-1">
        <span className="font-medium text-foreground">{runEventTitle(message, card)}</span>
        {meta ? (
          <span className="text-muted-foreground" title={taskChatFullTime(start.createdAt)}>
            {" "}
            · {meta}
          </span>
        ) : null}
        <RunFailure card={card} onRetry={onRetry} />
      </span>
      {hasDetails ? (
        <ChevronRight
          className="mt-0.5 size-3.5 shrink-0 text-muted-foreground transition-transform group-open:rotate-90"
          aria-hidden
        />
      ) : null}
    </span>
  );
  return (
    <div
      className="flex min-w-0 items-center gap-2 text-xs [overflow-wrap:anywhere]"
      data-testid="task-chat-run-event"
      data-state={card.state}
    >
      <span className="h-px w-3 shrink-0 bg-border" aria-hidden />
      <div className="min-w-0 flex-1 rounded-md bg-muted/60 px-2.5 py-1.5">
        {hasDetails ? (
          <details className="group">
            <summary className="cursor-pointer list-none [&::-webkit-details-marker]:hidden">{line}</summary>
            <RunDetails card={card} href={href} onOpenRun={openRun} />
          </details>
        ) : (
          line
        )}
      </div>
      <span className="h-px w-3 shrink-0 bg-border" aria-hidden />
    </div>
  );
}

/** Where "Open the run" goes: inside the task when it can show runs, else the run page. */
function runTarget(card: TaskChatRunCard, runHref?: RunHref, onOpenRun?: (runId: string) => boolean) {
  if (!card.runId) return { openRun: undefined, href: null };
  const href = card.canvasId && runHref ? runHref(card.runId, card.canvasId) : null;
  if (!onOpenRun) return { openRun: undefined, href };
  // The task shows only the runs it tracks. Any other run opens its run page.
  const openRun = () => {
    if (!onOpenRun(card.runId) && href) window.location.assign(href);
  };
  return { openRun, href: null };
}

/** The failed run to repeat. The run id names the exact automation, even after a rename. */
export type TaskChatRetryRun = { automationName: string; runId: string };

function RunFailure({ card, onRetry }: { card: TaskChatRunCard; onRetry?: (run: TaskChatRetryRun) => void }) {
  if (!card.failed) return null;
  const retry =
    onRetry && card.automationName && card.runId
      ? () => onRetry({ automationName: card.automationName, runId: card.runId })
      : undefined;
  if (!card.failureReason && !retry) return null;
  return (
    <span className="mt-0.5 flex flex-wrap items-baseline gap-x-2" data-testid="task-chat-run-failure">
      {card.failureReason ? <span className="text-red-700 dark:text-red-400">{card.failureReason}</span> : null}
      {retry ? (
        <Button
          type="button"
          variant="link"
          className="h-auto rounded-none p-0 text-[length:inherit] font-medium text-foreground underline"
          onClick={(event) => {
            // The entry header toggles the details. The retry must not.
            event.preventDefault();
            event.stopPropagation();
            retry();
          }}
        >
          Run it again
        </Button>
      ) : null}
    </span>
  );
}

function RunEventIcon({ card, active }: { card: TaskChatRunCard; active: boolean }) {
  const base = "mt-0.5 size-3.5 shrink-0";
  if (active) return <Play className={cn(base, "animate-pulse text-sky-600")} aria-hidden />;
  if (card.failed) return <CircleX className={cn(base, "text-red-600")} aria-hidden />;
  if (card.state === "cancelled") return <CircleSlash className={cn(base, "text-muted-foreground")} aria-hidden />;
  if (card.state === "finished") return <CircleCheck className={cn(base, "text-emerald-600")} aria-hidden />;
  return <Play className={cn(base, "text-muted-foreground")} aria-hidden />;
}

function RunDetails({ card, href, onOpenRun }: { card: TaskChatRunCard; href: string | null; onOpenRun?: () => void }) {
  return (
    <div className="mt-2 space-y-2 border-t pt-2 pl-5.5 text-foreground">
      {card.checks.length > 0 ? (
        <ul aria-label="Checks">
          {card.checks.map((check) => (
            <li key={check.name}>
              {check.name}
              {check.level ? ` (${check.level})` : ""}
            </li>
          ))}
        </ul>
      ) : null}
      {card.artifacts.length > 0 ? (
        <ul aria-label="Artifact versions">
          {card.artifacts.map((artifact) => (
            <li key={`${artifact.name}-${artifact.version}`}>
              {artifact.name}
              {artifact.version ? ` version ${artifact.version}` : ""}
            </li>
          ))}
        </ul>
      ) : null}
      {onOpenRun ? (
        <Button
          type="button"
          variant="link"
          className="h-auto rounded-none p-0 text-[length:inherit] font-normal text-inherit underline"
          onClick={onOpenRun}
        >
          Open the run
        </Button>
      ) : href ? (
        <a href={href} className="underline">
          Open the run
        </a>
      ) : null}
    </div>
  );
}

function runEventTitle(message: FactoriesTaskChatMessage, card: TaskChatRunCard): string {
  const name = card.automationName;
  if (!name) return message.text || "Run update";
  const where = card.stage && card.stage !== name ? ` in ${card.stage}` : "";
  const after = card.durationSeconds > 0 ? ` after ${formatDuration(card.durationSeconds)}` : "";
  if (card.failed) return `${name}${where} failed${after}`;
  switch (card.state) {
    case "finished":
      return `${name}${where} finished${after}`;
    case "cancelled":
      return `${name}${where} was cancelled${after}`;
    case "running":
      return `${name}${where} is running`;
    default:
      return `${name} started${where}`;
  }
}

function starterLabel(starter: TaskChatRunStarter): string {
  switch (starter.kind) {
    case "user":
      return starter.name ? `by ${starter.name}` : "by a person";
    case "chat":
      return starter.name ? `by the chat for ${starter.name}` : "by the chat";
    case "trigger":
      return triggerLabel(starter.trigger);
    default:
      return "";
  }
}

function triggerLabel(trigger: string): string {
  switch (trigger) {
    case "Webhook":
      return "by an external event";
    case "Scheduled":
      return "on a schedule";
    case "Manual":
      return "manually";
    default:
      return "automatically";
  }
}

function formatDuration(seconds: number): string {
  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes}m ${seconds % 60}s`;
  return `${Math.floor(minutes / 60)}h ${minutes % 60}m`;
}
