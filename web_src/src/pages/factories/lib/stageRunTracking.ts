export const STAGE_RUN_STARTED_EVENT = "factory-stage-run-started";

export interface TrackedStageRun {
  runId: string;
  stageKey: string;
}

export function stageRunTrackingKey(organizationId: string, factoryId: string) {
  return `factory-stage-run-starts:${organizationId}:${factoryId}`;
}

export function readTrackedStageRuns(key: string): TrackedStageRun[] {
  try {
    const value: unknown = JSON.parse(window.sessionStorage.getItem(key) ?? "[]");
    return Array.isArray(value)
      ? value.filter((item): item is TrackedStageRun =>
          Boolean(
            item && typeof item === "object" && typeof item.runId === "string" && typeof item.stageKey === "string",
          ),
        )
      : [];
  } catch {
    return [];
  }
}

export function writeTrackedStageRuns(key: string, runs: TrackedStageRun[]) {
  try {
    window.sessionStorage.setItem(key, JSON.stringify(runs));
  } catch {
    // Notifications remain available for this mounted board when storage is unavailable.
  }
}

export function trackStageRunStart(organizationId: string, factoryId: string, run: TrackedStageRun) {
  const key = stageRunTrackingKey(organizationId, factoryId);
  writeTrackedStageRuns(key, [...readTrackedStageRuns(key).filter((item) => item.runId !== run.runId), run]);
  window.dispatchEvent(new CustomEvent(STAGE_RUN_STARTED_EVENT, { detail: { key, run } }));
}
