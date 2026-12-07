import { useEffect, useRef, useState } from "react";

import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { useWorkOrderFileUpload, type UploadedWorkOrderFile } from "@/hooks/useWorkOrderFileUpload";

import { DictateButton } from "../../DictateButton";
import { useWorkOrderFieldDictation } from "../../useWorkOrderFieldDictation";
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
  const [files, setFiles] = useState<UploadedWorkOrderFile[]>([]);
  const fileUpload = useWorkOrderFileUpload({ organizationId, factoryId, orderId: workOrderId });
  const dictation = useWorkOrderFieldDictation({
    title: "",
    description: text,
    maxTitleLength: 1,
    maxDescriptionLength: 16000,
    onTitleChange: () => undefined,
    onDescriptionChange: setText,
  });
  const scroller = useRef<HTMLDivElement>(null);
  const stickToLatest = useRef(true);
  useEffect(() => {
    const node = scroller.current;
    if (!node || !stickToLatest.current) return;
    node.scrollTop = node.scrollHeight;
  }, [chat.chat?.messages?.length]);
  const readOnly = Boolean(chat.chat?.readOnly) || !canUpdate;
  const canSend =
    canUpdate && !readOnly && !chat.busy && !fileUpload.isUploading && (text.trim() !== "" || files.length > 0);
  const submit = () => {
    if (!canSend) return;
    const fileIds = files.map((file) => file.id);
    chat.send(
      { text: text.trim(), fileIds },
      {
        onSuccess: () => {
          setText("");
          setFiles([]);
        },
      },
    );
  };
  const addFiles = async (list: FileList | null) => {
    if (!list || list.length === 0) return;
    const uploaded = await fileUpload.uploadFiles(Array.from(list));
    setFiles((current) => [...current, ...uploaded]);
  };

  return (
    <section className="flex min-h-96 flex-1 flex-col" aria-label="Task chat" data-testid="task-chat-panel">
      <div
        ref={scroller}
        className="min-h-0 flex-1 overflow-y-auto"
        onScroll={(event) => {
          const node = event.currentTarget;
          stickToLatest.current = node.scrollHeight - node.scrollTop - node.clientHeight < 48;
        }}
      >
        {chat.canLoadOlder ? (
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
        ) : null}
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
          className="flex flex-col gap-2 p-3"
          onSubmit={(event) => {
            event.preventDefault();
            submit();
          }}
        >
          {files.length > 0 ? (
            <ul className="flex flex-wrap gap-2">
              {files.map((file) => (
                <li key={file.id}>
                  <button
                    type="button"
                    className="rounded-full border px-2 py-1 text-xs"
                    onClick={() => setFiles((current) => current.filter((item) => item.id !== file.id))}
                  >
                    {file.filename} · Remove
                  </button>
                </li>
              ))}
            </ul>
          ) : null}
          <div className="flex gap-2">
            <Textarea
              value={text}
              onChange={(event) => setText(event.target.value)}
              onFocus={dictation.rememberDescription}
              placeholder="Message the assistant"
              disabled={!canUpdate || chat.busy}
              rows={2}
              aria-label="Message the assistant"
            />
            <div className="flex flex-col gap-2">
              <DictateButton
                dictation={dictation}
                disabled={!canUpdate || chat.busy}
                copy={{
                  dictate: "Dictate",
                  stopDictation: "Stop dictation",
                  microphoneDenied: "Allow the microphone to dictate.",
                }}
              />
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={!canUpdate || chat.busy || fileUpload.isUploading}
                asChild
              >
                <label>
                  {fileUpload.isUploading ? "Uploading" : "Attach"}
                  <input
                    type="file"
                    className="sr-only"
                    accept="image/*,video/*,audio/*"
                    multiple
                    onChange={(event) => {
                      void addFiles(event.target.files);
                      event.target.value = "";
                    }}
                  />
                </label>
              </Button>
              <Button type="submit" disabled={!canSend}>
                Send
              </Button>
            </div>
          </div>
        </form>
      )}
    </section>
  );
}
