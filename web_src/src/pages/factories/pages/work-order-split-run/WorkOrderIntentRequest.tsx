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

type WorkOrderIntentRequestProps = {
  title: string;
  description: string;
  files?: FilesFile[];
  analysis?: IntentAnalysisChat;
  source?: SplitRunSource;
};

/** The left pane is the plan. Messages live in task chat. */
export function WorkOrderIntentRequest({ title, description, files, analysis, source }: WorkOrderIntentRequestProps) {
  if (analysis) {
    return <PlanPanel analysis={analysis} description={description} files={files} source={source} />;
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
}: {
  analysis: IntentAnalysisChat;
  description: string;
  files?: FilesFile[];
  source?: SplitRunSource;
}) {
  const chipsWorking = composerChipsWorking({
    isAnalyzing: analysis.isAnalyzing,
    score: analysis.clarity?.score ?? analysis.confidence?.score,
    machineStatus: analysis.view.machineStatus,
  });
  return (
    <div className="flex min-h-0 flex-1 flex-col" data-testid="split-run-plan-panel">
      <div className={cn(SPLIT_RUN_CHAT_COLUMN_CLASSNAME, "min-h-0 flex-1 overflow-y-auto py-3")}>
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
      </div>
      <PlanningImplementationControls
        startDiscouraged={analysis.startDiscouraged}
        modelSelect={analysis.modelSelect}
        actions={analysis.closedDecision}
      />
    </div>
  );
}
