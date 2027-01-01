import type { FactoriesTaskChat, FactoriesTaskChatMessage } from "@/api-client";

export type TaskChatActionCard = {
  state: string;
  type: string;
  stage: string;
  stageName: string;
  automationName: string;
  runId: string;
  canvasId: string;
  choices: string[];
  sideEffects: string[];
};

export type TaskChatQuestionOption = {
  label: string;
  startsWork: boolean;
};

export type TaskChatQuestion = {
  prompt: string;
  options: TaskChatQuestionOption[];
  answered: string;
  recommendedOption?: string;
};

export type TaskChatQuestionCard = {
  state: string;
  automationName: string;
  questions: TaskChatQuestion[];
};

export type TaskChatTranscriptItem =
  | { kind: "message"; message: FactoriesTaskChatMessage }
  /**
   * One entry per run. `message` is the run's latest event, so the entry
   * updates in place. `start` is its first event, which names the starter.
   */
  | { kind: "run-event"; message: FactoriesTaskChatMessage; start: FactoriesTaskChatMessage; active: boolean };

const finishedRunStates = new Set(["finished", "failed", "cancelled"]);

export function mergeNewestTaskChatPage(
  current: FactoriesTaskChat | null | undefined,
  newest: FactoriesTaskChat | null | undefined,
) {
  if (!newest) return current ?? null;
  const fresh = newest.messages ?? [];
  if (!current?.messages?.length || fresh.length === 0) return newest;
  const freshIds = new Set(fresh.map((message) => message.id).filter(Boolean));
  // Without a shared message, rows can be missing between the two pages. Start
  // again from the newest page. "Load older" then gets the rest in order.
  if (!current.messages.some((message) => message.id && freshIds.has(message.id))) return newest;
  const refreshed = new Map(newest.refreshedMessages?.map((message) => [message.id, message]));
  const oldestFresh = fresh.reduce((oldest, message) => {
    const sequence = Number(message.sequence ?? 0);
    return sequence > 0 && sequence < oldest ? sequence : oldest;
  }, Number.POSITIVE_INFINITY);
  const kept = current.messages.filter((message) => {
    const sequence = Number(message.sequence ?? 0);
    return Boolean(message.id) && !freshIds.has(message.id) && sequence > 0 && sequence < oldestFresh;
  });
  return { ...newest, messages: [...kept, ...fresh].map((message) => refreshed.get(message.id) ?? message) };
}

export function taskChatCardCanChange(message: FactoriesTaskChatMessage): boolean {
  const action = taskChatActionCard(message);
  return taskChatMessagePending(message) !== null || action?.state === "queued" || action?.state === "running";
}

export function parseTaskChatData(dataJson?: string): Record<string, unknown> {
  if (!dataJson) return {};
  try {
    const value = JSON.parse(dataJson) as unknown;
    return value && typeof value === "object" ? (value as Record<string, unknown>) : {};
  } catch {
    return {};
  }
}

export function taskChatActionCard(message: FactoriesTaskChatMessage): TaskChatActionCard | null {
  if (message.kind !== "action") return null;
  const data = parseTaskChatData(message.dataJson);
  const effects = data.side_effects;
  return {
    state: stringField(data.state),
    type: stringField(data.type),
    stage: stringField(data.stage),
    stageName: stageName(data),
    automationName: stringField(data.automation_name),
    runId: stringField(data.run_id),
    canvasId: stringField(data.canvas_id),
    choices: stringList(data.choices),
    sideEffects: sideEffectLines(effects),
  };
}

export function taskChatQuestionCard(message: FactoriesTaskChatMessage): TaskChatQuestionCard | null {
  if (message.kind !== "question") return null;
  const data = parseTaskChatData(message.dataJson);
  const questions = Array.isArray(data.questions) ? data.questions : [];
  return {
    state: stringField(data.state) || "open",
    automationName: stringField(data.automation_name),
    questions: questions.map(questionOptions).filter((question) => question.prompt || question.options.length > 0),
  };
}

function questionOptions(value: unknown): TaskChatQuestion {
  if (!value || typeof value !== "object") return { prompt: "", answered: "", options: [] };
  const question = value as { prompt?: unknown; options?: unknown; answer?: unknown; recommended_option?: unknown };
  const options = Array.isArray(question.options) ? question.options : [];
  return {
    prompt: stringField(question.prompt),
    answered: stringField(question.answer),
    recommendedOption: stringField(question.recommended_option),
    options: options
      .map((option) => {
        if (!option || typeof option !== "object") return null;
        const item = option as { label?: unknown; action?: unknown };
        const label = stringField(item.label);
        if (!label) return null;
        const action = item.action && typeof item.action === "object" ? (item.action as { type?: unknown }) : null;
        return { label, startsWork: stringField(action?.type) === "start_automation" };
      })
      .filter((option): option is TaskChatQuestionOption => option !== null),
  };
}

