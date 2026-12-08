import type { FactoriesTaskChat, FactoriesTaskChatMessage } from "@/api-client";
import { Button } from "@/components/ui/button";

import { TaskChatRunGroup } from "./TaskChatRunCard";
import {
  groupTaskChatMessages,
  taskChatActionCard,
  taskChatQuestionCard,
  type TaskChatTranscriptItem,
} from "./taskChatModel";

type TaskChatTranscriptProps = {
  chat: FactoriesTaskChat | null;
  canUpdate: boolean;
  busy?: boolean;
  onAnswer: (messageId: string, option: string, questionIndex: number) => void;
  onConfirm: (messageId: string, choice?: string) => void;
  onReject: (messageId: string) => void;
  onUnpin: (messageId: string) => void;
  onStop?: (messageId: string) => void;
  onStopAssistant?: () => void;
  runHref?: (runId: string, canvasId: string) => string | null;
};

export function TaskChatTranscript({
  chat,
  canUpdate,
  busy = false,
  onAnswer,
  onConfirm,
  onReject,
  onUnpin,
  onStop,
  onStopAssistant,
  runHref,
}: TaskChatTranscriptProps) {
  const messages = chat?.messages ?? [];
  const items = groupTaskChatMessages(messages);
  const openQuestions = chat?.openQuestions ?? [];
  return (
    <div className="flex flex-col gap-3 px-3 py-3" role="log" aria-live="polite" data-testid="task-chat-transcript">
      {chat?.state === "running" ? (
        <div className="flex items-center gap-2" role="status">
          <p className="text-xs text-muted-foreground">The assistant is working.</p>
          {onStopAssistant ? (
            <Button type="button" size="sm" variant="outline" disabled={!canUpdate || busy} onClick={onStopAssistant}>
              Stop the assistant
            </Button>
          ) : null}
        </div>
      ) : null}
      {chat?.decisions && chat.decisions.length > 0 ? (
        <section aria-label="Pinned decisions" className="flex flex-wrap gap-2">
          <h3 className="w-full text-xs text-muted-foreground">Pinned decisions</h3>
          {chat.decisions.map((decision) => (
            <Button
              key={decision.id}
              type="button"
              size="sm"
              variant="outline"
              disabled={!canUpdate || busy || !decision.id}
              onClick={() => decision.id && onUnpin(decision.id)}
            >
              {decision.text} · Remove
            </Button>
          ))}
        </section>
      ) : null}
      {openQuestions.length > 0 ? (
        <section aria-label="Open questions" className="space-y-2">
          <h3 className="text-xs text-muted-foreground">Open questions</h3>
          {openQuestions.map((message) => (
            <MessageRow
              key={message.id}
              message={message}
              canAct={Boolean(canUpdate && chat?.actionsEnabled)}
              canAnswer={Boolean(canUpdate && !chat?.readOnly)}
              busy={busy}
              onAnswer={onAnswer}
              onConfirm={onConfirm}
              onReject={onReject}
              onStop={onStop}
            />
          ))}
        </section>
      ) : null}
      {messages.length === 0 ? (
        <p className="py-6 text-sm text-muted-foreground">No messages yet. Ask about this task.</p>
      ) : null}
      {items.map((item) => (
        <TranscriptItem
          key={itemKey(item)}
          item={item}
          canAct={Boolean(canUpdate && chat?.actionsEnabled)}
          canAnswer={Boolean(canUpdate && !chat?.readOnly)}
          busy={busy}
          onAnswer={onAnswer}
          onConfirm={onConfirm}
          onReject={onReject}
          onStop={onStop}
          runHref={runHref}
        />
      ))}
      {chat?.readOnly ? (
        <p className="text-xs text-muted-foreground">This task is archived. You can read the chat.</p>
      ) : null}
    </div>
  );
}

function TranscriptItem({
  item,
  canAct,
  canAnswer,
  busy,
  onAnswer,
  onConfirm,
  onReject,
  onStop,
  runHref,
}: {
  item: TaskChatTranscriptItem;
  canAct: boolean;
  canAnswer: boolean;
  busy: boolean;
  onAnswer: (messageId: string, option: string, questionIndex: number) => void;
  onConfirm: (messageId: string, choice?: string) => void;
  onReject: (messageId: string) => void;
  onStop?: (messageId: string) => void;
  runHref?: (runId: string, canvasId: string) => string | null;
}) {
  if (item.kind === "completed-runs") {
    return <TaskChatRunGroup messages={item.messages} runHref={runHref} />;
  }
  return (
    <MessageRow
      message={item.message}
      canAct={canAct}
      canAnswer={canAnswer}
      busy={busy}
      onAnswer={onAnswer}
      onConfirm={onConfirm}
      onReject={onReject}
      onStop={onStop}
    />
  );
}

