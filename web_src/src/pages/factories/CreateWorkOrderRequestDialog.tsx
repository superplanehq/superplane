import { ArrowUp, Loader2, Maximize2, Minimize2, XIcon } from "lucide-react";
import { useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import {
  WorkOrderRefinementModelSelect,
  type WorkOrderRefinementModelSelection,
} from "./WorkOrderRefinementModelSelect";

import { MAX_IMAGE_ATTACHMENTS } from "@/components/AgentSidebar/useImageAttachments";
import { Button } from "@/components/ui/button";
import type { HostedVideo } from "@/lib/hostedVideo";
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog";
import { InputGroup, InputGroupAddon } from "@/components/ui/input-group";
import { Kbd } from "@/components/ui/kbd";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { useShortcutLabel } from "@/hooks/useShortcutLabel";
import type { UploadedWorkOrderFile } from "@/hooks/useWorkOrderFileUpload";
import { WORK_ORDER_FILE_ACCEPT } from "@/lib/workOrderFiles";
import { isSkillSlashMenuTarget } from "@/lib/skillSlashMenu";
import { showErrorToast } from "@/lib/toast";
import { cn } from "@/lib/utils";

import { CreateWorkOrderRequestAttachButton } from "./CreateWorkOrderRequestAttachButton";
import { HostedVideoLinkField } from "./HostedVideoLinkField";
import { CreateWorkOrderRequestPreviewRow } from "./CreateWorkOrderRequestAttachments";
import { CREATE_WORK_ORDER_REQUEST_COPY } from "./createWorkOrderRequestCopy";
import { DictateButton } from "./DictateButton";
import { DiscardTaskDraftDialog } from "./DiscardTaskDraftDialog";
import {
  createWorkOrderRequestImages,
  insertHostedVideoMarkdown,
  mergeCreateWorkOrderRequestImages,
} from "./lib/createWorkOrderRequestImages";
import { MAX_DERIVED_WORK_ORDER_TITLE_LENGTH } from "./lib/derivedWorkOrderTitle";
import { useCreateWorkOrderRequestForm } from "./useCreateWorkOrderRequestForm";
import { useWorkOrderFieldDictation } from "./useWorkOrderFieldDictation";
import { WorkOrderDescriptionEditor } from "./WorkOrderDescriptionEditor";

export interface CreateWorkOrderRequestDraft {
  title: string;
  description: string;
  model?: string;
}

export interface CreateWorkOrderRequestDialogProps {
  open: boolean;
  description: string;
  maxLength: number;
  isCreating?: boolean;
  isUploading?: boolean;
  fileUrls?: Record<string, string>;
  onClose: () => void;
  onDescriptionChange: (next: string) => void;
  onCreate: (draft: CreateWorkOrderRequestDraft) => void;
  onUploadFiles?: (files: FileList | File[]) => Promise<UploadedWorkOrderFile[]>;
  initialAttachedFiles?: UploadedWorkOrderFile[];
  organizationId?: string;
  factoryId?: string;
  modelSelection?: WorkOrderRefinementModelSelection;
  initialModel?: string;
}

export function CreateWorkOrderRequestDialog({
  open,
  description,
  maxLength,
  isCreating = false,
  isUploading = false,
  fileUrls,
  onClose,
  onDescriptionChange,
  onCreate,
  onUploadFiles,
  initialAttachedFiles = [],
  organizationId,
  factoryId,
  modelSelection,
  initialModel,
}: CreateWorkOrderRequestDialogProps) {
  const { model, modelOverride, setSelectedModel } = useRefinementModelChoice(open, modelSelection, initialModel);
  const [isExpanded, setIsExpanded] = useState(false);
  const [confirmDiscard, setConfirmDiscard] = useState(false);
  const contentRef = useRef<HTMLDivElement>(null);
  const stopDictationRef = useRef<() => void>(() => {});
  const form = useCreateWorkOrderRequestForm({
    open,
    confirmDiscard,
    description,
    isCreating,
    isUploading,
    onDescriptionChange,
    onCreate: (draft) => {
      stopDictationRef.current();
      onCreate(modelOverride ? { ...draft, model: modelOverride } : draft);
    },
    onUploadFiles,
    initialAttachedFiles,
  });
  const dictation = useWorkOrderFieldDictation({
    title: form.titleValue,
    description,
    maxTitleLength: MAX_DERIVED_WORK_ORDER_TITLE_LENGTH,
    maxDescriptionLength: maxLength,
    onTitleChange: form.handleTitleChange,
    onDescriptionChange,
  });
  stopDictationRef.current = dictation.stop;
  const attachedImages = mergeCreateWorkOrderRequestImages(
    createWorkOrderRequestImages(description, fileUrls),
    form.attachedFiles,
  );
  const handleClose = () => {
    dictation.stop();
    if (!form.busy) onClose();
  };

  const taskDialog = (
    <Dialog open={open} onOpenChange={(nextOpen) => !nextOpen && handleClose()}>
      <DialogContent
        ref={contentRef}
        showCloseButton={false}
        size={isExpanded ? "90vw" : "large"}
        className={cn(
          "create-work-order-request-attachments flex min-h-0 flex-col gap-0 overflow-hidden rounded-2xl p-0",
          isExpanded
            ? "max-h-[90vh] sm:max-w-none"
            : "h-auto max-h-[min(36rem,calc(100dvh-2rem))] w-[min(32rem,calc(100%-2rem))] max-w-[32rem] sm:max-w-[32rem]",
        )}
        data-testid="create-work-order-request-dialog"
        onEscapeKeyDown={(event: KeyboardEvent) => {
          if (event.defaultPrevented || form.busy || !form.hasDraft) return;
          event.preventDefault();
          dictation.stop();
          setConfirmDiscard(true);
        }}
        onPointerDownOutside={preventSkillSlashMenuOutside}
        onFocusOutside={preventSkillSlashMenuOutside}
        onInteractOutside={preventSkillSlashMenuOutside}
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          const description = contentRef.current?.querySelector<HTMLElement>("#work-order-description-input");
          description?.focus();
        }}
      >
        <DialogTitle className="sr-only">{CREATE_WORK_ORDER_REQUEST_COPY.title}</DialogTitle>
        <DialogDescription className="sr-only">{CREATE_WORK_ORDER_REQUEST_COPY.description}</DialogDescription>
        <RequestDialogChrome isExpanded={isExpanded} onToggleExpanded={() => setIsExpanded((current) => !current)} />
        <RequestDialogForm
          attachedImages={attachedImages}
          description={description}
          dictation={dictation}
          fileUrls={fileUrls}
          form={form}
          isCreating={isCreating}
          isUploading={isUploading}
          maxLength={maxLength}
          showAttach={Boolean(onUploadFiles)}
          organizationId={organizationId}
          factoryId={factoryId}
          onDescriptionChange={onDescriptionChange}
          modelControl={
            modelSelection ? (
              <WorkOrderRefinementModelSelect
                selection={modelSelection}
                model={model}
                disabled={form.busy}
                onChange={(model) => setSelectedModel(model || undefined)}
              />
            ) : null
          }
        />
      </DialogContent>
    </Dialog>
  );

  return (
    <>
      {taskDialog}
      <DiscardTaskDraftDialog open={open && confirmDiscard} onOpenChange={setConfirmDiscard} onDiscard={handleClose} />
    </>
  );
}

