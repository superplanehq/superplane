import { useEffect, useRef, type ReactNode } from "react";

import { Button } from "@/components/ui/button";
import { useOrgUserLookup } from "@/hooks/useOrgUserLookup";
import { cn } from "@/lib/utils";

import { getWorkOrderRunHref } from "../../lib/workOrderExecutions";
import { PlanningCreditNotice } from "./PlanningReview";
import type { ComposerCreditVerdict } from "./splitRunFooter";
import { TaskChatComposer } from "./TaskChatComposer";
import { taskChatActionCard } from "./taskChatModel";
import { TaskChatTranscript } from "./TaskChatTranscript";
import { useTaskChat } from "./useTaskChat";

type TaskChatPanelProps = {
  organizationId: string;
  factoryId: string;
  factoryKey?: string;
  workOrderId: string;
  canUpdate: boolean;
  creditVerdict?: ComposerCreditVerdict;
  /** Task content shown above the messages, in the same scroll area. */
  leading?: ReactNode;
  /** Controls shown above the composer, for example the start action. */
  footer?: ReactNode;
  /** Opens a run inside the task, for example in the summary. */
  onOpenRun?: (runId: string) => boolean;
  /** Height rule for the panel. A stacked page keeps a minimum height. A popup fills its slot. */
  fill?: boolean;
};

export function TaskChatPanel({
  organizationId,
  factoryId,
  factoryKey,
  workOrderId,
  canUpdate,
  creditVerdict,
  leading,
  footer,
  fill = false,
  onOpenRun,
}: TaskChatPanelProps) {
  const chat = useTaskChat({ organizationId, factoryId, workOrderId });
  const { resolveUser } = useOrgUserLookup(organizationId);
  const scroller = useRef<HTMLDivElement>(null);
  const stickToLatest = useRef(true);
  useEffect(() => {
    const node = scroller.current;
    if (!node || !stickToLatest.current) return;
    node.scrollTop = node.scrollHeight;
  }, [chat.chat?.messages?.length]);
  const readOnly = Boolean(chat.chat?.readOnly) || !canUpdate;

  return (
    <section
      className={cn("flex flex-1 flex-col", fill ? "min-h-0" : "min-h-96")}
      aria-label="Task chat"
      data-testid="task-chat-panel"
    >
      <div
        ref={scroller}
        className="min-h-0 min-w-0 flex-1 overflow-x-hidden overflow-y-auto"
        onScroll={(event) => {
          const node = event.currentTarget;
          stickToLatest.current = node.scrollHeight - node.scrollTop - node.clientHeight < 48;
        }}
      >
        {leading}
        <LoadOlderMessages chat={chat} />
        {chat.isLoading && !chat.chat ? (
          <p className="px-3 py-6 text-sm text-muted-foreground">Loading the chat.</p>
        ) : (
          <TaskChatTranscript
            organizationId={organizationId}
            resolveUser={resolveUser}
            chat={chat.chat}
            canUpdate={canUpdate && !readOnly}
            busy={chat.busy}
            onAnswer={(messageId, option, questionIndex) => chat.answer({ messageId, option, questionIndex })}
            onConfirm={(messageId, choice) => chat.confirm({ messageId, choice })}
            onReject={(messageId) => chat.reject(messageId)}
            onStop={(messageId) => stopRunningAction(chat, messageId)}
            onStopAssistant={() => chat.stop()}
            onOpenRun={onOpenRun}
            onRetryRun={({ automationName, runId }) =>
              chat.send({
                text: `Run ${automationName} again. Find the automation of the failed run ${runId} with get_run, and start only the automation whose canvas matches it. Do not pick an automation by name. If it can no longer run, tell me.`,
              })
            }
            runHref={
              factoryKey
                ? (runId, canvasId) => getWorkOrderRunHref(organizationId, factoryKey, canvasId, runId)
                : undefined
            }
          />
        )}
      </div>
      {chat.errorMessage ? (
        <p className="px-3 text-xs text-destructive" role="alert">
          {chat.errorMessage}
        </p>
      ) : null}
      {creditVerdict ? (
        <div className="px-3 pt-2">
          <PlanningCreditNotice verdict={creditVerdict} />
        </div>
      ) : null}
      {footer}
      {readOnly ? null : (
        <TaskChatComposer
          organizationId={organizationId}
          factoryId={factoryId}
          workOrderId={workOrderId}
          busy={chat.busy}
          onSend={chat.send}
        />
      )}
    </section>
  );
}

function stopRunningAction(chat: ReturnType<typeof useTaskChat>, messageId: string) {
  const message = chat.chat?.messages?.find((item) => item.id === messageId);
  const action = message ? taskChatActionCard(message) : null;
  if (!action?.runId || !action.canvasId) return;
  chat.stopRun({ messageId, canvasId: action.canvasId, runId: action.runId });
}

function LoadOlderMessages({ chat }: { chat: ReturnType<typeof useTaskChat> }) {
  if (!chat.canLoadOlder) return null;
  return (
    <div className="px-3 pt-3">
      <Button
        type="button"
        size="sm"
        variant="outline"
        disabled={chat.loadingOlder}
        onClick={() => void chat.loadOlder()}
      >
        {chat.loadingOlder ? "Loading older messages" : "Load older"}
      </Button>
    </div>
  );
}
