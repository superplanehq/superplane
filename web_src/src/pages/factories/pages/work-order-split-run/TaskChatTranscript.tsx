import type { FactoriesTaskChat, FactoriesTaskChatMessage } from "@/api-client";
import { Button } from "@/components/ui/button";
import { MarkdownContent } from "@/pages/app/Markdown";

import { AnimatedThinkingState } from "./AnimatedThinkingState";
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
  const canAct = Boolean(canUpdate && chat?.actionsEnabled);
  const canAnswer = Boolean(canUpdate && !chat?.readOnly);
  return (
    <div className="flex flex-col gap-3 px-3 py-3" role="log" aria-live="polite" data-testid="task-chat-transcript">
      <TaskChatDecisions decisions={chat?.decisions} canUpdate={canUpdate} busy={busy} onUnpin={onUnpin} />
      <TaskChatOpenQuestions
        messages={questionsOutsidePage(chat?.openQuestions, messages)}
        canAct={canAct}
        canAnswer={canAnswer}
        busy={busy}
        onAnswer={onAnswer}
        onConfirm={onConfirm}
        onReject={onReject}
        onStop={onStop}
      />
      {messages.length === 0 ? (
        <p className="py-6 text-sm text-muted-foreground">No messages yet. Ask about this task.</p>
      ) : null}
      {items.map((item) => (
        <TranscriptItem
          key={itemKey(item)}
          item={item}
          canAct={canAct}
          canAnswer={canAnswer}
          busy={busy}
          onAnswer={onAnswer}
          onConfirm={onConfirm}
          onReject={onReject}
          onStop={onStop}
          runHref={runHref}
        />
      ))}
      <TaskChatRunning chat={chat} canUpdate={canUpdate} busy={busy} onStopAssistant={onStopAssistant} />
      {chat?.readOnly ? (
        <p className="text-xs text-muted-foreground">This task is archived. You can read the chat.</p>
      ) : null}
    </div>
  );
}

function TaskChatRunning({
  chat,
  canUpdate,
  busy,
  onStopAssistant,
}: {
  chat: FactoriesTaskChat | null;
  canUpdate: boolean;
  busy: boolean;
  onStopAssistant?: () => void;
}) {
  if (chat?.state !== "running") return null;
  return (
    <div className="flex items-center gap-2" role="status" data-testid="task-chat-working">
      <p className="text-sm">
        <span className="sr-only">The assistant is working.</span>
        <AnimatedThinkingState text="The assistant is working" />
      </p>
      {onStopAssistant ? (
        <Button type="button" size="sm" variant="outline" disabled={!canUpdate || busy} onClick={onStopAssistant}>
          Stop the assistant
        </Button>
      ) : null}
    </div>
  );
}