const questionReplyKinds = new Set(["question", "assistant", "notice"]);

/**
 * The assistant asks its question while it works and posts its reply at the
 * end of the turn, so the reply that explains the question arrives after it.
 * In each run of assistant messages, show the questions after the replies.
 * A person's message, an answer, an action, or a run event ends the run.
 */
function replyBeforeQuestion(messages: FactoriesTaskChatMessage[]): FactoriesTaskChatMessage[] {
  const ordered: FactoriesTaskChatMessage[] = [];
  let questions: FactoriesTaskChatMessage[] = [];
  const flush = () => {
    ordered.push(...questions);
    questions = [];
  };
  for (const message of messages) {
    if (!questionReplyKinds.has(message.kind ?? "")) {
      flush();
      ordered.push(message);
      continue;
    }
    if (message.kind === "question") questions.push(message);
    else ordered.push(message);
  }
  flush();
  return ordered;
}

export function groupTaskChatMessages(messages: FactoriesTaskChatMessage[]): TaskChatTranscriptItem[] {
  const items: TaskChatTranscriptItem[] = [];
  const answeredPairs = answeredQuestionTexts(messages);
  messages = replyBeforeQuestion(messages);
  const lastEventByRun = new Map<string, FactoriesTaskChatMessage>();
  for (const message of messages) {
    const runID = runEventID(message);
    if (runID) lastEventByRun.set(runID, message);
  }
  const shownRuns = new Set<string>();
  for (const message of messages) {
    if (isAssistantRunEvent(message)) continue;
    if (mirrorsAnsweredQuestion(message, answeredPairs)) continue;
    if (message.kind === "run_event") {
      const runID = runEventID(message);
      if (runID && shownRuns.has(runID)) continue;
      if (runID) shownRuns.add(runID);
      const latest = (runID && lastEventByRun.get(runID)) || message;
      items.push({ kind: "run-event", message: latest, start: message, active: !isFinishedRunEvent(latest) });
      continue;
    }
    items.push({ kind: "message", message });
  }
  return items;
}

/** The answer and decision text the backend writes for each answered question. */
function answeredQuestionTexts(messages: FactoriesTaskChatMessage[]): Set<string> {
  const texts = new Set<string>();
  for (const message of messages) {
    const card = taskChatQuestionCard(message);
    if (!card) continue;
    for (const question of card.questions) {
      if (question.prompt && question.answered) {
        texts.add(questionAnswerText(question.prompt, question.answered));
      }
    }
  }
  return texts;
}

function questionAnswerText(prompt: string, answer: string): string {
  return `Question: ${prompt.trim()}\nAnswer: ${answer.trim()}`;
}

/** The question card shows its answers, so the answer copies are hidden. Old pinned decisions are hidden too. */
function mirrorsAnsweredQuestion(message: FactoriesTaskChatMessage, answeredPairs: Set<string>): boolean {
  if (message.kind === "decision") return true;
  if (message.kind !== "answer") return false;
  return answeredPairs.has((message.text ?? "").trim());
}

export function taskChatRunFailed(message: FactoriesTaskChatMessage): boolean {
  const data = parseTaskChatData(message.dataJson);
  return stringField(data.result) === "failed" || stringField(data.state) === "failed";
}

export type TaskChatRunCheck = { name: string; level: string };
export type TaskChatRunArtifact = { name: string; version: string };

export type TaskChatRunStarter = {
  kind: string;
  name: string;
  trigger: string;
};

export type TaskChatRunCard = {
  runId: string;
  canvasId: string;
  state: string;
  active: boolean;
  failed: boolean;
  automationName: string;
  stage: string;
  failureReason: string;
  checks: TaskChatRunCheck[];
  artifacts: TaskChatRunArtifact[];
  activity: string[];
  startedBy: TaskChatRunStarter;
  durationSeconds: number;
};

export function taskChatRunCard(message: FactoriesTaskChatMessage): TaskChatRunCard | null {
  if (message.kind !== "run_event") return null;
  const data = parseTaskChatData(message.dataJson);
  const state = stringField(data.state);
  return {
    runId: stringField(data.run_id),
    canvasId: stringField(data.canvas_id),
    state,
    active: state !== "" && !finishedRunStates.has(state),
    failed: taskChatRunFailed(message),
    automationName: stringField(data.automation_name),
    stage: stringField(data.stage),
    failureReason: stringField(data.failure_reason),
    checks: runChecks(data.checks),
    artifacts: runArtifacts(data.artifact_versions),
    activity: stringList(data.activity),
    startedBy: {
      kind: stringField(data.started_by),
      name: stringField(data.started_by_name),
      trigger: stringField(data.trigger),
    },
    durationSeconds: typeof data.duration_seconds === "number" ? data.duration_seconds : 0,
  };
}

