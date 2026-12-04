import { useRef, useState, type FormEvent, type KeyboardEvent } from "react";
import { ArrowUp } from "lucide-react";

import type { FactoriesFactoryStageRun, FilesFile } from "@/api-client";
import { SkillSlashFieldOverlay } from "@/components/AgentSidebar/SkillSlashFieldOverlay";
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupTextarea } from "@/components/ui/input-group";
import { Label } from "@/components/ui/label";
import { Kbd } from "@/components/ui/kbd";
import type { UseSpeechDictationResult } from "@/hooks/useSpeechDictation";
import { useSpokenPhraseDictation, type SpokenPhraseField } from "@/hooks/useSpokenPhraseDictation";
import { hostedVideoFromClipboard } from "@/lib/hostedVideo";
import { cn } from "@/lib/utils";
import { WORK_ORDER_FILE_ACCEPT } from "@/lib/workOrderFiles";
import { CreateWorkOrderRequestAttachButton } from "../../CreateWorkOrderRequestAttachButton";
import { HostedVideoLinkField } from "../../HostedVideoLinkField";
import { CreateWorkOrderRequestPreviewRow } from "../../CreateWorkOrderRequestAttachments";
import { DictateButton } from "../../DictateButton";

import { appendUploadedWorkOrderImages } from "../../lib/createWorkOrderRequestImages";
import { AnalysisPlanControls } from "./AnalysisPlanControls";
import { PlanningImplementationControls } from "./PlanningImplementationControls";
import { PlanningFailureAlert } from "./PlanningFailureAlert";
import { AnalysisLiveWork } from "./IntentAnalysisLiveWork";
import type { IntentAnalysisChat } from "./intentAnalysisChat";
import { JumpToLatestPill } from "./JumpToLatestPill";
import { composerChipsWorking } from "./planChipStatus";
import {
  addAnalysisHostedVideo,
  mergeAnalysisTranscriptFiles,
  useAnalysisComposerImages,
} from "./useAnalysisComposerImages";
import { ANALYSIS_PLANNING_COPY } from "./useAnalysisPlanningSession";
import { useFollowLogScroll } from "./useFollowLogScroll";
import {
  SPLIT_RUN_CHAT_COLUMN_CLASSNAME,
  SPLIT_RUN_CHAT_SCROLLBAR_GUTTER_CLASSNAME,
  SPLIT_RUN_INTENT_PANE_FOOTER_CLASSNAME,
} from "./splitRunPopupModel";
import type { SplitRunSource } from "./splitRunSource";
import { hasPendingPlanningQuestions } from "./planningReviewState";
import { WorkOrderIntentSurvey } from "./WorkOrderIntentSurvey";
import { ChatMessageTimestamp } from "./ChatMessageTimestamp";
import { WorkOrderIntentTranscript } from "./WorkOrderIntentTranscript";
import { RequestMessage } from "./WorkOrderIntentRequestMessage";
import { TaskRunRows } from "./taskRuns/TaskRunRow";
import type { ChatRunPlacement } from "./taskRuns/taskRuns";
import { useChatRunPlacement } from "./taskRuns/taskRunsContext";

export type { IntentAnalysisChat };

type WorkOrderIntentRequestProps = {
  title: string;
  description: string;
  files?: FilesFile[];
  analysis?: IntentAnalysisChat;
  source?: SplitRunSource;
};

export function WorkOrderIntentRequest({ title, description, files, analysis, source }: WorkOrderIntentRequestProps) {
  if (analysis) {
    return (
      <AnalysisRequestChat title={title} description={description} files={files} analysis={analysis} source={source} />
    );
  }
  return (
    <>
      <RequestHeader title={title} />
      <RequestMessage description={description} files={files} />
    </>
  );
}

function RequestHeader({ title }: { title: string }) {
  return (
    <header className="sticky top-0 z-10 shrink-0 px-5 py-3" data-testid="split-run-intent-session">
      <h2 className="truncate text-[13px] leading-5 font-medium text-foreground">{title}</h2>
    </header>
  );
}

function analysisRequestChatState(analysis: IntentAnalysisChat) {
  const stopped = analysis.view.machineStatus === "failed" || analysis.view.machineStatus === "passed";
  const active = analysis.view.machineStatus === "starting" || analysis.view.machineStatus === "running";
  return {
    followKey: analysis.view.executionId || analysis.view.canvasId || "analysis",
    active,
    showLiveWork: active || analysis.view.machineStatus === "queued",
    historyLength: analysis.historyLength ?? analysis.view.messages.length,
    showSurvey: hasPendingPlanningQuestions(analysis.view),
    progressLabel:
      analysis.mode === "assistant" ? "Working…" : analysis.canTogglePlan ? undefined : "Creating the first plan…",
    placeholder:
      analysis.composerPlaceholder ??
      (analysis.mode === "assistant"
        ? "Message the task assistant"
        : !analysis.canSend && stopped
          ? ANALYSIS_PLANNING_COPY.stopped
          : ANALYSIS_PLANNING_COPY.composerPlaceholder),
  };
}

