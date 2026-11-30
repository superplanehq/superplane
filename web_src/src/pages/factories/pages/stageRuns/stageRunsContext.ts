import { createContext, useContext } from "react";
import type { FactoriesFactoryStageRunSummary, FactoriesFactoryStageRunTask } from "@/api-client";

export interface StageRunsContextValue {
  organizationId: string;
  factoryId: string;
  factoryKey: string;
  lineId?: string;
  stages: Array<{ key?: string; name?: string }>;
  summaries: FactoriesFactoryStageRunSummary[];
  loading: boolean;
  error: boolean;
  retry: () => void;
  now: number;
  userId?: string;
  activeOpen: Record<string, boolean>;
  setActiveOpen: (stage: string, open: boolean) => void;
  openHistory: (stage: string, active?: boolean) => void;
  openRun: (id: string) => void;
  openTask: (task: FactoriesFactoryStageRunTask) => void;
}

export const StageRunsContext = createContext<StageRunsContextValue | null>(null);
export const useStageRuns = () => useContext(StageRunsContext);
