import type { FactoriesTaskChatMessage } from "@/api-client";

import { taskChatRunCard, taskChatRunFailed, type TaskChatRunCard } from "./taskChatModel";

type RunHref = (runId: string, canvasId: string) => string | null;

export function TaskChatRunGroup({ messages, runHref }: { messages: FactoriesTaskChatMessage[]; runHref?: RunHref }) {
  const only = messages.length === 1 ? taskChatRunCard(messages[0]) : null;
  if (messages.length === 1 && only?.runId) {
    return <RunCard message={messages[0]} card={only} runHref={runHref} />;
  }
  const failed = messages.some((message) => taskChatRunFailed(message));
  return (
    <details className="rounded-md border px-3 py-2 text-sm">
      <summary>
        {messages.length} run{messages.length === 1 ? "" : "s"} finished
        {failed ? ", including a failure" : ""}
      </summary>
      <ul className="mt-2 space-y-2">
        {messages.map((message) => {
          const card = taskChatRunCard(message);
          if (!card) return <li key={message.id}>{message.text}</li>;
          return (
            <li key={message.id}>
              <RunBody message={message} card={card} runHref={runHref} />
            </li>
          );
        })}
      </ul>
    </details>
  );
}

function RunCard({
  message,
  card,
  runHref,
}: {
  message: FactoriesTaskChatMessage;
  card: TaskChatRunCard;
  runHref?: RunHref;
}) {
  return (
    <details className="rounded-md border px-3 py-2 text-sm" open={card.active}>
      <summary>{runTitle(message, card)}</summary>
      <RunBody message={message} card={card} runHref={runHref} />
    </details>
  );
}

function RunBody({
  message,
  card,
  runHref,
}: {
  message: FactoriesTaskChatMessage;
  card: TaskChatRunCard;
  runHref?: RunHref;
}) {
  const href = card.runId && card.canvasId && runHref ? runHref(card.runId, card.canvasId) : null;
  const activity = card.activity.length > 0 ? card.activity : ["The run is in progress."];
  return (
    <div className="mt-2 space-y-2">
      {card.active ? (
        <div>
          <p className="text-xs text-muted-foreground">Live activity</p>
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
      {!card.runId ? <p>{message.text}</p> : null}
      {href ? (
        <a href={href} className="text-xs underline">
          Open the run
        </a>
      ) : null}
    </div>
  );
}

function runTitle(message: FactoriesTaskChatMessage, card: TaskChatRunCard): string {
  if (card.active) {
    const name = card.automationName || "This automation";
    return card.stage ? `${name} is running in ${card.stage}` : `${name} is running`;
  }
  if (card.failed) return message.text || "The run failed";
  return message.text || "The run finished";
}