function AnalysisRequestChat({
  description,
  files,
  analysis,
  source,
}: WorkOrderIntentRequestProps & { analysis: IntentAnalysisChat }) {
  const state = analysisRequestChatState(analysis);
  const chatSolo = !analysis.planPaneOpen;
  const chatColumnClass = SPLIT_RUN_CHAT_COLUMN_CLASSNAME;
  const follow = useFollowLogScroll<HTMLDivElement>(state.followKey, state.historyLength, {
    resumeOnBottom: true,
  });
  const chipsWorking =
    !analysis.planningFailure &&
    !analysis.creditVerdict &&
    composerChipsWorking({
      isAnalyzing: analysis.isAnalyzing,
      score: analysis.clarity?.score ?? analysis.confidence?.score,
      machineStatus: analysis.view.machineStatus,
    });
  const images = useAnalysisComposerImages({
    disabled: !analysis.canSend,
    onUploadFiles: analysis.onUploadFiles,
    markdown: analysis.composer ?? "",
  });
  const transcriptFiles = mergeAnalysisTranscriptFiles(files, images.transcriptFiles);
  const runPlacement = useChatRunPlacement(analysis.view.messages);
  const surveyPinned = runPlacement !== null;

  return (
    <div className="flex min-h-0 flex-1 flex-col" data-testid="split-run-intent-chat">
      <div className="relative min-h-0 flex-1">
        <div
          ref={follow.scrollRef}
          onScroll={follow.onScroll}
          className={cn("absolute inset-0", SPLIT_RUN_CHAT_SCROLLBAR_GUTTER_CLASSNAME)}
          data-testid="split-run-intent-chat-log"
        >
          <div className={cn(chatColumnClass, chatSolo ? "py-6" : "py-3")} data-testid="split-run-intent-chat-column">
            {analysis.leading}
            <ChatMessageTimestamp createdAt={analysis.requestCreatedAt} align="end">
              <RequestMessage description={description} files={files} source={source} asChat />
            </ChatMessageTimestamp>
            <ChatTaskRuns placement={runPlacement} slot="beforeMessages" />
            {analysis.transcript ?? (
              <WorkOrderIntentTranscript
                messages={analysis.view.messages}
                organizationId={analysis.organizationId}
                streaming={state.active}
                files={transcriptFiles}
                activities={analysis.view.activities}
                afterMessage={runsAfterMessage(runPlacement)}
              />
            )}
            {state.showLiveWork ? (
              <AnalysisLiveWork
                machineStatus={analysis.view.machineStatus}
                runnerState={analysis.view.runnerState}
                blockedByParallelismLimit={analysis.view.blockedByParallelismLimit}
                organizationId={analysis.organizationId}
                canvasId={analysis.view.canvasId}
                executionId={analysis.view.executionId}
                activities={analysis.view.activities}
                progressLabel={state.progressLabel}
                assistant={analysis.mode === "assistant"}
              />
            ) : null}
            <PlanningFailureAlert
              failure={analysis.planningFailure}
              organizationId={analysis.organizationId}
              canEditModel={analysis.canEditPlanningModel}
              hasSession={analysis.planningSessionExists}
            />
            <AnalysisPlanControls analysis={analysis} chipsWorking={chipsWorking} position="conversation" />
            <ChatTaskRuns placement={runPlacement} slot="trailing" />
            {surveyPinned ? null : <ChatSurvey analysis={analysis} show={state.showSurvey} />}
          </div>
        </div>
        {follow.showJumpToLatest ? (
          <JumpToLatestPill onJumpToLatest={() => follow.setFollowing(true)} testId="split-run-intent-older" />
        ) : null}
      </div>
      {surveyPinned ? <PinnedChatSurvey analysis={analysis} show={state.showSurvey} chatSolo={chatSolo} /> : null}
      {!state.showSurvey ? (
        <AnalysisComposer
          analysis={analysis}
          images={images}
          chipsWorking={chipsWorking}
          placeholder={state.placeholder}
          chatSolo={chatSolo}
          chatColumnClass={chatColumnClass}
        />
      ) : null}
      {analysis.composerError ? (
        <p
          role="alert"
          className={cn(chatColumnClass, "sp-error-shake pb-2 text-[12px] text-destructive")}
          data-testid="split-run-intent-chat-error"
        >
          {analysis.composerError}
        </p>
      ) : null}
      <PlanningImplementationControls
        startDiscouraged={analysis.startDiscouraged}
        modelSelect={analysis.modelSelect}
        actions={analysis.closedDecision}
      />
    </div>
  );
}

