import type { ReactNode } from "react";

import { cn } from "@/lib/utils";

import type { FilesFile } from "@/api-client";

import { AnalysisPlanControls } from "./AnalysisPlanControls";
import { AnalysisLiveWork } from "./IntentAnalysisLiveWork";
import { PlanningFailureAlert } from "./PlanningFailureAlert";
import { PlanningImplementationControls } from "./PlanningImplementationControls";
import type { IntentAnalysisChat } from "./intentAnalysisChat";
import { composerChipsWorking } from "./planChipStatus";
import { SPLIT_RUN_CHAT_COLUMN_CLASSNAME } from "./splitRunPopupModel";
import type { SplitRunSource } from "./splitRunSource";
import { RequestMessage } from "./WorkOrderIntentRequestMessage";
import { WorkOrderSplitRunSource } from "./WorkOrderSplitRunSource";

export type { IntentAnalysisChat };

/** Renders the task chat with the task content above its messages and controls above its composer. */
export type RenderConversation = (slots: { leading: ReactNode; footer?: ReactNode }) => ReactNode;

type WorkOrderIntentRequestProps = {
  title: string;
  description: string;
  files?: FilesFile[];
  analysis?: IntentAnalysisChat;
  source?: SplitRunSource;
  renderConversation?: RenderConversation;
};

/** The left pane is the plan. Messages live in task chat. */
export function WorkOrderIntentRequest({
  title,
  description,
  files,
  analysis,
  source,
  renderConversation,
}: WorkOrderIntentRequestProps) {
  if (analysis) {
    return (
      <PlanPanel
        analysis={analysis}
        description={description}
        files={files}
        source={source}
        renderConversation={renderConversation}
      />
    );
  }
  if (renderConversation) {
    return renderConversation({
      leading: (
        <div className={cn(SPLIT_RUN_CHAT_COLUMN_CLASSNAME, "py-3")}>
          <RequestMessage description={description} files={files} source={source} />
        </div>
      ),
    });
  }
  return (
    <>
      <RequestHeader title={title} />
      <RequestMessage description={description} files={files} source={source} />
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

function PlanPanel({
  analysis,
  description,
  files,
  source,
  renderConversation,
}: {
  analysis: IntentAnalysisChat;
  description: string;
  files?: FilesFile[];
  source?: SplitRunSource;
  renderConversation?: RenderConversation;
}) {
  const chipsWorking = composerChipsWorking({
    isAnalyzing: analysis.isAnalyzing,
    score: analysis.clarity?.score ?? analysis.confidence?.score,
    machineStatus: analysis.view.machineStatus,
  });
  const content = (
    <>
      {source ? <WorkOrderSplitRunSource source={source} compact /> : null}
      <RequestMessage description={description} files={files} />
      <PlanningFailureAlert
        failure={analysis.planningFailure}
        organizationId={analysis.organizationId}
        canEditModel={analysis.canEditPlanningModel}
      />
      {analysis.view.machineStatus === "queued" ? (
        <AnalysisLiveWork
          machineStatus="queued"
          runnerState={analysis.view.runnerState}
          blockedByParallelismLimit={analysis.view.blockedByParallelismLimit}
          organizationId={analysis.organizationId}
        />
      ) : null}
      <AnalysisPlanControls analysis={analysis} chipsWorking={chipsWorking} position="conversation" />
    </>
  );
  const controls = (
    <PlanningImplementationControls
      startDiscouraged={analysis.startDiscouraged}
      modelSelect={analysis.modelSelect}
      actions={analysis.closedDecision}
    />
  );
  if (renderConversation) {
    return (
      <div className="flex min-h-0 flex-1 flex-col" data-testid="split-run-plan-panel">
        {renderConversation({
          leading: <div className={cn(SPLIT_RUN_CHAT_COLUMN_CLASSNAME, "py-3")}>{content}</div>,
          footer: controls,
        })}
      </div>
    );
  }
  return (
    <div className="flex min-h-0 flex-1 flex-col" data-testid="split-run-plan-panel">
      <div className={cn(SPLIT_RUN_CHAT_COLUMN_CLASSNAME, "min-h-0 flex-1 overflow-y-auto py-3")}>{content}</div>
      {controls}
    </div>
  );
}
