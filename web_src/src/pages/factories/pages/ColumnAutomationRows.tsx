import { GripVertical, Loader2, Play, Plus, Settings2 } from "lucide-react";
import { useContext, useRef, type ContextType, type HTMLAttributes } from "react";
import { AutomationRowContext } from "./AutomationRowContext";
import { useStageRuns } from "./stageRuns/stageRunsContext";
import { AutomationPlay, AutomationSettings, StageAutomationGlyph } from "./stageRuns/StageRunSymbols";

import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

import { columnAutomationHeadline } from "../lib/columnAutomationHeadline";
import { COLUMN_AUTOMATIONS_COPY, type ColumnAutomation } from "../lib/columnAutomations";
import { ColumnAutomationGlyph, type ColumnAutomationRowAction } from "./ColumnAutomationsPopup";

const ROW_CLASSNAME =
  "flex h-6 w-full min-w-0 items-center gap-1.5 rounded-md pr-1.5 pl-0 text-left text-[12px] leading-4";
const ROW_HOVER_CLASSNAME = "transition-colors hover:bg-black/10 dark:hover:bg-black/20";
// Keep SVGs out of the button's direct children to avoid icon-dependent padding.
const ICON_SLOT_CLASSNAME = "flex size-3.5 shrink-0 items-center justify-center";

/**
 * Header rows that name the automations behind a column. Public boards can
 * reserve a shared rowCount to align card lists with blank slots.
 */
export function ColumnAutomationRows({
  title,
  automations,
  rowCount,
  onRowAction,
  onRun,
  runPending = false,
  runningAutomationId,
  onAdd,
  testId,
}: {
  title: string;
  automations: ColumnAutomation[];
  rowCount: number;
  onRowAction?: (automation: ColumnAutomation, action: ColumnAutomationRowAction) => void;
  onRun?: (automation: ColumnAutomation) => void;
  runPending?: boolean;
  runningAutomationId?: string;
  onAdd?: () => void;
  testId: string;
}) {
  const blankCount = Math.max(0, rowCount - Math.max(1, automations.length));

  return (
    <div
      role="list"
      aria-label={`${title} automations`}
      className="stage-automation-list flex flex-col gap-0.5"
      data-testid={testId}
    >
      {automations.length === 0 ? (
        <EmptyAutomationRow title={title} onAdd={onAdd} testId={testId} />
      ) : (
        automations.map((automation) => (
          <ColumnAutomationRow
            key={automation.id}
            automation={automation}
            onRowAction={onRowAction}
            onRun={onRun}
            runPending={runPending}
            runningAutomationId={runningAutomationId}
            testId={testId}
          />
        ))
      )}
      {Array.from({ length: blankCount }, (_, index) => (
        <div key={`blank-${index}`} className={ROW_CLASSNAME} aria-hidden data-testid={`${testId}-blank`} />
      ))}
    </div>
  );
}

function EmptyAutomationRow({ title, onAdd, testId }: { title: string; onAdd?: () => void; testId: string }) {
  if (!onAdd) {
    return (
      <p className={cn(ROW_CLASSNAME, "text-muted-foreground")} data-testid={`${testId}-empty`}>
        {COLUMN_AUTOMATIONS_COPY.rowsEmpty}
      </p>
    );
  }

  return (
    <Button
      variant="ghost"
      size="xs"
      type="button"
      data-testid={`${testId}-empty`}
      aria-label={`${COLUMN_AUTOMATIONS_COPY.addLabel} for ${title}`}
      onClick={onAdd}
      className={cn(ROW_CLASSNAME, ROW_HOVER_CLASSNAME, "font-normal text-muted-foreground hover:text-foreground")}
    >
      <span className={ICON_SLOT_CLASSNAME}>
        <Plus className="size-3.5" aria-hidden />
      </span>
      <span className="min-w-0 flex-1 truncate">{COLUMN_AUTOMATIONS_COPY.addLabel}</span>
    </Button>
  );
}

function useAutomationRowDrag(automation: ColumnAutomation): HTMLAttributes<HTMLDivElement> {
  const { move } = useContext(AutomationRowContext);
  const dragFromAction = useRef(false);
  const dragging = useRef(false);
  return {
    draggable: Boolean(move),
    onMouseDownCapture: (event) => {
      // Include the Run wrapper because disabled buttons pass pointer events through.
      dragFromAction.current = Boolean((event.target as Element).closest("[data-automation-action]"));
    },
    onDragStart: (event) => {
      event.stopPropagation();
      if (!move || dragFromAction.current) {
        event.preventDefault();
        return;
      }
      event.dataTransfer.effectAllowed = "move";
      event.dataTransfer.setData("application/x-superplane-automation", automation.id);
      dragging.current = true;
      move.start(automation);
    },
    onDragEnd: (event) => {
      event.stopPropagation();
      if (!dragging.current) return;
      dragging.current = false;
      move?.end();
    },
  };
}