function useRefinementModelChoice(
  open: boolean,
  selection: WorkOrderRefinementModelSelection | undefined,
  initialModel: string | undefined,
) {
  const [selectedModel, setSelectedModel] = useState(initialModel);
  useEffect(() => {
    if (!open) {
      setSelectedModel(undefined);
    }
  }, [open]);
  const model = selectedModel ?? selection?.defaultModel ?? "";
  // An explicit native ID remains intentional if the catalog or default changes.
  // Send it for server-side validation instead of quietly starting on another model.
  if (selection?.provider === "cursor")
    return { model: selectedModel ?? "", modelOverride: selectedModel, setSelectedModel };
  const modelOverride =
    selection &&
    !selection.isLoading &&
    selection.options.some((option) => option.value === model) &&
    model !== selection.defaultModel
      ? model
      : undefined;
  return { model, modelOverride, setSelectedModel };
}

function preventSkillSlashMenuOutside(event: { target: EventTarget | null; preventDefault: () => void }) {
  if (isSkillSlashMenuTarget(event.target)) {
    event.preventDefault();
  }
}

function RequestDialogForm({
  modelControl,
  attachedImages,
  description,
  dictation,
  fileUrls,
  form,
  isCreating,
  isUploading,
  maxLength,
  showAttach,
  organizationId,
  factoryId,
  onDescriptionChange,
}: {
  modelControl: ReactNode;
  attachedImages: ReturnType<typeof mergeCreateWorkOrderRequestImages>;
  description: string;
  dictation: ReturnType<typeof useWorkOrderFieldDictation>;
  fileUrls?: Record<string, string>;
  form: ReturnType<typeof useCreateWorkOrderRequestForm>;
  isCreating: boolean;
  isUploading: boolean;
  maxLength: number;
  showAttach: boolean;
  organizationId?: string;
  factoryId?: string;
  onDescriptionChange: (next: string) => void;
}) {
  return (
    <form
      className="flex min-h-0 flex-1 flex-col overflow-visible"
      onSubmit={(event: FormEvent) => {
        event.preventDefault();
        form.submitDraft();
      }}
    >
      <RequestDialogTitleField
        busy={form.busy}
        derivedTitle={form.derivedTitle}
        titleDirty={form.titleDirty}
        titleValue={form.titleValue}
        onTitleChange={form.handleTitleChange}
        onTitleFocus={dictation.rememberTitle}
      />
      <Label htmlFor="work-order-description-input" className="sr-only">
        {CREATE_WORK_ORDER_REQUEST_COPY.placeholder}
      </Label>
      <div
        className="min-h-0 flex-1 overflow-x-hidden overflow-y-auto overscroll-contain [scrollbar-gutter:stable] [scrollbar-width:thin]"
        data-testid="create-work-order-request-body"
      >
        <div className="px-4 pt-2 pb-1">
          <WorkOrderDescriptionEditor
            value={description}
            maxLength={maxLength}
            disabled={form.busy}
            autoFocus
            placeholder={CREATE_WORK_ORDER_REQUEST_COPY.placeholder}
            className="min-h-[6.5rem] max-w-full text-[14px] leading-6 [&_.ProseMirror]:max-w-full [&_.work-order-file-image]:my-2 [&_.work-order-file-image]:max-h-40 [&_.work-order-file-image]:w-auto [&_.work-order-file-image]:max-w-full [&_.work-order-file-image]:object-contain"
            fileUrls={fileUrls}
            onUploadFiles={form.uploadAcceptedFiles}
            isUploading={isUploading}
            canRemoveImages
            organizationId={organizationId}
            factoryId={factoryId}
            onChange={onDescriptionChange}
            onFocus={dictation.rememberDescription}
          />
        </div>
      </div>
      <RequestDialogFooter
        attachedImages={attachedImages}
        canAttach={showAttach && form.canAttach}
        canCreate={form.canCreate}
        isCreating={isCreating}
        pendingFiles={form.pendingFiles}
        showAttach={showAttach}
        dictate={<DictateButton dictation={dictation} copy={CREATE_WORK_ORDER_REQUEST_COPY} disabled={form.busy} />}
        modelControl={modelControl}
        onAttach={(files) => void form.handleAttach(files)}
        onAddHostedVideo={(video) => addHostedVideo(description, form.attachedFiles, video, onDescriptionChange)}
        onRemoveAttachment={form.handleRemoveAttachment}
      />
    </form>
  );
}