function useAnalysisComposerDictation(composer: string, onComposerChange: (next: string) => void) {
  const composerRef = useRef(composer);
  composerRef.current = composer;
  const fieldRef = useRef<SpokenPhraseField>({
    getValue: () => composerRef.current,
    setValue: onComposerChange,
  });
  fieldRef.current = {
    getValue: () => composerRef.current,
    setValue: (next) => {
      composerRef.current = next;
      onComposerChange(next);
    },
  };
  return { composerRef, dictation: useSpokenPhraseDictation(fieldRef) };
}

function AnalysisComposer({
  analysis,
  images,
  placeholder,
  chatSolo,
  chatColumnClass,
  chipsWorking,
}: {
  analysis: IntentAnalysisChat;
  images: ReturnType<typeof useAnalysisComposerImages>;
  placeholder: string;
  chatSolo: boolean;
  chatColumnClass: string;
  chipsWorking: boolean;
}) {
  const canSubmit = analysis.canSend && Boolean(analysis.composer.trim() || images.pending.length);
  const { composerRef, dictation } = useAnalysisComposerDictation(analysis.composer, analysis.onComposerChange);
  const send = async () => {
    if (!canSubmit) {
      return;
    }
    dictation.stop();
    const pending = images.takePending();
    const result = await analysis.onSend(appendUploadedWorkOrderImages(analysis.composer, pending));
    if (result === false) {
      images.restorePending(pending);
    }
  };
  const handleSubmit = (event: FormEvent) => {
    event.preventDefault();
    void send();
  };

  return (
    <div
      className={cn(chatColumnClass, SPLIT_RUN_CHAT_SCROLLBAR_GUTTER_CLASSNAME, "shrink-0", chatSolo ? "pb-4" : "pb-2")}
      data-testid="split-run-intent-chat-column"
    >
      <form
        className={cn(
          SPLIT_RUN_INTENT_PANE_FOOTER_CLASSNAME,
          "w-full flex-col items-stretch justify-center border-0 bg-transparent px-0 pt-0 pb-0",
        )}
        onSubmit={handleSubmit}
      >
        <Label htmlFor="split-run-intent-composer" className="sr-only">
          {placeholder}
        </Label>
        <div className="flex flex-col gap-2">
          <AnalysisPlanControls analysis={analysis} chipsWorking={chipsWorking} position="composer" />
          {analysis.composerContext}
          <AnalysisComposerField
            analysis={analysis}
            images={images}
            dictation={dictation}
            placeholder={placeholder}
            canSubmit={canSubmit}
            composerRef={composerRef}
            onSend={() => void send()}
          />
        </div>
      </form>
    </div>
  );
}

const COMPOSER_CARD_CLASSNAME =
  "h-auto overflow-visible rounded-xl border-border bg-background shadow-none has-[[data-slot=input-group-control]:focus]:ring-0";

