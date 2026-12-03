import type { FactoriesWorkOrderEvent, FactoriesWorkOrderArtifact } from "@/api-client";
import type { BacklogAnalysisRun } from "../../lib/backlogAnalysis";
import type { WorkOrderCheckPresentation } from "../../lib/workOrderChecks";
import { pullRequestFromEventPayload, statusForCanvasRun } from "../../lib/workOrderPullRequest";
import type { CreateWithAgentMessage } from "../createWithAgentTypes";
import { streamArtifactIndexFromEvents } from "./attachStreamArtifacts";
import type { SplitRunPhase, SplitRunStreamLine } from "./splitRunMocks";

export type ChatRun = { phase: SplitRunPhase; needsAnswer: boolean };
export type ChatHistoryEntry =
  | { kind: "message"; id: string; at: number; message: CreateWithAgentMessage; source?: string; needsAnswer?: boolean }
  | { kind: "runs"; id: string; at: number; runs: ChatRun[] };

/** Task events are snapshots. Never overlay the task's current outputs onto an older run. */
export function chatRunSnapshots(
  phases: SplitRunPhase[],
  events: FactoriesWorkOrderEvent[],
  liveArtifacts: FactoriesWorkOrderArtifact[] = [],
): SplitRunPhase[] {
  const artifacts = runArtifactSnapshots(events, liveArtifacts);
  const checks = new Map<string, Map<string, WorkOrderCheckPresentation>>();
  const pullRequests = new Map<string, Map<string, SplitRunStreamLine>>();
  for (const event of [...events].sort((a, b) => timestamp(a.timestamp) - timestamp(b.timestamp))) {
    indexPullRequestSnapshot(pullRequests, event);
    indexCheckSnapshot(checks, event);
  }
  return phases.map((phase) => ({
    ...phase,
    artifacts: artifacts.get(phase.runId ?? "") ?? [],
    checks: [...(checks.get(phase.runId ?? "")?.values() ?? [])],
    stream: [
      ...phase.stream.map((line) => ({ ...line, artifact: undefined, pullRequest: undefined })),
      ...(pullRequests.get(phase.runId ?? "")?.values() ?? []),
    ],
  }));
}

function runArtifactSnapshots(events: FactoriesWorkOrderEvent[], liveArtifacts: FactoriesWorkOrderArtifact[]) {
  const attributed = events.map((event) => {
    if (event.type !== "order.artifact.added") return event;
    const payload = event.event as { run?: { id?: string }; artifact?: { data?: { canvasRunId?: string } } };
    const id = payload?.run?.id ?? payload?.artifact?.data?.canvasRunId;
    return id ? { ...event, event: { ...event.event, run: { id } } } : event;
  });
  const snapshots = streamArtifactIndexFromEvents(attributed, undefined).byRunId;
  // A live artifact can update only the run explicitly recorded in its data.
  // In particular, the current plan must never replace an earlier run's plan.
  for (const [runId, current] of streamArtifactIndexFromEvents([], liveArtifacts).byRunId) {
    const merged = new Map((snapshots.get(runId) ?? []).map((artifact) => [artifact.id, artifact]));
    for (const artifact of current) merged.set(artifact.id, artifact);
    snapshots.set(runId, [...merged.values()]);
  }
  return snapshots;
}

function indexPullRequestSnapshot(index: Map<string, Map<string, SplitRunStreamLine>>, event: FactoriesWorkOrderEvent) {
  if (event.type !== "order.pull_request.added" && event.type !== "order.pull_request.updated") return;
  const payload = event.event as {
    run?: { id?: string };
    pullRequest?: Parameters<typeof pullRequestFromEventPayload>[0];
  };
  if (!payload?.run?.id || !payload.pullRequest?.id) return;
  const outputs = index.get(payload.run.id) ?? new Map<string, SplitRunStreamLine>();
  outputs.set(payload.pullRequest.id, {
    id: payload.pullRequest.id,
    at: event.timestamp ?? "",
    componentName: "Pull request",
    status: "passed",
    pullRequest: pullRequestFromEventPayload(payload.pullRequest),
  });
  index.set(payload.run.id, outputs);
}

