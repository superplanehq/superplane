import type { FactoriesTaskChat, FactoriesTaskChatMessage } from "@/api-client";
import { MessageCircleQuestion } from "lucide-react";
import type { MouseEvent } from "react";

import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { MarkdownContent } from "@/pages/app/Markdown";

import type { OrgUserDisplayLookup } from "@/lib/orgUserDisplay";

import { AgentLiveActivity } from "./IntentAnalysisLiveWork";
import { TaskChatAuthorAvatar, TaskChatAuthorProvider } from "./TaskChatAuthor";
import { QuestionCard, TaskChatPendingBadge } from "./TaskChatQuestionCard";
import { TaskChatRunEvent, type TaskChatRetryRun } from "./TaskChatRunCard";
import { taskChatFullTime, taskChatShortTime } from "./taskChatTime";
import {
  groupTaskChatMessages,
  taskChatMessagePending,
  type TaskChatPendingKind,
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
  /** Opens a run inside the task. When set, it replaces the run link. */
  onOpenRun?: (runId: string) => boolean;
  /** Asks the assistant to run a failed automation again. */
  onRetryRun?: (run: TaskChatRetryRun) => void;
  /** Finds a person's name and avatar for the messages they wrote. */
  resolveUser?: OrgUserDisplayLookup;
  /** Streams the assistant activity while it works. */
  organizationId?: string;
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
  onOpenRun,
  onRetryRun,
  resolveUser,
  organizationId,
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
            onOpenRun={onOpenRun}
            onRetryRun={canAct && !busy ? onRetryRun : undefined}
          />
        ))}
        <TaskChatRunning
          chat={chat}
          pending={pendingKind(messages, chat)}
          canUpdate={canUpdate}
          busy={busy}
          onStopAssistant={onStopAssistant}
          organizationId={organizationId}
        />
        {chat?.readOnly ? (
          <p className="text-xs text-muted-foreground">This task is archived. You can read the chat.</p>
        ) : null}
      </div>
    </TaskChatAuthorProvider>
  );
}

function TaskChatRunning({
  chat,
  pending,
  canUpdate,
  busy,
  onStopAssistant,
  organizationId,
}: {
  chat: FactoriesTaskChat | null;
  pending: TaskChatPendingKind;
  canUpdate: boolean;
  busy: boolean;
  onStopAssistant?: () => void;
  organizationId?: string;
}) {
  if (chat?.state !== "running") return null;
  // The session stays open after a reply. A pending wait means the assistant
  // has finished its turn. Say so only when something waits for the user.
  if (chat.waitState === "pending") {
    if (!pending) return null;
    const text =
      pending === "answer"
        ? "The assistant is waiting for your answer."
        : "The assistant is waiting for your confirmation.";
    return (
      <div className="flex items-center gap-2" role="status" data-testid="task-chat-waiting">
        <p className="flex items-center gap-1.5 text-sm text-muted-foreground">
          <MessageCircleQuestion className="size-4 text-amber-600" aria-hidden />
          {text}
        </p>
        <Button type="button" size="sm" variant="outline" onClick={scrollToPendingQuestion}>
          {pending === "answer" ? "Go to the question" : "Go to the action"}
        </Button>
        {onStopAssistant ? (
          <Button type="button" size="sm" variant="ghost" disabled={!canUpdate || busy} onClick={onStopAssistant}>
            End the session
          </Button>
        ) : null}
      </div>
    );
  }
  return (
    <div className="space-y-2" data-testid="task-chat-working">
      <AgentLiveActivity
        active
        organizationId={organizationId}
        canvasId={chat.assistantCanvasId || undefined}
        executionId={chat.assistantExecutionId || undefined}
        startingLabel="The assistant is working…"
        testId="task-chat-live-activity"
      />
      {onStopAssistant ? (
        <Button type="button" size="sm" variant="ghost" disabled={!canUpdate || busy} onClick={onStopAssistant}>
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
  onOpenRun,
  onRetryRun,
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
  onOpenRun?: (runId: string) => boolean;
  onRetryRun?: (run: TaskChatRetryRun) => void;
}) {
  if (item.kind === "run-event") {
    return (
      <TaskChatRunEvent
        message={item.message}
        start={item.start}
        active={item.active}
        runHref={runHref}
        onOpenRun={onOpenRun}
        onRetry={onRetryRun}
      />
    );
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
  const pending = taskChatMessagePending(message);
  const time = taskChatShortTime(message.createdAt);
  return (
    <div
      className="flex min-w-0 items-start gap-2.5"
      data-testid="task-chat-message"
      data-pending={pending ? "true" : undefined}
    >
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
            question && "border-0 p-0",
            pending === "confirmation" &&
              "border-amber-300 bg-amber-50/80 ring-2 ring-amber-200/70 dark:border-amber-800 dark:bg-amber-950/30 dark:ring-amber-900/50",
          )}
        >
          {pending === "confirmation" ? (
            <div className="mb-2 flex justify-end">
              <TaskChatPendingBadge label="Needs your confirmation" />
            </div>
          ) : null}
          {question || (action && message.text === action.state) ? null : <MessageText message={message} />}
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
  // A run entry keeps its first event's key, so it stays open as the run moves on.
  const message = item.kind === "run-event" ? item.start : item.message;
  return message.id ?? message.text ?? item.kind;
}

function scrollToPendingQuestion(event: MouseEvent<HTMLButtonElement>) {
  const log = event.currentTarget.closest('[role="log"]');
  const target = log?.querySelector<HTMLElement>('[data-testid="task-chat-message"][data-pending="true"]');
  target?.scrollIntoView({ behavior: "smooth", block: "center" });
}

/** The first thing in the chat that waits for the user. Older open questions count too. */
function pendingKind(messages: FactoriesTaskChatMessage[], chat: FactoriesTaskChat | null): TaskChatPendingKind {
  if ((chat?.openQuestions?.length ?? 0) > 0) return "answer";
  for (const message of messages) {
    const kind = taskChatMessagePending(message);
    if (kind) return kind;
  }
  return null;
}