function AnalysisComposerField({
  analysis,
  images,
  dictation,
  placeholder,
  canSubmit,
  composerRef,
  onSend,
}: {
  analysis: IntentAnalysisChat;
  images: ReturnType<typeof useAnalysisComposerImages>;
  dictation: UseSpeechDictationResult;
  placeholder: string;
  canSubmit: boolean;
  composerRef: { current: string };
  onSend: () => void;
}) {
  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const skillKeyboardRef = useRef<((event: KeyboardEvent) => boolean) | null>(null);
  const [cursor, setCursor] = useState(0);
  const insertSkill = (next: { value: string; cursor: number }) => {
    composerRef.current = next.value;
    analysis.onComposerChange(next.value);
    setCursor(next.cursor);
    requestAnimationFrame(() => {
      const textarea = textareaRef.current;
      if (!textarea) {
        return;
      }
      textarea.focus();
      textarea.setSelectionRange(next.cursor, next.cursor);
    });
  };

  return (
    <div className="relative">
      {analysis.factoryId ? (
        <SkillSlashFieldOverlay
          organizationId={analysis.organizationId}
          factoryId={analysis.factoryId}
          value={analysis.composer ?? ""}
          cursor={cursor}
          onInsert={insertSkill}
          keyboardRef={skillKeyboardRef}
        />
      ) : null}
      <InputGroup className={COMPOSER_CARD_CLASSNAME} data-testid="split-run-intent-composer-card">
        <InputGroupTextarea
          ref={textareaRef}
          id="split-run-intent-composer"
          data-testid="split-run-intent-composer"
          value={analysis.composer}
          placeholder={placeholder}
          disabled={!analysis.canSend}
          onChange={(event) => {
            composerRef.current = event.target.value;
            analysis.onComposerChange(event.target.value);
            setCursor(event.target.selectionStart);
          }}
          onSelect={(event) => setCursor(event.currentTarget.selectionStart)}
          onPaste={(event) => {
            const hosted = hostedVideoFromClipboard(event.clipboardData.getData("text/plain"));
            if (hosted) {
              event.preventDefault();
              addAnalysisHostedVideo(analysis, images.pending, hosted);
              return;
            }
            images.handlePaste(event);
          }}
          onKeyDown={(event) => {
            if (skillKeyboardRef.current?.(event)) {
              return;
            }
            if (event.key === "Enter" && !event.shiftKey) {
              event.preventDefault();
              onSend();
            }
          }}
          className="min-h-[4.2rem] py-2 text-[13px]"
          rows={2}
        />
        <InputGroupAddon
          align="block-end"
          className="flex-col items-stretch justify-start gap-2 overflow-visible pb-1.5"
        >
          <CreateWorkOrderRequestPreviewRow
            images={images.previewImages}
            files={images.pendingFiles}
            onRemove={images.remove}
          />
          <div className="flex w-full items-center justify-between gap-3">
            <AnalysisComposerAddons analysis={analysis} images={images} dictation={dictation} />
            <div className="flex items-center gap-1.5">
              <Kbd className="hidden sm:inline-flex" data-testid="split-run-intent-composer-kbd">
                {ANALYSIS_PLANNING_COPY.sendShortcut}
              </Kbd>
              <InputGroupButton
                type="submit"
                variant="default"
                size="icon-sm"
                className="rounded-full"
                disabled={!canSubmit}
                aria-label={ANALYSIS_PLANNING_COPY.send}
                data-testid="split-run-intent-composer-send"
              >
                <ArrowUp className="size-4" aria-hidden />
              </InputGroupButton>
            </div>
          </div>
        </InputGroupAddon>
      </InputGroup>
    </div>
  );
}

function AnalysisComposerAddons({
  analysis,
  images,
  dictation,
}: {
  analysis: IntentAnalysisChat;
  images: ReturnType<typeof useAnalysisComposerImages>;
  dictation: UseSpeechDictationResult;
}) {
  return (
    <div className="flex min-w-0 items-center gap-2">
      {analysis.onUploadFiles ? (
        <CreateWorkOrderRequestAttachButton
          accept={WORK_ORDER_FILE_ACCEPT}
          disabled={!images.canAttach}
          onAttach={(files) => void images.attach(files)}
        />
      ) : null}
      <HostedVideoLinkField
        disabled={!analysis.canSend}
        onAdd={(video) => addAnalysisHostedVideo(analysis, images.pending, video)}
      />
      <DictateButton dictation={dictation} copy={ANALYSIS_PLANNING_COPY} disabled={!analysis.canSend} />
    </div>
  );
}

function ChatSurvey({ analysis, show }: { analysis: IntentAnalysisChat; show: boolean }) {
  if (!show || !analysis.view.survey) return null;
  return (
    <WorkOrderIntentSurvey
      survey={analysis.view.survey}
      onSubmit={analysis.onSubmitSurvey}
      disabled={!analysis.canSend}
    />
  );
}

/** The stage board design pins the survey in the composer slot; the classic chat keeps it in the log. */
function PinnedChatSurvey({
  analysis,
  show,
  chatSolo,
}: {
  analysis: IntentAnalysisChat;
  show: boolean;
  chatSolo: boolean;
}) {
  if (!show) return null;
  return (
    <div
      className={cn(
        SPLIT_RUN_CHAT_COLUMN_CLASSNAME,
        SPLIT_RUN_CHAT_SCROLLBAR_GUTTER_CLASSNAME,
        "max-h-[50vh] shrink-0 overflow-y-auto",
        chatSolo ? "pb-4" : "pb-2",
      )}
      data-testid="split-run-intent-survey-slot"
    >
      <ChatSurvey analysis={analysis} show />
    </div>
  );
}

function ChatTaskRuns({
  runs,
  placement,
  slot,
}: {
  runs?: FactoriesFactoryStageRun[];
  placement?: ChatRunPlacement | null;
  slot?: "beforeMessages" | "trailing";
}) {
  const shown = slot ? placement?.[slot] : runs;
  if (!shown?.length) return null;
  return <TaskRunRows runs={shown} variant="chat" />;
}

function runsAfterMessage(placement: ChatRunPlacement | null) {
  if (!placement) return undefined;
  return (messageId: string) => <ChatTaskRuns runs={placement.afterMessage.get(messageId)} />;
}