function RequestDialogChrome({ isExpanded, onToggleExpanded }: { isExpanded: boolean; onToggleExpanded: () => void }) {
  return (
    <div className="absolute top-2.5 right-2.5 z-10 flex items-center gap-0.5">
      <Button
        type="button"
        variant="ghost"
        size="icon"
        className="size-7 text-muted-foreground"
        aria-label={isExpanded ? CREATE_WORK_ORDER_REQUEST_COPY.collapse : CREATE_WORK_ORDER_REQUEST_COPY.expand}
        data-testid="create-work-order-request-fullscreen"
        onClick={onToggleExpanded}
      >
        {isExpanded ? <Minimize2 className="size-3.5" aria-hidden /> : <Maximize2 className="size-3.5" aria-hidden />}
      </Button>
      <DialogClose
        className="flex size-7 cursor-pointer items-center justify-center rounded-full text-muted-foreground hover:bg-accent focus:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2"
        data-testid="create-work-order-request-close"
      >
        <XIcon className="size-4" />
        <span className="sr-only">Close</span>
      </DialogClose>
    </div>
  );
}

function RequestDialogTitleField({
  busy,
  derivedTitle,
  titleDirty,
  titleValue,
  onTitleChange,
  onTitleFocus,
}: {
  busy: boolean;
  derivedTitle: string;
  titleDirty: boolean;
  titleValue: string;
  onTitleChange: (next: string) => void;
  onTitleFocus: () => void;
}) {
  return (
    <div className="shrink-0 px-4 pt-4 pr-20">
      <Label htmlFor="create-work-order-request-title" className="sr-only">
        {CREATE_WORK_ORDER_REQUEST_COPY.titleField}
      </Label>
      <Textarea
        id="create-work-order-request-title"
        data-testid="create-work-order-request-title"
        value={titleValue}
        maxLength={MAX_DERIVED_WORK_ORDER_TITLE_LENGTH}
        disabled={busy}
        rows={1}
        placeholder={derivedTitle || CREATE_WORK_ORDER_REQUEST_COPY.titlePlaceholder}
        onFocus={onTitleFocus}
        onChange={(event) => onTitleChange(event.target.value)}
        onKeyDown={(event) => {
          if (event.key === "Enter" && !event.metaKey && !event.ctrlKey) {
            event.preventDefault();
          }
        }}
        className={cn(
          "min-h-0 resize-none border-0 bg-transparent p-0 text-[16px] font-medium shadow-none focus-visible:ring-0",
          titleDirty ? "text-foreground" : "text-muted-foreground",
        )}
      />
    </div>
  );
}