function TaskChatDecisions({
  decisions,
  canUpdate,
  busy,
  onUnpin,
}: {
  decisions?: FactoriesTaskChat["decisions"];
  canUpdate: boolean;
  busy: boolean;
  onUnpin: (messageId: string) => void;
}) {
  if (!decisions || decisions.length === 0) return null;
  return (
    <section aria-label="Pinned decisions" className="flex flex-wrap gap-2">
      <h3 className="w-full text-xs text-muted-foreground">Pinned decisions</h3>
      {decisions.map((decision) => (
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
  );
}

function TaskChatOpenQuestions({
  messages,
  canAct,
  canAnswer,
  busy,
  onAnswer,
  onConfirm,
  onReject,
  onStop,
}: {
  messages?: FactoriesTaskChatMessage[];
  canAct: boolean;
  canAnswer: boolean;
  busy: boolean;
  onAnswer: (messageId: string, option: string, questionIndex: number) => void;
  onConfirm: (messageId: string, choice?: string) => void;
  onReject: (messageId: string) => void;
  onStop?: (messageId: string) => void;
}) {
  if (!messages || messages.length === 0) return null;
  return (
    <section aria-label="Open questions" className="space-y-2">
      <h3 className="text-xs text-muted-foreground">Open questions</h3>
      {messages.map((message) => (
        <MessageRow
          key={message.id}
          message={message}
          canAct={canAct}
          canAnswer={canAnswer}
          busy={busy}
          onAnswer={onAnswer}
          onConfirm={onConfirm}
          onReject={onReject}
          onStop={onStop}
        />
      ))}
    </section>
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
      {question ? null : <MessageText message={message} />}
      {message.attachments && message.attachments.length > 0 ? (
        <ul className="mt-2 flex flex-wrap gap-2">
          {message.attachments.map((file) => (
            <li key={file.id ?? file.fileId} className="text-xs text-muted-foreground">
              {file.filename || "Attachment"}
            </li>
          ))}
        </ul>
      ) : null}
      {question ? (
        <QuestionCard
          messageId={message.id}
          question={question}
          canAct={canAct}
          canAnswer={canAnswer}
          busy={busy}
          onAnswer={onAnswer}
        />
      ) : null}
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

const MARKDOWN_MESSAGE_KINDS = new Set(["assistant", "notice"]);

/** Agent replies are markdown. User text stays as typed. */
function MessageText({ message }: { message: FactoriesTaskChatMessage }) {
  const text = message.text ?? "";
  if (MARKDOWN_MESSAGE_KINDS.has(message.kind ?? "")) {
    return <MarkdownContent content={text} variant="workspace" openLinksInNewTab />;
  }
  return <p className="whitespace-pre-wrap">{text}</p>;
}

function QuestionCard({
  messageId,
  question,
  canAct,
  canAnswer,
  busy,
  onAnswer,
}: {
  messageId?: string;
  question: NonNullable<ReturnType<typeof taskChatQuestionCard>>;
  canAct: boolean;
  canAnswer: boolean;
  busy: boolean;
  onAnswer: (messageId: string, option: string, questionIndex: number) => void;
}) {
  const open = question.state === "open";
  return (
    <div className="space-y-3" data-testid="task-chat-question">
      {question.questions.map((item, index) => (
        <div key={`${item.prompt}-${index}`} className="space-y-1.5">
          <p className="text-xs text-muted-foreground">{question.automationName || "Automation"} asks</p>
          <p className="whitespace-pre-wrap">{item.prompt}</p>
          {item.answered ? (
            <p className="text-xs text-muted-foreground">
              Answer: <span className="text-foreground">{item.answered}</span>
            </p>
          ) : open ? (
            <div className="flex flex-wrap gap-2">
              {item.options.map((option) => (
                <Button
                  key={option.label}
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={!(option.startsWork ? canAct : canAnswer) || busy}
                  onClick={() => messageId && onAnswer(messageId, option.label, index)}
                >
                  {optionButtonLabel(option)}
                </Button>
              ))}
            </div>
          ) : (
            <p className="text-xs text-muted-foreground">Not answered.</p>
          )}
        </div>
      ))}
    </div>
  );
}

/** Open questions on the loaded page show in the timeline. Only older ones need the top list. */
function questionsOutsidePage(open: FactoriesTaskChatMessage[] | undefined, page: FactoriesTaskChatMessage[]) {
  if (!open || open.length === 0) return open;
  const loaded = new Set(page.map((message) => message.id).filter(Boolean));
  return open.filter((message) => !message.id || !loaded.has(message.id));
}

function actionStatusCopy(state: string): string {
  switch (state) {
    case "expired":
      return "This action expired. Ask again.";
    case "queued":
      return "This action is queued.";
    case "cancelled":
      return "This action stopped.";
    case "done":
    case "confirmed":
      return "This action is done.";
    case "failed":
      return "This action failed.";
    case "rejected":
      return "This action was rejected.";
    default:
      return "";
  }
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
  const status = actionStatusCopy(action.state);
  if (status) return <p className="mt-2 text-xs text-muted-foreground">{status}</p>;
  if (action.state !== "proposed") return null;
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
