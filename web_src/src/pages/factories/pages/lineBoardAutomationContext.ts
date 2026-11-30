import { createContext } from "react";
import type { ManualCustomAutomation } from "../lib/customAutomation";

export const LineBoardAutomationContext = createContext<{
  automations: readonly ManualCustomAutomation[];
  canUpdate: boolean;
}>({ automations: [], canUpdate: false });