function RequestDialogFooter({
  modelControl,
  attachedImages,
  canAttach,
  canCreate,
  isCreating,
  pendingFiles,
  showAttach,
  dictate,
  onAttach,
  onAddHostedVideo,
  onRemoveAttachment,
}: {
  modelControl: ReactNode;
  attachedImages: ReturnType<typeof mergeCreateWorkOrderRequestImages>;
  canAttach: boolean;
  canCreate: boolean;
  isCreating: boolean;
  pendingFiles: UploadedWorkOrderFile[];
  showAttach: boolean;
  dictate: ReactNode;
  onAttach: (files: FileList | File[]) => void;
  onAddHostedVideo: (video: HostedVideo) => boolean;
  onRemoveAttachment: (id: string) => void;
}) {
  const sendShortcut = useShortcutLabel("Enter");

  return (
    <InputGroup className="h-auto shrink-0 overflow-visible border-0 bg-transparent shadow-none dark:bg-transparent">
      <InputGroupAddon
        align="block-end"
        className="flex-col items-stretch justify-start gap-2 overflow-visible px-3 pt-1 pb-3"
      >
        <CreateWorkOrderRequestPreviewRow images={attachedImages} files={pendingFiles} onRemove={onRemoveAttachment} />
        <div className="flex w-full items-center justify-between gap-3">
          <div className="flex min-w-0 items-center gap-2">
            {showAttach ? (
              <CreateWorkOrderRequestAttachButton
                accept={WORK_ORDER_FILE_ACCEPT}
                disabled={!canAttach}
                onAttach={onAttach}
              />
            ) : null}
            <HostedVideoLinkField disabled={isCreating} onAdd={onAddHostedVideo} />
            {dictate}
            {modelControl}
          </div>
          <div className="ms-auto flex items-center gap-1.5">
            <Kbd className="hidden sm:inline-flex" data-testid="create-work-order-request-create-kbd">
              {sendShortcut}
            </Kbd>
            <Button
              type="submit"
              size="icon"
              className="size-8 rounded-full"
              disabled={!canCreate}
              aria-label={isCreating ? CREATE_WORK_ORDER_REQUEST_COPY.creating : CREATE_WORK_ORDER_REQUEST_COPY.create}
              aria-keyshortcuts="Meta+Enter Control+Enter"
              data-testid="create-work-order-request-create"
            >
              {isCreating ? (
                <Loader2 className="size-3.5 animate-spin" aria-hidden />
              ) : (
                <ArrowUp className="size-3.5" aria-hidden />
              )}
            </Button>
          </div>
        </div>
      </InputGroupAddon>
    </InputGroup>
  );
}

function addHostedVideo(
  description: string,
  attached: UploadedWorkOrderFile[],
  video: HostedVideo,
  onDescriptionChange: (next: string) => void,
): boolean {
  const next = insertHostedVideoMarkdown(description, video, attached);
  if (next == null) {
    showErrorToast(`Attachments are limited to ${MAX_IMAGE_ATTACHMENTS} images, videos, or audio files.`);
    return false;
  }
  if (next !== description) {
    onDescriptionChange(next);
  }
  return true;
}
