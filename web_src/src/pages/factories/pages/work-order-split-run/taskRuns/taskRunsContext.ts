import { createContext, useContext } from "react";
import type { FactoriesFactoryStageRun } from "@/api-client";

export type TaskRunsValue = {
  organizationId: string;
  factoryId: string;
  /** Automation runs shown as rows, oldest first. */
  runs: FactoriesFactoryStageRun[];
  acknowledgment?: FactoriesFactoryStageRun;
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
