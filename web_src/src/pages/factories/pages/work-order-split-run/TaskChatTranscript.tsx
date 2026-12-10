import type { FactoriesTaskChat, FactoriesTaskChatMessage } from "@/api-client";
import { CircleHelp } from "lucide-react";

import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { MarkdownContent } from "@/pages/app/Markdown";

import type { OrgUserDisplayLookup } from "@/lib/orgUserDisplay";

import { AnimatedThinkingState } from "./AnimatedThinkingState";
import { TaskChatAuthorAvatar, TaskChatAuthorProvider } from "./TaskChatAuthor";
import { TaskChatRunEvent } from "./TaskChatRunCard";
import { taskChatFullTime, taskChatShortTime } from "./taskChatTime";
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
  onStop?: (messageId: string) => void;
  onStopAssistant?: () => void;
  runHref?: (runId: string, canvasId: string) => string | null;
  /** Finds a person's name and avatar for the messages they wrote. */
  resolveUser?: OrgUserDisplayLookup;
};

export function TaskChatTranscript({
  chat,
  canUpdate,
  busy = false,
  onAnswer,
  onConfirm,
  onReject,
  onStop,
  onStopAssistant,
  runHref,
  resolveUser,
}: TaskChatTranscriptProps) {
  const messages = chat?.messages ?? [];
  const items = groupTaskChatMessages(messages);
  const canAct = Boolean(canUpdate && chat?.actionsEnabled);
  const canAnswer = Boolean(canUpdate && !chat?.readOnly);
  return (
    <TaskChatAuthorProvider resolveUser={resolveUser}>
      <div
        className="flex min-w-0 flex-col gap-5 px-4 py-4"
        role="log"
        aria-live="polite"
        data-testid="task-chat-transcript"
      >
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
    </TaskChatAuthorProvider>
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
  if (item.kind === "run-event") {
    return <TaskChatRunEvent message={item.message} active={item.active} runHref={runHref} />;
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
  const time = taskChatShortTime(message.createdAt);
  return (
    <div className="flex min-w-0 items-start gap-2.5" data-testid="task-chat-message">
      <TaskChatAuthorAvatar message={message} />
      <div className="min-w-0 flex-1 space-y-1">
        <time
          className="block h-4 text-[11px] leading-4 text-muted-foreground"
          dateTime={message.createdAt}
          title={taskChatFullTime(message.createdAt)}
        >
          {time}
        </time>
        <article
          className={cn(
            "min-w-0 rounded-md border px-3 py-2 text-sm [overflow-wrap:anywhere]",
            question && "border-sky-200 bg-sky-50/60 dark:border-sky-900 dark:bg-sky-950/30",
          )}
        >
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
      </div>
    </div>
  );
}

const MARKDOWN_MESSAGE_KINDS = new Set(["assistant", "notice"]);

/** Agent replies are markdown. User text stays as typed. */
function MessageText({ message }: { message: FactoriesTaskChatMessage }) {
  const text = message.text ?? "";
  if (MARKDOWN_MESSAGE_KINDS.has(message.kind ?? "")) {
    return (
      <MarkdownContent
        content={text}
        variant="workspace"
        openLinksInNewTab
        className="min-w-0 [&_pre]:whitespace-pre-wrap [&_pre]:[overflow-wrap:anywhere] [&_table]:w-full [&_table]:table-fixed [&_td]:[overflow-wrap:anywhere] [&_th]:[overflow-wrap:anywhere]"
      />
    );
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
    <div className="space-y-3" data-testid="task-chat-question" data-state={open ? "open" : "closed"}>
      <p className="flex items-center gap-1.5 text-xs font-medium text-sky-800 dark:text-sky-300">
        <CircleHelp className="size-3.5" aria-hidden />
        {question.automationName ? `Question from ${question.automationName}` : "Question"}
      </p>
      {question.questions.map((item, index) => {
        const editable = open && !item.answered;
        return (
          <div key={`${item.prompt}-${index}`} className="space-y-1.5">
            <p className="whitespace-pre-wrap">{item.prompt}</p>
            <div className="flex flex-wrap gap-2">
              {item.options.map((option) => {
                const chosen = item.answered === option.label;
                if (!editable) {
                  return (
                    <span
                      key={option.label}
                      className={cn(
                        "max-w-full rounded-md border px-2 py-1 text-xs",
                        chosen
                          ? "border-sky-300 bg-white font-medium text-foreground dark:border-sky-800 dark:bg-sky-950"
                          : "border-transparent text-muted-foreground line-through",
                      )}
                    >
                      {chosen ? "✓ " : ""}
                      {option.label}
                    </span>
                  );
                }
                return (
                  <Button
                    key={option.label}
                    type="button"
                    size="sm"
                    variant="outline"
                    className="h-auto max-w-full whitespace-normal bg-white py-1 text-left dark:bg-transparent"
                    disabled={!(option.startsWork ? canAct : canAnswer) || busy}
                    onClick={() => messageId && onAnswer(messageId, option.label, index)}
                  >
                    {optionButtonLabel(option)}
                  </Button>
                );
              })}
              {!editable && !item.answered ? (
                <span className="text-xs text-muted-foreground">Not answered.</span>
              ) : null}
            </div>
          </div>
        );
      })}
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
  return item.message.id ?? item.message.text ?? item.kind;
}
