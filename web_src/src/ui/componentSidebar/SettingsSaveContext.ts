import { createContext, type RefObject } from "react";

export type NodeSettingsSave = { flush: () => Promise<void>; discard: () => void };

export const SettingsSaveContext = createContext<{
  saveRef: RefObject<NodeSettingsSave | null>;
  hasPendingSettings: boolean;
  setHasPendingSettings: (pending: boolean) => void;
} | null>(null);
