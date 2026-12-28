import type { ReactNode } from "react";

import type { CanvasesCanvasRun, FactoriesFactory } from "@/api-client";

import { latestBacklogAnalysisRun, planningRunFailure, type BacklogAnalysisRun } from "../../lib/backlogAnalysis";
import { isActiveCanvasRun } from "../../lib/workOrderPullRequest";
import { SPLIT_RUN_ANALYZING_NOTE } from "./splitRunFooter";
import type { CreateWithAgentMachineStatus, CreateWithAgentView } from "../createWithAgentTypes";
import { factoryShowsClarity, factoryShowsConfidence } from "../planningSettingsModel";
import type { IntentAnalysisChat } from "./intentAnalysisChat";
import type { SplitRunFixture } from "./splitRunMocks";

/**
 * Plan panel for a Planning draft. Scores, the plan, Start, and the latest
 * run come from the task. This does not read a planning session.
 */
export function planPanelChat(args: {
  organizationId?: string;
  factoryId?: string;
  factory?: FactoriesFactory | null;
  fixture: SplitRunFixture;
  analysisRuns?: BacklogAnalysisRun[];
  modelSelect?: ReactNode;
  canUpdate?: boolean;
}): IntentAnalysisChat | undefined {
  if (args.fixture.footer.kind !== "draft") {
    return undefined;
  }
  const latest = latestBacklogAnalysisRun(args.analysisRuns ?? []);
  const noteAnalyzing = args.fixture.footer.note?.headline === SPLIT_RUN_ANALYZING_NOTE.headline;
  const view = planPanelView(latest, noteAnalyzing);
  return {
    organizationId: args.organizationId ?? "",
    factoryId: args.factoryId,
    view,
    composer: "",
    planningFailure: planningRunFailure(latest?.run),
    canEditPlanningModel: args.canUpdate,
    planningSessionExists: false,
    canSend: false,
    onComposerChange: () => undefined,
    onSend: () => undefined,
    onSubmitSurvey: () => undefined,
    requestCreatedAt: args.fixture.phases.find((phase) => phase.id === "backlog")?.startedAt,
    modelSelect: args.modelSelect,
    showClarity: factoryShowsClarity(args.factory),
    showConfidence: factoryShowsConfidence(args.factory),
    isAnalyzing: view.machineStatus === "running" || view.machineStatus === "starting",
  };
}

function planPanelView(latest: BacklogAnalysisRun | undefined, noteAnalyzing: boolean): CreateWithAgentView {
  const run = latest?.run;
  const machineStatus = planPanelMachineStatus(run, noteAnalyzing);
  return {
    repository: "",
    machineStatus,
    runnerState: planPanelRunnerState(run, machineStatus),
    canvasId: latest?.canvasId ?? "",
    canvasRunId: run?.id ?? "",
    executionId: firstExecutionId(run),
    messages: [],
    composer: "",
    created: [],
    right: { kind: "empty" },
    endConfirmOpen: false,
    selectableModelKey: "",
    refining: false,
    turnEnded: run ? !isActiveCanvasRun(run) : !noteAnalyzing,
  };
}

function planPanelMachineStatus(
  run: CanvasesCanvasRun | undefined,
  noteAnalyzing: boolean,
): CreateWithAgentMachineStatus {
  if (!run) {
    return noteAnalyzing ? "running" : "passed";
  }
  if ((run.queueItems?.length ?? 0) > 0 || run.state === "STATE_PENDING") {
    return "queued";
  }
  if (run.state === "STATE_STARTED" || run.state === "STATE_CANCELLING") {
    return "running";
  }
  if (run.result === "RESULT_FAILED") {
    return "failed";
  }
  return "passed";
}

function planPanelRunnerState(
  run: CanvasesCanvasRun | undefined,
  machineStatus: CreateWithAgentMachineStatus,
): string | undefined {
  if (machineStatus !== "queued" || !run) {
    return undefined;
  }
  if ((run.queueItems?.length ?? 0) > 0) {
    return "queued";
  }
  return "pending";
}

function firstExecutionId(run: CanvasesCanvasRun | undefined): string {
  const execution = run?.executions?.find((item) => item.id);
  return execution?.id ?? "";
}
