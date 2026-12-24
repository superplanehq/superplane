import { useRef, useState, type ClipboardEvent } from "react";
import { ArrowUp } from "lucide-react";

import { isSupportedImageFile, MAX_IMAGE_ATTACHMENTS } from "@/components/AgentSidebar/useImageAttachments";
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupTextarea } from "@/components/ui/input-group";
import { Kbd } from "@/components/ui/kbd";
import { Label } from "@/components/ui/label";
import { useWorkOrderFileUpload, type UploadedWorkOrderFile } from "@/hooks/useWorkOrderFileUpload";
import { showErrorToast } from "@/lib/toast";
import { revokeWorkOrderFilePreviewUrl, WORK_ORDER_FILE_ACCEPT } from "@/lib/workOrderFiles";

import { CreateWorkOrderRequestAttachButton } from "../../CreateWorkOrderRequestAttachButton";
import { CreateWorkOrderRequestPreviewRow } from "../../CreateWorkOrderRequestAttachments";
import { DictateButton } from "../../DictateButton";
import {
  mergeCreateWorkOrderRequestImages,
  selectCreateWorkOrderRequestUploads,
} from "../../lib/createWorkOrderRequestImages";
import { useWorkOrderFieldDictation } from "../../useWorkOrderFieldDictation";
import { ANALYSIS_PLANNING_COPY } from "./analysisPlanningCopy";
import { isSubmitShortcut } from "./taskChatKeys";

const COMPOSER_CARD_CLASSNAME =
  "h-auto overflow-visible rounded-xl border-border bg-background shadow-none has-[[data-slot=input-group-control]:focus]:ring-0";

const ATTACHMENT_LIMIT_MESSAGE = `Attachments are limited to ${MAX_IMAGE_ATTACHMENTS} images, videos, or audio files.`;

type SendInput = { text: string; fileIds: string[] };

/** The task chat composer. It matches the planning composer: paste or attach files, dictate, and press Enter to send. */
export function TaskChatComposer({
  organizationId,
  factoryId,
  workOrderId,
  busy,
  onSend,
}: {
  organizationId: string;
  factoryId: string;
  workOrderId: string;
  busy: boolean;
  onSend: (input: SendInput, options: { onSuccess: () => void }) => void;
}) {
  const [text, setText] = useState("");
  const attachments = useTaskChatAttachments({ organizationId, factoryId, workOrderId, disabled: busy });
  const dictation = useWorkOrderFieldDictation({
    title: "",
    description: text,
    maxTitleLength: 1,
    maxDescriptionLength: 16000,
    onTitleChange: () => undefined,
    onDescriptionChange: setText,
  });
  const canSend = !busy && !attachments.isUploading && (text.trim() !== "" || attachments.pending.length > 0);
  const send = () => {
    if (!canSend) return;
    dictation.stop();
    const fileIds = attachments.pending.map((file) => file.id);
    onSend(
      { text: text.trim(), fileIds },
      {
        onSuccess: () => {
          setText("");
          attachments.clear(fileIds);
        },
      },
    );
  };

  return (
    <form
      className="shrink-0 px-3 pt-2 pb-3"
      onSubmit={(event) => {
        event.preventDefault();
        send();
      }}
    >
      <Label htmlFor="task-chat-composer" className="sr-only">
        {ANALYSIS_PLANNING_COPY.composerPlaceholder}
      </Label>
      <InputGroup className={COMPOSER_CARD_CLASSNAME} data-testid="task-chat-composer-card">
        <InputGroupTextarea
          id="task-chat-composer"
          data-testid="task-chat-composer"
          value={text}
          placeholder={ANALYSIS_PLANNING_COPY.composerPlaceholder}
          disabled={busy}
          onChange={(event) => setText(event.target.value)}
          onFocus={dictation.rememberDescription}
          onPaste={attachments.handlePaste}
          onKeyDown={(event) => {
            if (!isSubmitShortcut(event)) return;
            event.preventDefault();
            send();
          }}
          className="max-h-48 min-h-[4.2rem] overflow-y-auto py-2 text-[13px]"
          rows={2}
        />
        <InputGroupAddon
          align="block-end"
          className="flex-col items-stretch justify-start gap-2 overflow-visible pb-1.5"
        >
          <CreateWorkOrderRequestPreviewRow
            images={attachments.previewImages}
            files={attachments.pendingFiles}
            onRemove={attachments.remove}
          />
          <div className="flex w-full items-center justify-between gap-3">
            <div className="flex min-w-0 items-center gap-2">
              <CreateWorkOrderRequestAttachButton
                accept={WORK_ORDER_FILE_ACCEPT}
                disabled={busy || attachments.isUploading}
                onAttach={(files) => void attachments.attach(files)}
              />
              <DictateButton dictation={dictation} copy={ANALYSIS_PLANNING_COPY} disabled={busy} />
            </div>
            <div className="flex items-center gap-1.5">
              <Kbd className="hidden sm:inline-flex">{ANALYSIS_PLANNING_COPY.sendShortcut}</Kbd>
              <InputGroupButton
                type="submit"
                variant="default"
                size="icon-sm"
                className="rounded-full"
                disabled={!canSend}
                aria-label={ANALYSIS_PLANNING_COPY.send}
                data-testid="task-chat-composer-send"
              >
                <ArrowUp className="size-4" aria-hidden />
              </InputGroupButton>
            </div>
          </div>
        </InputGroupAddon>
      </InputGroup>
    </form>
  );
}

function useTaskChatAttachments({
  organizationId,
  factoryId,
  workOrderId,
  disabled,
}: {
  organizationId: string;
  factoryId: string;
  workOrderId: string;
  disabled: boolean;
}) {
  const [pending, setPending] = useState<UploadedWorkOrderFile[]>([]);
  const pendingRef = useRef(pending);
  pendingRef.current = pending;
  const upload = useWorkOrderFileUpload({ organizationId, factoryId, orderId: workOrderId });

  const attach = async (files: FileList | File[]) => {
    // One upload at a time: the upload hook tracks a single in-flight call.
    if (disabled || upload.isUploading) return;
    const visualCount = pendingRef.current.filter((file) => file.isImage || file.isVideo || file.isAudio).length;
    const selected = selectCreateWorkOrderRequestUploads(files, visualCount);
    if (selected.rejectedCount > 0) showErrorToast(ATTACHMENT_LIMIT_MESSAGE);
    if (selected.accepted.length === 0) return;
    const uploaded = await upload.uploadFiles(selected.accepted);
    if (uploaded.length > 0) setPending((current) => [...current, ...uploaded]);
  };

  return {
    pending,
    isUploading: upload.isUploading,
    pendingFiles: pending.filter((file) => !file.isImage && !file.isVideo && !file.isAudio),
    previewImages: mergeCreateWorkOrderRequestImages([], pending),
    attach,
    remove: (id: string) => {
      revokeWorkOrderFilePreviewUrl(id);
      setPending((current) => current.filter((file) => file.id !== id));
    },
    /** Removes the sent files. A file that arrived after the send stays. */
    clear: (sentIds: string[]) => setPending((current) => current.filter((file) => !sentIds.includes(file.id))),
    handlePaste: (event: ClipboardEvent<HTMLTextAreaElement>) => {
      const images = Array.from(event.clipboardData?.files ?? []).filter(isSupportedImageFile);
      if (images.length === 0) return;
      if (event.clipboardData.getData("text/plain").length === 0) event.preventDefault();
      void attach(images);
    },
  };
}