function MessageRow({
  message,
  canAct,
  canAnswer,
  busy,
  onAnswer,
  onConfirm,
  onReject,
  onStop,
}: {
  message: FactoriesTaskChatMessage;
  canAct: boolean;
  canAnswer: boolean;
  busy: boolean;
  onAnswer: (messageId: string, option: string, questionIndex: number) => void;
  onConfirm: (messageId: string, choice?: string) => void;
  onReject: (messageId: string) => void;
  onStop?: (messageId: string) => void;
}) {
  const question = taskChatQuestionCard(message);
  const action = taskChatActionCard(message);
  return (
    <article className="rounded-md border px-3 py-2 text-sm">
      <p className="whitespace-pre-wrap">{message.text}</p>
      {message.attachments && message.attachments.length > 0 ? (
        <ul className="mt-2 flex flex-wrap gap-2">
          {message.attachments.map((file) => (
            <li key={file.id ?? file.fileId} className="text-xs text-muted-foreground">
              {file.filename || "Attachment"}
            </li>
          ))}
        </ul>
      ) : null}
      {question && question.state === "open"
        ? question.questions.map((item, index) => (
            <div key={`${item.prompt}-${index}`} className="mt-2 flex flex-wrap gap-2">
              <span className="w-full text-xs text-muted-foreground">
                {question.automationName || "Automation"}
                {item.prompt ? `: ${item.prompt}` : ""}
              </span>
              {item.answered ? (
                <span className="text-xs text-muted-foreground">Answered: {item.answered}</span>
              ) : (
                item.options.map((option) => (
                  <Button
                    key={option.label}
                    type="button"
                    size="sm"
                    variant="outline"
                    disabled={!(option.startsWork ? canAct : canAnswer) || busy}
                    onClick={() => message.id && onAnswer(message.id, option.label, index)}
                  >
                    {optionButtonLabel(option)}
                  </Button>
                ))
              )}
            </div>
          ))
        : null}
      {action ? (
        <ActionCard
          messageId={message.id ?? ""}
          action={action}
          canAct={canAct}
          busy={busy}
          onConfirm={onConfirm}
          onReject={onReject}
          onStop={onStop}
        />
      ) : null}
    </article>
  );
}

function optionButtonLabel(option: { label: string; startsWork: boolean }) {
  if (!option.startsWork || option.label.startsWith("Start ")) {
    return option.label;
  }
  return `Start ${option.label}`;
}

function ActionCard({
  messageId,
  action,
  canAct,
  busy,
  onConfirm,
  onReject,
  onStop,
}: {
  messageId: string;
  action: NonNullable<ReturnType<typeof taskChatActionCard>>;
  canAct: boolean;
  busy: boolean;
  onConfirm: (messageId: string, choice?: string) => void;
  onReject: (messageId: string) => void;
  onStop?: (messageId: string) => void;
}) {
  if (action.state === "expired")
    return <p className="mt-2 text-xs text-muted-foreground">This action expired. Ask again.</p>;
  if (action.state === "queued") {
    return <p className="mt-2 text-xs text-muted-foreground">This action is queued.</p>;
  }
  if (action.state === "running") {
    return (
      <div className="mt-2 flex flex-wrap items-center gap-2">
        <p className="text-xs text-muted-foreground">This action is running.</p>
        {onStop && action.type !== "move_task" ? (
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={!canAct || busy}
            onClick={() => onStop(messageId)}
          >
            Stop
          </Button>
        ) : null}
      </div>
    );
  }
  if (action.state === "cancelled") {
    return <p className="mt-2 text-xs text-muted-foreground">This action stopped.</p>;
  }
  if (action.state === "done" || action.state === "confirmed") {
    return <p className="mt-2 text-xs text-muted-foreground">This action is done.</p>;
  }
  if (action.state === "failed") return <p className="mt-2 text-xs text-muted-foreground">This action failed.</p>;
  if (action.state === "rejected")
    return <p className="mt-2 text-xs text-muted-foreground">This action was rejected.</p>;
  if (action.state !== "proposed" && action.state !== "queued") return null;
  const choices = action.choices.length > 0 ? action.choices : [""];
  return (
    <div className="mt-2 space-y-2">
      {action.sideEffects.map((line) => (
        <p key={line} className="text-xs text-muted-foreground">
          {line}
        </p>
      ))}
      <div className="flex flex-wrap gap-2">
        {choices.map((choice) => (
          <Button
            key={choice || "confirm"}
            type="button"
            size="sm"
            disabled={!canAct || busy}
            onClick={() => onConfirm(messageId, choice || undefined)}
          >
            {choiceLabel(choice, action.automationName || action.stageName)}
          </Button>
        ))}
        <Button
          type="button"
          size="sm"
          variant="outline"
          disabled={!canAct || busy}
          onClick={() => onReject(messageId)}
        >
          Reject
        </Button>
      </div>
    </div>
  );
}

function choiceLabel(choice: string, name: string): string {
  if (choice === "queue") return "Queue after the current run";
  if (choice === "stop_and_start") return "Stop the run and start";
  if (choice === "cancel") return "Cancel";
  return name ? `Start ${name}` : "Confirm";
}

function itemKey(item: TaskChatTranscriptItem): string {
  if (item.kind === "message") return item.message.id ?? item.message.text ?? "message";
  return item.messages.map((message) => message.id).join("-");
}