function ColumnAutomationRow({
  automation,
  onRowAction,
  onRun,
  runPending,
  runningAutomationId,
  testId,
}: {
  automation: ColumnAutomation;
  onRowAction?: (automation: ColumnAutomation, action: ColumnAutomationRowAction) => void;
  onRun?: (automation: ColumnAutomation) => void;
  runPending: boolean;
  runningAutomationId?: string;
  testId: string;
}) {
  const disabled = automation.health === "disabled";
  const board = useContext(AutomationRowContext);
  const stageRuns = useStageRuns();
  const drag = useAutomationRowDrag(automation);
  const run = board.onRun ?? onRun;
  const className = cn(
    ROW_CLASSNAME,
    stageRuns && "stage-automation-row",
    "text-foreground",
    disabled && "line-through opacity-60",
    onRowAction && ROW_HOVER_CLASSNAME,
    board.move && "cursor-grab active:cursor-grabbing",
  );
  const details = <AutomationRowDetails automation={automation} testId={testId} />;
  const showRun = Boolean(run && automation.canRunNow);
  const starting = isRunStarting(board, automation, runningAutomationId);

  return (
    <div
      role="listitem"
      title={`${automation.name}: ${automation.trigger} → ${automation.action}`}
      className={className}
      data-testid={`${testId}-row-${automation.id}`}
      {...drag}
      onClick={onRowAction ? () => onRowAction(automation, "settings") : undefined}
    >
      <AutomationMoveHandle automation={automation} />
      {onRowAction ? (
        <Button
          variant="ghost"
          size="xs"
          type="button"
          aria-label={`${COLUMN_AUTOMATIONS_COPY.rowMenu}: ${automation.name}`}
          style={board.move ? { cursor: "inherit" } : undefined}
          className="h-auto min-w-0 flex-1 justify-start gap-1.5 rounded-none p-0 text-left text-[12px] font-normal hover:bg-transparent dark:hover:bg-transparent"
        >
          {details}
        </Button>
      ) : (
        details
      )}
      {showRun ? (
        // Disabled buttons ignore pointer events, so stop clicks on their enclosing area.
        <span data-automation-action className="flex shrink-0" onClick={(event) => event.stopPropagation()}>
          <Button
            variant="ghost"
            size="icon-xs"
            type="button"
            aria-label={`Run ${automation.name}`}
            disabled={isRunPending(board, automation, runPending)}
            aria-busy={starting}
            data-testid={`${testId}-run-${automation.id}`}
            onClick={(event) => {
              event.stopPropagation();
              run?.(automation);
            }}
            className="size-4 shrink-0 p-0 text-muted-foreground hover:text-foreground"
          >
            <RunIcon starting={starting} stageRuns={Boolean(stageRuns)} />
          </Button>
        </span>
      ) : null}
      {onRowAction ? (
        <Button
          variant="ghost"
          size="icon-xs"
          type="button"
          tabIndex={-1}
          aria-hidden
          data-automation-action
          onClick={(event) => {
            event.stopPropagation();
            onRowAction(automation, "settings");
          }}
          className="size-4 shrink-0 p-0 text-muted-foreground"
        >
          <SettingsIcon stageRuns={Boolean(stageRuns)} testId={`${testId}-settings-${automation.id}`} />
        </Button>
      ) : null}
    </div>
  );
}

/** Board-level pending state wins, so one automation's start does not block the others. */
function isRunPending(
  board: ContextType<typeof AutomationRowContext>,
  automation: ColumnAutomation,
  runPending: boolean,
) {
  return board.isRunPending?.(automation.canvasId ?? "") ?? board.runPending ?? runPending;
}

/** Boards can start several automations at once, so each row reads its own pending state. */
function isRunStarting(
  board: ContextType<typeof AutomationRowContext>,
  automation: ColumnAutomation,
  runningAutomationId?: string,
) {
  if (automation.canvasId && board.isRunPending) return board.isRunPending(automation.canvasId);
  const runningId = board.runningAutomationId ?? runningAutomationId;
  return Boolean(runningId && runningId === automation.canvasId);
}

function RunIcon({ starting, stageRuns }: { starting: boolean; stageRuns: boolean }) {
  if (starting) return <Loader2 className="size-3.5 animate-spin" aria-hidden />;
  const Icon = stageRuns ? AutomationPlay : Play;
  return <Icon className="size-3.5" aria-hidden />;
}

function SettingsIcon({ stageRuns, testId }: { stageRuns: boolean; testId: string }) {
  const Icon = stageRuns ? AutomationSettings : Settings2;
  return <Icon className={stageRuns ? "size-[13px]" : "size-3.5"} aria-hidden data-testid={testId} />;
}

function AutomationRowDetails({ automation, testId }: { automation: ColumnAutomation; testId: string }) {
  const stageRuns = useStageRuns();
  return (
    <>
      <span className={cn(ICON_SLOT_CLASSNAME, "pointer-events-none")}>
        {stageRuns ? (
          <StageAutomationGlyph automation={automation} />
        ) : (
          <ColumnAutomationGlyph automation={automation} className="size-3.5" />
        )}
      </span>
      <span className="min-w-0 flex-1 truncate">{columnAutomationHeadline(automation)}</span>
      {automation.health === "needs-repair" ? (
        <span
          className="size-1.5 shrink-0 rounded-full bg-amber-500"
          title={COLUMN_AUTOMATIONS_COPY.needsRepairLabel}
          data-testid={`${testId}-needs-repair-${automation.id}`}
        />
      ) : null}
    </>
  );
}

function AutomationMoveHandle({ automation }: { automation: ColumnAutomation }) {
  const { move } = useContext(AutomationRowContext);
  if (!move) return null;

  return (
    <Button
      type="button"
      variant="ghost"
      size="icon-xs"
      className="size-4 shrink-0"
      style={{ cursor: "inherit" }}
      aria-label={`Move ${automation.name}`}
      title="Drag to another stage, or use the left and right arrow keys."
      data-automation-handle={automation.id}
      onClick={(event) => event.stopPropagation()}
      onKeyDown={(event) => {
        if (event.key === "ArrowLeft" || event.key === "ArrowRight") {
          event.preventDefault();
          move.keyboard(automation, event.key === "ArrowLeft" ? -1 : 1);
        }
      }}
    >
      <GripVertical aria-hidden />
    </Button>
  );
}
