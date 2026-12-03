import { createContext, useContext } from "react";
import type { FactoriesFactoryStageRun } from "@/api-client";

export type TaskRunsValue = {
  organizationId: string;
  factoryId: string;
  /** Automation runs shown as rows, oldest first. */
  runs: FactoriesFactoryStageRun[];
  acknowledgment?: FactoriesFactoryStageRun;
  /** The run list did not load, so an empty list is not an empty history. */
  loadFailed: boolean;
  refreshing: boolean;
  canRetry: boolean;
  openRun: (runId: string) => void;
  runDetailsHref: (run: FactoriesFactoryStageRun) => string | undefined;
  refresh: () => Promise<void>;
};

/** Absent when the stage board redesign is off. */
export const TaskRunsContext = createContext<TaskRunsValue | null>(null);

export function useTaskRunsContext() {
  return useContext(TaskRunsContext);
}

/** The task popup uses the stage board layout only inside the task runs provider. */
export function useStageBoardLayout(): boolean {
  return Boolean(useContext(TaskRunsContext));
}
