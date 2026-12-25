import { useMemo, useRef, useState, type MouseEvent } from "react";
import type { CanvasesCanvasNodeExecution } from "@/api-client";
import { Timestamp } from "@/components/Timestamp";
import { RUNS_SIDEBAR_ROW_CLASS } from "@/lib/runsSidebarRowLayout";
import { appPath } from "@/lib/appPaths";
import { isNormalClick } from "@/lib/linkHelpers";
import { cn } from "@/lib/utils";
import { DEFAULT_EVENT_STATE_MAP, type EventState, type EventStateMap } from "@/ui/componentBase/eventState";
import { Link, useParams } from "react-router";
import type { SidebarEvent } from "./types";
import { SidebarEventActionsMenu } from "./SidebarEventItem/SidebarEventActionsMenu";

interface CompactSidebarEventRowProps {
  event: SidebarEvent;
  selectionNodeId?: string;
  runId?: string | null;
  fetchRunId?: (event: SidebarEvent) => Promise<string | null>;
  onSelectRun?: (runId: string, options?: { nodeId?: string }) => void;
  onCancelQueueItem?: (id: string) => void;
  onCancelExecution?: (executionId: string) => void;
  onReEmit?: (nodeId: string, eventOrExecutionId: string) => void;
  getExecutionState?: (
    nodeId: string,
    execution: CanvasesCanvasNodeExecution,
  ) => { map: EventStateMap; state: EventState };
}

function isRunNavigableEvent(event: SidebarEvent): boolean {
  return event.kind === "trigger" || event.kind === "execution";
}

function isCancelableEvent(event: SidebarEvent): boolean {
  if (event.kind === "queue") {
    return event.state === "queued";
  }

  return event.kind === "execution" && (event.state === "running" || event.state === "waiting");
}

export function CompactSidebarEventRow({
  event,
  selectionNodeId,
  runId,
  fetchRunId,
  onSelectRun,
  onCancelQueueItem,
  onCancelExecution,
  onReEmit,
  getExecutionState,
}: CompactSidebarEventRowProps) {
  const [isDropdownOpen, setIsDropdownOpen] = useState(false);
  const [isHovered, setIsHovered] = useState(false);
  const { isSelectable, runHref, handleLinkClick, handleButtonClick, handleTimestampClick } =
    useCompactEventRunSelection({
      event,
      selectionNodeId,
      runId,
      fetchRunId,
      onSelectRun,
    });

  const eventStateStyle = useMemo(() => {
    if (!getExecutionState) {
      return DEFAULT_EVENT_STATE_MAP.neutral;
    }

    if (event.kind === "queue") {
      return DEFAULT_EVENT_STATE_MAP.queued;
    }

    if (event.kind === "trigger") {
      return DEFAULT_EVENT_STATE_MAP[event.state as EventState] || DEFAULT_EVENT_STATE_MAP.neutral;
    }

    const { map, state } = getExecutionState(
      event.nodeId || "",
      event.originalExecution as CanvasesCanvasNodeExecution,
    );
    return map[state];
  }, [event, getExecutionState]);

  const statusLabel = eventStateStyle.label || event.state || "neutral";
  const showCancel = isCancelableEvent(event);
  const showReEmit = event.kind === "trigger";
  const showActionsMenu = showCancel || showReEmit;

  return (
    <div
      data-testid="compact-sidebar-event-row"
      data-event-state={event.state || "unknown"}
      data-event-kind={event.kind || "execution"}
      className={cn(
        RUNS_SIDEBAR_ROW_CLASS,
        "group relative w-full transition-colors",
        isSelectable ? "cursor-pointer hover:bg-gray-50 dark:hover:bg-gray-800" : "cursor-default",
      )}
      onMouseEnter={() => setIsHovered(true)}
      onMouseLeave={() => setIsHovered(false)}
    >
      {isSelectable ? (
        runHref ? (
          <Link
            to={runHref}
            data-testid="compact-sidebar-event-row-select"
            aria-label={event.title}
            onClick={handleLinkClick}
            className="absolute inset-0 z-10"
          />
        ) : (
          <button
            type="button"
            data-testid="compact-sidebar-event-row-select"
            aria-label={event.title}
            onClick={handleButtonClick}
            className="absolute inset-0 z-10 cursor-pointer border-0 bg-transparent p-0"
          />
        )
      ) : null}
      <span className="pointer-events-none relative z-0 flex min-w-0 flex-1 items-center gap-1.5">
        <span
          aria-label={statusLabel}
          title={statusLabel}
          className={cn("inline-block h-2 w-2 shrink-0 rounded-full", eventStateStyle.badgeColor)}
        />
        <span className="min-w-0 flex-1 truncate text-xs font-medium text-gray-800 dark:text-gray-100">
          {event.title}
        </span>
      </span>
      {showActionsMenu && (isHovered || isDropdownOpen) ? (
        <div className="relative z-10 shrink-0" onClick={(clickEvent) => clickEvent.stopPropagation()}>
          <SidebarEventActionsMenu
            eventId={event.id}
            executionId={event.executionId}
            onCancelQueueItem={onCancelQueueItem}
            onCancelExecution={onCancelExecution}
            eventState={event.state}
            kind={event.kind || "execution"}
            onReEmit={() => {
              if (["queue", "execution"].includes(event.kind || "")) return;
              onReEmit?.(event.nodeId || "", event.id);
            }}
            onOpenChange={setIsDropdownOpen}
          />
        </div>
      ) : null}
      {event.receivedAt ? (
        <span
          className="relative z-20 shrink-0 text-xs tabular-nums text-gray-500 dark:text-gray-400"
          onClick={handleTimestampClick}
          onAuxClick={handleTimestampClick}
        >
          <Timestamp date={event.receivedAt} display="relative" relativeStyle="abbreviated" includeAgo={false} />
        </span>
      ) : null}
    </div>
  );
}