function indexCheckSnapshot(
  index: Map<string, Map<string, WorkOrderCheckPresentation>>,
  event: FactoriesWorkOrderEvent,
) {
  if (event.type !== "order.check.reported") return;
  const payload = event.event as { run?: { id?: string }; check?: Partial<WorkOrderCheckPresentation> };
  const runId = payload?.run?.id;
  const check = payload?.check;
  if (!runId || !check?.name || check.score == null || check.maxScore == null) return;
  const key = check.id || `${check.repository ?? ""}:${check.key ?? check.name}`;
  const runChecks = index.get(runId) ?? new Map<string, WorkOrderCheckPresentation>();
  runChecks.set(key, {
    ...check,
    id: key,
    name: check.name,
    score: check.score,
    maxScore: check.maxScore,
    level: check.level ?? "neutral",
    runId,
    updatedAt: event.timestamp,
  });
  index.set(runId, runChecks);
}

/** Planning is aggregated in Timeline. Chat shows each attempt separately. */
export function chatPlanningRuns(phases: SplitRunPhase[], attempts: BacklogAnalysisRun[]): SplitRunPhase[] {
  if (!attempts.length) return phases;
  const canvasIds = new Set(attempts.map((attempt) => attempt.canvasId));
  const separate = attempts
    .filter((attempt) => attempt.run.id)
    .map(
      ({ canvasId, run }): SplitRunPhase => ({
        id: `chat-${run.id}`,
        appId: canvasId,
        runId: run.id,
        name: "Planning",
        componentName: "Planning",
        status: statusForCanvasRun(run),
        startedAt: run.createdAt,
        endedAt: run.finishedAt,
        duration: "",
        artifacts: [],
        stream: [],
        canvasSteps: [],
        costCents: run.costCents,
        totalTokens: run.totalTokens,
      }),
    );
  return [...phases.filter((phase) => !canvasIds.has(phase.appId ?? "")), ...separate];
}

export function taskChatHistory({
  phases,
  messages,
  planningMessages = [],
  pendingPlanningRunId,
  assistantCanvasId,
}: {
  phases: SplitRunPhase[];
  messages: CreateWithAgentMessage[];
  planningMessages?: CreateWithAgentMessage[];
  planningCanvasId?: string;
  pendingPlanningRunId?: string;
  assistantCanvasId?: string;
}): ChatHistoryEntry[] {
  const unique = new Map<string, SplitRunPhase>();
  for (const phase of phases) {
    if (!phase.runId || !phase.appId || phase.appId === assistantCanvasId) continue;
    unique.set(`${phase.appId}:${phase.runId}`, phase);
  }
  const runs = [...unique.values()].sort((a, b) => timestamp(a.startedAt) - timestamp(b.startedAt));
  const conversation = [
    ...messages,
    ...planningMessages.map((message) => ({ ...message, id: `planning-${message.id}` })),
  ];
  const entries: ChatHistoryEntry[] = runs.map((phase) => ({
    kind: "runs",
    id: phase.id,
    at: timestamp(phase.startedAt),
    runs: [{ phase, needsAnswer: phase.runId === pendingPlanningRunId }],
  }));
  const lastPlanningMessage = planningMessages
    .filter((message) => message.kind === "text" && message.role === "agent")
    .at(-1);
  entries.push(
    ...conversation
      .filter((message) => message.kind === "text")
      .map(
        (message): ChatHistoryEntry => ({
          kind: "message",
          id: message.id,
          at: message.createdAtMs ?? Number.MAX_SAFE_INTEGER,
          message,
          source: message.id.startsWith("planning-") ? "Planning" : undefined,
          needsAnswer: Boolean(pendingPlanningRunId && message.id === `planning-${lastPlanningMessage?.id}`),
        }),
      ),
  );
  entries.sort((a, b) => a.at - b.at);
  return groupFinishedRuns(entries);
}

function groupFinishedRuns(entries: ChatHistoryEntry[]): ChatHistoryEntry[] {
  const grouped: ChatHistoryEntry[] = [];
  for (const entry of entries) {
    const previous = grouped.at(-1);
    if (
      entry.kind === "runs" &&
      previous?.kind === "runs" &&
      entry.runs.every(canCollapse) &&
      previous.runs.every(canCollapse)
    ) {
      previous.runs.push(...entry.runs);
    } else {
      grouped.push(entry);
    }
  }
  return grouped;
}

function canCollapse(run: ChatRun): boolean {
  return !run.needsAnswer && (run.phase.status === "passed" || run.phase.status === "cancelled");
}

function timestamp(value?: string): number {
  return Date.parse(value ?? "") || 0;
}
