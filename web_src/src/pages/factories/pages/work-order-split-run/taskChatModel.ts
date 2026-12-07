import type { FactoriesTaskChatMessage } from "@/api-client";

export type TaskChatActionCard = {
  state: string;
  type: string;
  stage: string;
  runId: string;
  choices: string[];
  sideEffects: string[];
};

export type TaskChatQuestionCard = {
  state: string;
  automationName: string;
  options: string[];
};

export type TaskChatTranscriptItem =
  | { kind: "message"; message: FactoriesTaskChatMessage }
  | { kind: "completed-runs"; messages: FactoriesTaskChatMessage[] };

const finishedRunStates = new Set(["finished", "failed", "cancelled"]);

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
    runId: stringField(data.run_id),
    choices: stringList(data.choices),
    sideEffects: sideEffectLines(effects),
  };
}

export function taskChatQuestionCard(message: FactoriesTaskChatMessage): TaskChatQuestionCard | null {
  if (message.kind !== "question") return null;
  const data = parseTaskChatData(message.dataJson);
  const questions = Array.isArray(data.questions) ? data.questions : [];
  const first = questions[0];
  const options =
    first && typeof first === "object" && Array.isArray((first as { options?: unknown }).options)
      ? (first as { options: unknown[] }).options
          .map((option) =>
            option && typeof option === "object" ? stringField((option as { label?: unknown }).label) : "",
          )
          .filter(Boolean)
      : [];
  return {
    state: stringField(data.state) || "open",
    automationName: stringField(data.automation_name),
    options,
  };
}

export function groupTaskChatMessages(messages: FactoriesTaskChatMessage[]): TaskChatTranscriptItem[] {
  const items: TaskChatTranscriptItem[] = [];
  let completed: FactoriesTaskChatMessage[] = [];
  const flush = () => {
    if (completed.length === 0) return;
    items.push({ kind: "completed-runs", messages: completed });
    completed = [];
  };
  for (const message of messages) {
    if (isFinishedRunEvent(message)) {
      const runID = stringField(parseTaskChatData(message.dataJson).run_id);
      const previous = runID
        ? completed.findIndex((item) => stringField(parseTaskChatData(item.dataJson).run_id) === runID)
        : -1;
      if (previous >= 0) completed[previous] = message;
      else completed.push(message);
      continue;
    }
    flush();
    items.push({ kind: "message", message });
  }
  flush();
  return items;
}

function isFinishedRunEvent(message: FactoriesTaskChatMessage): boolean {
  if (message.kind !== "run_event") return false;
  return finishedRunStates.has(stringField(parseTaskChatData(message.dataJson).state));
}

function sideEffectLines(value: unknown): string[] {
  if (!value || typeof value !== "object") return [];
  const effects = value as Record<string, unknown>;
  const lines: string[] = [];
  const from = stringField(effects.from_stage);
  const to = stringField(effects.to_stage);
  if (from && to && from !== to) lines.push(`Move from ${from} to ${to}`);
  const cancels = stringList(effects.cancels_run_ids);
  if (cancels.length > 0) lines.push(`Stop ${cancels.length} open run${cancels.length === 1 ? "" : "s"}`);
  const entry = namedOrCount(effects, "entry_automation_names", "entry_automation_ids");
  if (entry) lines.push(`Start ${entry} when the task enters the stage`);
  const leave = namedOrCount(effects, "leave_automation_names", "leave_automation_ids");
  if (leave) lines.push(`Start ${leave} when the task leaves the stage`);
  const later = namedOrCount(effects, "auto_advance_automation_names", "auto_advance_automation_ids");
  if (later) lines.push(`Start ${later} after this run`);
  if (stringField(effects.auto_advance_stage))
    lines.push(`Advance to ${stringField(effects.auto_advance_stage)} after the run`);
  if (effects.auto_advance_closes === true) lines.push("Close the task after the run");
  const pullRequest = stringField(effects.pull_request);
  if (pullRequest) lines.push(`Update pull request ${pullRequest}`);
  const branch = stringField(effects.branch);
  if (branch) lines.push(`Update branch ${branch}`);
  return lines;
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
