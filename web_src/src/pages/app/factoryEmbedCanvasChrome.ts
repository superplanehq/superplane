import type { CanvasPageProps } from "@/ui/CanvasPage";
import type { ReactNode, RefObject } from "react";
import type { CanvasesCanvas, CanvasesCanvasRun } from "@/api-client";

type ViewportLike = { x: number; y: number; zoom: number };

type FactoryEmbedCanvasChromeInput = {
  factoryEmbed: boolean;
  factoryEditWorkspace?: boolean;
  factoryViewOnly: boolean;
  factoryOwnedApp: boolean;
  routeFactoryId?: string;
  canvas?: CanvasesCanvas | null;
  headerBanner: ReactNode;
  canUpdateCanvas: boolean;
  showBottomStatusControls: boolean;
  hideAddControls: boolean;
  editSessionActive: boolean;
  runInspectionChromeActive: boolean;
  handleSelectMemoryMode: () => void;
  handleSelectConsoleMode: () => void;
  handleEnterEditModeFromHeader: () => void | Promise<void>;
  handleExitEditSession: () => void;
  handleSelectLiveCanvas: () => void;
  handleBackToRunList: () => void;
  runsHasFitToViewRef: RefObject<boolean>;
  hasFitToViewRef: RefObject<boolean>;
  runsViewportRef: RefObject<ViewportLike | undefined>;
  viewportRef: RefObject<ViewportLike | undefined>;
  selectedRunId: string | null;
  selectedRunDetailDismissed: boolean;
  runCanvasLoading: boolean;
  selectedRun: CanvasesCanvasRun | null;
};

function resolveFactoryHideAddControls(input: FactoryEmbedCanvasChromeInput): boolean {
  if (input.factoryViewOnly) {
    return true;
  }
  // Factory edit workspace keeps the Components panel available. A leftover `?run=`
  // query would otherwise hide add controls before the edit session starts.
  if (input.factoryEditWorkspace && input.factoryEmbed) {
    return false;
  }
  return input.hideAddControls;
}

function resolveFactoryShellVisibility(input: FactoryEmbedCanvasChromeInput) {
  return {
    factoryId: input.canvas?.metadata?.factoryId ?? (input.factoryEmbed ? input.routeFactoryId : undefined),
    headerBanner: input.factoryEmbed ? null : input.headerBanner,
    showCanvasSettingsMenu: !input.factoryEmbed && input.canUpdateCanvas,
    showBottomStatusControls: !input.factoryEmbed && input.showBottomStatusControls,
    hideAddControls: resolveFactoryHideAddControls(input),
    hidePageChrome: input.factoryEmbed,
    hideRightSideControls: Boolean(input.factoryEmbed && input.factoryEditWorkspace),
    factoryEmbed: input.factoryEmbed,
  };
}

function resolveFactoryShellModeActions(input: FactoryEmbedCanvasChromeInput) {
  const hideFactoryShellChrome = input.factoryOwnedApp || input.factoryEmbed;
  return {
    onSelectMemory: hideFactoryShellChrome ? undefined : input.handleSelectMemoryMode,
    onSelectConsole: hideFactoryShellChrome ? undefined : input.handleSelectConsoleMode,
    isEditSessionActive: input.factoryViewOnly ? false : input.editSessionActive,
    onEnterEditMode: input.factoryViewOnly ? undefined : input.handleEnterEditModeFromHeader,
    onExitEditMode: input.factoryViewOnly ? undefined : input.handleExitEditSession,
  };
}

function resolveFactoryShellModeProps(input: FactoryEmbedCanvasChromeInput) {
  return {
    ...resolveFactoryShellVisibility(input),
    ...resolveFactoryShellModeActions(input),
  };
}

function resolveFactoryRunInspectionProps(input: FactoryEmbedCanvasChromeInput) {
  return {
    // Keep ?run= on close so factory canvas stays run-scoped (no stale Live lastExecutions).
    onRunNodeDetailClose: input.handleBackToRunList,
    onBackToLiveCanvas: input.factoryEmbed ? undefined : input.handleSelectLiveCanvas,
    hasFitToViewRef: input.runInspectionChromeActive ? input.runsHasFitToViewRef : input.hasFitToViewRef,
    isRunInspectionMode: input.runInspectionChromeActive,
    viewportRef: input.runInspectionChromeActive ? input.runsViewportRef : input.viewportRef,
    runCanvasLoading:
      input.runInspectionChromeActive &&
      input.selectedRunId !== null &&
      !input.selectedRunDetailDismissed &&
      input.runCanvasLoading,
    runNodeDetailRun:
      input.runInspectionChromeActive && input.selectedRunId && !input.selectedRunDetailDismissed
        ? input.selectedRun
        : null,
  };
}

/**
 * Factory-shell CanvasPage chrome flags. Kept outside AppPage so embed/configure
 * ternaries do not inflate AppPage complexity / line budget.
 */
export function resolveFactoryEmbedCanvasChrome(input: FactoryEmbedCanvasChromeInput) {
  return {
    ...resolveFactoryShellModeProps(input),
    ...resolveFactoryRunInspectionProps(input),
  };
}

export function resolveFactoryEmbedSidebars({
  factoryEmbed,
  headerModeAllowsRuns,
  editSessionActive,
  isMemoryMode,
  runInspectionChromeActive,
}: {
  factoryEmbed: boolean;
  headerModeAllowsRuns: boolean;
  editSessionActive: boolean;
  isMemoryMode: boolean;
  runInspectionChromeActive: boolean;
}) {
  return {
    showRunsSidebar: !factoryEmbed && headerModeAllowsRuns && !editSessionActive && !isMemoryMode,
    showVersionsSidebar: !factoryEmbed && editSessionActive && !runInspectionChromeActive && !isMemoryMode,
  };
}

export function resolveFactoryAutoCanvasProps(
  enabled: boolean,
  readOnly: boolean,
  callbacks: { [Key in keyof FactoryLayoutCanvasCallbacks]-?: NonNullable<CanvasPageProps[Key]> },
): Pick<
  CanvasPageProps,
  | "layoutMode"
  | "onAutoLayoutNodes"
  | "onNodePositionChange"
  | "onNodesPositionChange"
  | "onPlaceholderAdd"
  | "onPlaceholderConfigure"
> {
  if (readOnly) return { layoutMode: enabled ? "factory-auto" : "manual" };
  if (enabled) {
    return {
      layoutMode: "factory-auto",
      onPlaceholderAdd: callbacks.onPlaceholderAdd,
      onPlaceholderConfigure: callbacks.onPlaceholderConfigure,
    };
  }
  return { layoutMode: "manual", ...callbacks };
}

type FactoryLayoutCanvasCallbacks = Pick<
  CanvasPageProps,
  "onAutoLayoutNodes" | "onNodePositionChange" | "onNodesPositionChange" | "onPlaceholderAdd" | "onPlaceholderConfigure"
>;
