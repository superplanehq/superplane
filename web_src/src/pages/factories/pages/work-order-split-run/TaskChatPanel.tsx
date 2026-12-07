import { useState } from "react";

import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";

import { PlanningCreditNotice } from "./PlanningReview";
import type { ComposerCreditVerdict } from "./splitRunFooter";
import { TaskChatTranscript } from "./TaskChatTranscript";
import { useTaskChat } from "./useTaskChat";

type TaskChatPanelProps = {
  organizationId: string;
  factoryId: string;
  workOrderId: string;
  canUpdate: boolean;
  creditVerdict?: ComposerCreditVerdict;
};

export function TaskChatPanel({
  organizationId,
  factoryId,
  workOrderId,
  canUpdate,
  creditVerdict,
}: TaskChatPanelProps) {
  const chat = useTaskChat({ organizationId, factoryId, workOrderId });
  const [text, setText] = useState("");
  const readOnly = Boolean(chat.chat?.readOnly) || !canUpdate;
  const canSend = canUpdate && !readOnly && !chat.busy && text.trim() !== "";
  const submit = () => {
    const body = text.trim();
    if (!canSend) return;
    chat.send(body, { onSuccess: () => setText("") });
  };

  return (
    <section className="flex max-h-96 shrink-0 flex-col border-b" aria-label="Task chat" data-testid="task-chat-panel">
      <div className="min-h-0 flex-1 overflow-y-auto">
        {chat.isLoading && !chat.chat ? (
          <p className="px-3 py-6 text-sm text-muted-foreground">Loading the chat.</p>
        ) : (
          <TaskChatTranscript
            chat={chat.chat}
            canUpdate={canUpdate && !readOnly}
            busy={chat.busy}
            onAnswer={(messageId, option) => chat.answer({ messageId, option })}
            onConfirm={(messageId, choice) => chat.confirm({ messageId, choice })}
            onReject={(messageId) => chat.reject(messageId)}
            onUnpin={(messageId) => chat.unpin(messageId)}
            onStop={() => chat.stop()}
            onStopAssistant={() => chat.stop()}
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
      {readOnly ? null : (
        <form
          className="flex gap-2 p-3"
          onSubmit={(event) => {
            event.preventDefault();
            submit();
          }}
        >
          <Textarea
            value={text}
            onChange={(event) => setText(event.target.value)}
            placeholder="Message the assistant"
            disabled={!canUpdate || chat.busy}
            rows={2}
            aria-label="Message the assistant"
          />
          <Button type="submit" disabled={!canSend}>
            Send
          </Button>
        </form>
      )}
    </section>
  );
}
