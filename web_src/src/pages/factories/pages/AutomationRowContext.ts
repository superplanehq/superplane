import { createContext } from "react";
import type { ColumnAutomation } from "../lib/columnAutomations";
import type { LineBoardStage } from "../lib/lineBoardStages";

export const AutomationRowContext = createContext<{
  canvasEditing?: boolean;
  showThirdPartyHooks?: boolean;
  move?: {
    activeCardId?: string;
    targetStageName?: string;
    start: (card: ColumnAutomation) => void;
    end: () => void;
    hover?: (stageId: string | null) => void;
    keyboard: (card: ColumnAutomation, direction: number) => void;
    destinations?: (card: ColumnAutomation) => LineBoardStage[];
    toStage?: (card: ColumnAutomation, stage: LineBoardStage) => void;
  };
  onRun?: (card: ColumnAutomation) => void;
  isRunPending?: (id: string) => boolean;
}>({});