function useCompactEventRunSelection({
  event,
  selectionNodeId,
  runId,
  fetchRunId,
  onSelectRun,
}: Pick<CompactSidebarEventRowProps, "event" | "selectionNodeId" | "runId" | "fetchRunId" | "onSelectRun">) {
  const { organizationId, appId } = useParams<{ organizationId: string; appId: string }>();
  const isResolvingRef = useRef(false);
  const isSelectable = Boolean(onSelectRun && isRunNavigableEvent(event) && (runId || fetchRunId));
  const runHref = organizationId && appId && runId ? appPath(organizationId, appId, `?run=${runId}`) : null;
  const runSelectionNodeId = event.nodeId || selectionNodeId;

  const selectRun = async () => {
    if (!onSelectRun || isResolvingRef.current) {
      return;
    }

    isResolvingRef.current = true;
    try {
      const resolvedRunId = runId || (fetchRunId && (await fetchRunId(event)));
      if (!resolvedRunId) {
        return;
      }

      if (runSelectionNodeId) {
        onSelectRun(resolvedRunId, { nodeId: runSelectionNodeId });
        return;
      }

      onSelectRun(resolvedRunId);
    } finally {
      isResolvingRef.current = false;
    }
  };

  const handleLinkClick = (clickEvent: MouseEvent<HTMLAnchorElement>) => {
    if (!isNormalClick(clickEvent)) {
      return;
    }

    clickEvent.preventDefault();
    clickEvent.stopPropagation();
    void selectRun();
  };

  const handleButtonClick = (clickEvent: MouseEvent<HTMLButtonElement>) => {
    clickEvent.stopPropagation();
    void selectRun();
  };

  const handleTimestampClick = (clickEvent: MouseEvent<HTMLSpanElement>) => {
    if (isNormalClick(clickEvent)) {
      clickEvent.preventDefault();
      clickEvent.stopPropagation();
      void selectRun();
      return;
    }

    clickEvent.stopPropagation();
    if (runHref) {
      window.open(runHref, "_blank", "noopener,noreferrer");
    }
  };

  return { isSelectable, runHref, handleLinkClick, handleButtonClick, handleTimestampClick };
}