function runChecks(value: unknown): TaskChatRunCheck[] {
  return objectRecords(value)
    .map((item) => ({
      name: stringField(item.name) || stringField(item.key),
      level: stringField(item.level),
    }))
    .filter((item) => item.name !== "");
}

function runArtifacts(value: unknown): TaskChatRunArtifact[] {
  return objectRecords(value)
    .map((item) => ({
      name: stringField(item.key) || stringField(item.artifact_id),
      version: versionField(item.version),
    }))
    .filter((item) => item.name !== "");
}

function versionField(value: unknown): string {
  if (typeof value === "number") return String(value);
  return stringField(value);
}

function objectRecords(value: unknown): Record<string, unknown>[] {
  if (!Array.isArray(value)) return [];
  return value.filter((item): item is Record<string, unknown> => Boolean(item) && typeof item === "object");
}

function runEventID(message: FactoriesTaskChatMessage): string {
  if (message.kind !== "run_event") return "";
  return stringField(parseTaskChatData(message.dataJson).run_id);
}

function isAssistantRunEvent(message: FactoriesTaskChatMessage): boolean {
  if (message.kind !== "run_event") return false;
  return parseTaskChatData(message.dataJson).assistant === true;
}

function isFinishedRunEvent(message: FactoriesTaskChatMessage): boolean {
  if (message.kind !== "run_event") return false;
  return finishedRunStates.has(stringField(parseTaskChatData(message.dataJson).state));
}

function sideEffectLines(value: unknown): string[] {
  if (!value || typeof value !== "object") return [];
  const effects = value as Record<string, unknown>;
  return [...sideEffectMoveLines(effects), ...sideEffectFollowLines(effects)];
}

function sideEffectMoveLines(effects: Record<string, unknown>): string[] {
  const lines: string[] = [];
  const from = stringField(effects.from_stage_name) || stringField(effects.from_stage);
  const to = stringField(effects.to_stage_name) || stringField(effects.to_stage);
  if (from && to && from !== to) lines.push(`Move from ${from} to ${to}`);
  const cancels = stringList(effects.cancels_run_ids);
  if (cancels.length > 0) lines.push(`Stop ${cancels.length} open run${cancels.length === 1 ? "" : "s"}`);
  const queued = stringList(effects.cancels_queue_item_ids);
  if (queued.length > 0) lines.push(`Cancel ${queued.length} queued automation${queued.length === 1 ? "" : "s"}`);
  const entry = namedOrCount(effects, "entry_automation_names", "entry_automation_ids");
  if (entry) lines.push(`Start ${entry} when the task enters the stage`);
  const leave = namedOrCount(effects, "leave_automation_names", "leave_automation_ids");
  if (leave) lines.push(`Start ${leave} when the task leaves the stage`);
  return lines;
}

function sideEffectFollowLines(effects: Record<string, unknown>): string[] {
  const lines: string[] = [];
  const later = namedOrCount(effects, "auto_advance_automation_names", "auto_advance_automation_ids");
  if (later) lines.push(`Start ${later} after this run`);
  const laterStage = stringField(effects.auto_advance_stage_name) || stringField(effects.auto_advance_stage);
  if (laterStage) lines.push(`Advance to ${laterStage} after the run`);
  if (effects.auto_advance_closes === true) lines.push("Close the task after the run");
  const pullRequest = stringField(effects.pull_request);
  if (pullRequest) lines.push(`Update pull request ${pullRequest}`);
  const branch = stringField(effects.branch);
  if (branch) lines.push(`Update branch ${branch}`);
  return lines;
}

function stageName(data: Record<string, unknown>): string {
  const effects = data.side_effects;
  if (!effects || typeof effects !== "object") return "";
  return stringField((effects as { to_stage_name?: unknown }).to_stage_name);
}

function namedOrCount(effects: Record<string, unknown>, namesKey: string, idsKey: string): string {
  const names = stringList(effects[namesKey]);
  if (names.length > 0) return names.join(", ");
  const ids = stringList(effects[idsKey]);
  if (ids.length === 0) return "";
  return `${ids.length} automation${ids.length === 1 ? "" : "s"}`;
}

function stringField(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function stringList(value: unknown): string[] {
  if (!Array.isArray(value)) return [];
  return value.filter((item): item is string => typeof item === "string" && item !== "");
}

/** A question waits for an answer while it is open and a prompt has no answer. */
export function questionPending(question: TaskChatQuestionCard): boolean {
  return question.state === "open" && question.questions.some((item) => !item.answered);
}

/** What a message waits for from the user, if anything. */
export type TaskChatPendingKind = "answer" | "confirmation" | null;

export function taskChatMessagePending(message: FactoriesTaskChatMessage): TaskChatPendingKind {
  const question = taskChatQuestionCard(message);
  if (question) return questionPending(question) ? "answer" : null;
  const action = taskChatActionCard(message);
  if (action?.state === "proposed") return "confirmation";
  return null;
}
