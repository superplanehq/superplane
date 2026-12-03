import { useState, type ReactNode } from "react";
import type { FilesFile, CanvasesCanvasRun } from "@/api-client";
import type { BacklogAnalysisRun } from "../../lib/backlogAnalysis";
import { useFactoryBacklogAnalysis } from "@/hooks/useBacklogAnalysisRuns";
import { useWorkOrderEvents, useWorkOrderArtifacts } from "@/hooks/useFactoryData";
import { Button } from "@/components/ui/button";
import { flattenWorkOrderEventsPages } from "../../lib/workOrderEventsPagination";
import { TaskChatHistory } from "./TaskChatHistory";
import { chatPlanningRuns, chatRunSnapshots, taskChatHistory } from "./taskChatHistoryModel";
import type { SplitRunPhase } from "./splitRunMocks";
import { hasPendingPlanningQuestions } from "./planningReviewState";
import { WorkOrderIntentSurvey } from "./WorkOrderIntentSurvey";
import { useWorkOrderFileUpload } from "@/hooks/useWorkOrderFileUpload";
import { WorkOrderIntentRequest } from "./WorkOrderIntentRequest";
import { useAnalysisPlanningSession } from "./useAnalysisPlanningSession";
import type { SplitRunSource } from "./splitRunSource";

type TaskAssistantChatProps = {
  organizationId: string;
  factoryId: string;
  workOrderId: string;
  title: string;
  description: string;
  files?: FilesFile[];
  source?: SplitRunSource;
  canUpdate: boolean;
  phases: SplitRunPhase[];
  footer?: ReactNode;
  factoryKey?: string;
  orderNumber?: string;
};

export function TaskAssistantChat({
  organizationId,
  factoryId,
  workOrderId,
  title,
  description,
  files,
  source,
  canUpdate,
  phases,
  footer,
  factoryKey,
  orderNumber,
}: TaskAssistantChatProps) {
  const [replyToPlanning, setReplyToPlanning] = useState(false);
  const uploads = useWorkOrderFileUpload({ organizationId, factoryId, orderId: workOrderId });
  const chat = useAnalysisPlanningSession({
    organizationId,
    factoryId,
    workOrderId,
    enabled: true,
    canUpdate,
    assistant: true,
    uploadFiles: uploads.uploadFiles,
    isUploading: uploads.isUploading,
  });
  const planning = useAnalysisPlanningSession({
    organizationId,
    factoryId,
    workOrderId,
    enabled: true,
    canUpdate,
    refinementCanStart: true,
    uploadFiles: uploads.uploadFiles,
    isUploading: uploads.isUploading,
  });
  const backlog = useFactoryBacklogAnalysis(organizationId, factoryId);
  const events = useWorkOrderEvents(organizationId, factoryId, workOrderId);
  const artifacts = useWorkOrderArtifacts(organizationId, factoryId, workOrderId);
  const attempts = includeSessionRun(
    backlog.runsByWorkOrder.get(workOrderId) ?? [],
    planning.run,
    planning.view.canvasId,
    workOrderId,
  );
  const pendingQuestion = hasPendingPlanningQuestions(planning.view);
  const entries = taskChatHistory({
    phases: chatRunSnapshots(
      chatPlanningRuns(phases, attempts),
      flattenWorkOrderEventsPages(events.data?.pages),
      artifacts.data,
    ),
    messages: chat.view.messages,
    planningMessages: planning.view.messages,
    planningCanvasId: planning.view.canvasId,
    pendingPlanningRunId: pendingQuestion ? planning.view.canvasRunId : undefined,
    assistantCanvasId: chat.view.canvasId,
  });
  const composer = replyToPlanning ? planning : chat;
  if (chat.queryError)
    return (
      <p role="alert" className="p-5 text-sm text-destructive">
        The conversation did not load. Refresh the page to try again.
      </p>
    );
  return (
    <>
      <WorkOrderIntentRequest
        title={title}
        description={description}
        files={files}
        source={source}
        analysis={{
          ...chat,
          mode: "assistant",
          composer: composer.composer,
          composerError: composer.composerError,
          canSend: composer.canSend,
          onComposerChange: composer.onComposerChange,
          onSend: async (text) => {
            const sent = await composer.onSend(text);
            if (sent) setReplyToPlanning(false);
            return sent;
          },
          composerPlaceholder: replyToPlanning ? "Ask Planning to update the plan or checks" : undefined,
          composerContext:
            canUpdate && planning.session ? (
              <PlanningReplyTarget selected={replyToPlanning} onChange={() => setReplyToPlanning(!replyToPlanning)} />
            ) : undefined,
          planningSessionExists: Boolean(chat.session),
          historyLength: entries.length + chat.view.messages.length,
          transcript: (
            <TaskConversation
              entries={entries}
              events={events}
              planning={planning}
              chat={chat}
              pendingQuestion={pendingQuestion}
              organizationId={organizationId}
              files={files}
              factoryKey={factoryKey}
              orderNumber={orderNumber}
              canUpdate={canUpdate}
              onReply={() => setReplyToPlanning(true)}
            />
          ),
        }}
      />
      {footer}
    </>
  );
}

