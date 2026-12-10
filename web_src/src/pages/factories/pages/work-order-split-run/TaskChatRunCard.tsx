import { ChevronRight, CircleCheck, CircleSlash, CircleX, Play } from "lucide-react";

import type { FactoriesTaskChatMessage } from "@/api-client";
import { cn } from "@/lib/utils";

import { taskChatRunCard, type TaskChatRunCard, type TaskChatRunStarter } from "./taskChatModel";

type RunHref = (runId: string, canvasId: string) => string | null;

/** One run event as a compact line in the timeline: what happened, who started it, and when. */
export function TaskChatRunEvent({
  message,
  active,
  runHref,
}: {
  message: FactoriesTaskChatMessage;
  active: boolean;
  runHref?: RunHref;
}) {
  const card = taskChatRunCard(message);
  if (!card) return null;
  const href = card.runId && card.canvasId && runHref ? runHref(card.runId, card.canvasId) : null;
  const hasDetails =
    active || Boolean(card.failureReason) || card.checks.length > 0 || card.artifacts.length > 0 || Boolean(href);
  const meta = [runStarterLabel(card), eventTime(message.createdAt)].filter(Boolean).join(" · ");
  const line = (
    <span className="flex min-w-0 items-start gap-2">
      <RunEventIcon card={card} active={active} />
      <span className="min-w-0 flex-1">
        <span className="font-medium text-foreground">{runEventTitle(message, card)}</span>
        {meta ? (
          <span className="text-muted-foreground" title={fullTime(message.createdAt)}>
            {" "}
            · {meta}
          </span>
        ) : null}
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
          <details className="group" open={active}>
            <summary className="cursor-pointer list-none [&::-webkit-details-marker]:hidden">{line}</summary>
            <RunDetails card={card} active={active} href={href} />
          </details>
        ) : (
          line
        )}
      </div>
      <span className="h-px w-3 shrink-0 bg-border" aria-hidden />
    </div>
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

function RunDetails({ card, active, href }: { card: TaskChatRunCard; active: boolean; href: string | null }) {
  const activity = card.activity.length > 0 ? card.activity : ["The run is in progress."];
  return (
    <div className="mt-2 space-y-2 border-t pt-2 pl-5.5 text-foreground">
      {active ? (
        <div>
          <p className="text-muted-foreground">Live activity</p>
          <ul className="mt-1 space-y-1">
            {activity.map((line) => (
              <li key={line}>{line}</li>
            ))}
          </ul>
        </div>
      ) : null}
      {card.failureReason ? <p>Log: {card.failureReason}</p> : null}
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
      {href ? (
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

/** Says who started the run. Only start events name the starter. */
function runStarterLabel(card: TaskChatRunCard): string {
  if (card.state !== "started" && card.state !== "running") return "";
  return starterLabel(card.startedBy);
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

function eventTime(createdAt?: string): string {
  if (!createdAt) return "";
  const date = new Date(createdAt);
  if (Number.isNaN(date.getTime())) return "";
  const sameDay = date.toDateString() === new Date().toDateString();
  return sameDay
    ? date.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })
    : date.toLocaleString([], { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
}

function fullTime(createdAt?: string): string | undefined {
  if (!createdAt) return undefined;
  const date = new Date(createdAt);
  return Number.isNaN(date.getTime()) ? undefined : date.toLocaleString();
}