function PlanningReplyTarget({ selected, onChange }: { selected: boolean; onChange: () => void }) {
  return (
    <div className="flex items-center justify-between gap-2 text-xs text-muted-foreground">
      <span>
        {selected
          ? "To Planning · Your reply continues this conversation."
          : "Message the task assistant, or request an update from Planning."}
      </span>
      <Button type="button" variant="ghost" size="sm" onClick={onChange}>
        {selected ? "Cancel" : "Update plan"}
      </Button>
    </div>
  );
}

function TaskConversation({
  entries,
  events,
  planning,
  chat,
  pendingQuestion,
  organizationId,
  files,
  factoryKey,
  orderNumber,
  canUpdate,
  onReply,
}: {
  entries: ReturnType<typeof taskChatHistory>;
  events: ReturnType<typeof useWorkOrderEvents>;
  planning: ReturnType<typeof useAnalysisPlanningSession>;
  chat: ReturnType<typeof useAnalysisPlanningSession>;
  pendingQuestion: boolean;
  organizationId: string;
  files?: FilesFile[];
  factoryKey?: string;
  orderNumber?: string;
  canUpdate: boolean;
  onReply: () => void;
}) {
  return (
    <>
      <HistoryPages events={events} />
      {planning.composerError ? (
        <p role="alert" className="text-sm text-destructive">
          {planning.composerError}
        </p>
      ) : null}
      {pendingQuestion &&
      planning.view.survey &&
      !entries.some((entry) => entry.kind === "message" && entry.needsAnswer) ? (
        <div aria-label="Planning question">
          <p className="text-xs font-medium text-muted-foreground">Planning</p>
          <WorkOrderIntentSurvey
            survey={planning.view.survey}
            onSubmit={planning.onSubmitSurvey}
            disabled={!planning.canSend}
          />
        </div>
      ) : null}
      <TaskChatHistory
        entries={entries}
        organizationId={organizationId}
        files={files}
        factoryKey={factoryKey}
        orderNumber={orderNumber}
        onReply={canUpdate && planning.session ? onReply : undefined}
        activities={chat.view.activities}
        question={
          pendingQuestion && planning.view.survey ? (
            <WorkOrderIntentSurvey
              survey={planning.view.survey}
              onSubmit={planning.onSubmitSurvey}
              disabled={!planning.canSend}
            />
          ) : undefined
        }
      />
    </>
  );
}

// The workspace list is bounded. Keep idle conversations available after newer
// tasks push their runs out of that list.
function includeSessionRun(
  attempts: BacklogAnalysisRun[],
  run: CanvasesCanvasRun | undefined | null,
  canvasId: string,
  workOrderId: string,
): BacklogAnalysisRun[] {
  if (!run?.id || !canvasId || attempts.some((attempt) => attempt.run.id === run.id)) return attempts;
  return [...attempts, { canvasId, workOrderId, run }];
}

function HistoryPages({ events }: { events: ReturnType<typeof useWorkOrderEvents> }) {
  return (
    <>
      {events.hasNextPage ? (
        <Button
          variant="ghost"
          size="sm"
          disabled={events.isFetchingNextPage}
          onClick={() => void events.fetchNextPage()}
        >
          Load earlier history
        </Button>
      ) : null}
      {events.isError ? (
        <p role="alert" className="text-sm text-destructive">
          Run outputs did not load.{" "}
          <Button variant="link" onClick={() => void events.refetch()}>
            Retry
          </Button>
        </p>
      ) : null}
    </>
  );
}
