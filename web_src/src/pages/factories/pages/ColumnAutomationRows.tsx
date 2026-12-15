import { GripVertical, Loader2, Pencil, Plus } from "lucide-react";
import { useContext, useRef, type HTMLAttributes } from "react";
import { AutomationRowContext } from "./AutomationRowContext";
import { AutomationPlay, AutomationSettings, StageAutomationGlyph } from "./stageRuns/StageRunSymbols";

import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

import type { ExternalEvent } from "../lib/automationExternalEvents";
import { stageMoveDirection } from "../lib/automationPlacement";
import { columnAutomationHeadline } from "../lib/columnAutomationHeadline";
import { COLUMN_AUTOMATIONS_COPY, type ColumnAutomation } from "../lib/columnAutomations";
import type { ColumnAutomationRowAction } from "./ColumnAutomationsPopup";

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
  isRunPending,
  onAdd,
  testId,
}: {
  title: string;
  automations: ColumnAutomation[];
  rowCount: number;
  onRowAction?: (automation: ColumnAutomation, action: ColumnAutomationRowAction) => void;
  onRun?: (automation: ColumnAutomation) => void;
  isRunPending?: (id: string) => boolean;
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
            isRunPending={isRunPending}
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
  isRunPending,
  testId,
}: {
  automation: ColumnAutomation;
  onRowAction?: (automation: ColumnAutomation, action: ColumnAutomationRowAction) => void;
  onRun?: (automation: ColumnAutomation) => void;
  isRunPending?: (id: string) => boolean;
  testId: string;
}) {
  const disabled = automation.health === "disabled";
  const board = useContext(AutomationRowContext);
  const drag = useAutomationRowDrag(automation);
  const events = board.canvasEditing ? automation.externalEvents : undefined;
  const SettingsIcon = board.canvasEditing ? Pencil : AutomationSettings;
  const actionLabel = board.canvasEditing ? COLUMN_AUTOMATIONS_COPY.editLabel : COLUMN_AUTOMATIONS_COPY.rowMenu;
  const run = board.onRun ?? onRun;
  const className = cn(
    ROW_CLASSNAME,
    "stage-automation-row",
    board.canvasEditing
      ? "relative h-auto min-h-9 gap-2.5 py-1 text-muted-foreground hover:text-foreground"
      : "text-foreground",
    disabled && "line-through opacity-60",
    onRowAction && ROW_HOVER_CLASSNAME,
    board.move && "cursor-grab active:cursor-grabbing",
  );
  const details = <AutomationRowDetails automation={automation} testId={testId} />;
  const showRun = Boolean(run && automation.canRunNow);
  const starting = Boolean(automation.canvasId && (board.isRunPending ?? isRunPending)?.(automation.canvasId));

  return (
    <div
      role="listitem"
      title={`${automation.name}: ${automation.trigger} → ${automation.action}`}
      className={className}
      data-testid={`${testId}-row-${automation.id}`}
      {...drag}
      onClick={onRowAction ? () => onRowAction(automation, "settings") : undefined}
    >
      {events && events.length > 0 && <IncomingEvents events={events} />}
      <AutomationMoveHandle automation={automation} />
      {onRowAction ? (
        <Button
          variant="ghost"
          size="xs"
          type="button"
          aria-label={`${actionLabel}: ${automation.name}`}
          style={board.move ? { cursor: "inherit" } : undefined}
          className={cn(
            "h-auto min-w-0 flex-1 justify-start rounded-none p-0 text-left font-normal hover:bg-transparent dark:hover:bg-transparent",
            board.canvasEditing
              ? "gap-2.5 text-[15px] leading-5 [&_.truncate]:whitespace-normal"
              : "gap-1.5 text-[12px]",
          )}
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
            title="Run now"
            disabled={starting}
            aria-busy={starting}
            data-testid={`${testId}-run-${automation.id}`}
            onClick={(event) => {
              event.stopPropagation();
              run?.(automation);
            }}
            className="size-4 shrink-0 p-0 text-muted-foreground hover:text-foreground"
          >
            {starting ? (
              <Loader2 className="size-3.5 animate-spin" aria-hidden />
            ) : (
              <AutomationPlay className="size-3.5" aria-hidden />
            )}
          </Button>
        </span>
      ) : null}
      {onRowAction ? (
        <Button
          variant="ghost"
          size="icon-xs"
          type="button"
          tabIndex={-1}
          title={actionLabel}
          aria-hidden
          data-automation-action
          onClick={(event) => {
            event.stopPropagation();
            onRowAction(automation, "settings");
          }}
          className="size-4 shrink-0 p-0 text-muted-foreground"
        >
          <SettingsIcon className="size-[13px]" aria-hidden data-testid={`${testId}-settings-${automation.id}`} />
        </Button>
      ) : null}
    </div>
  );
}

function AutomationRowDetails({ automation, testId }: { automation: ColumnAutomation; testId: string }) {
  const { canvasEditing } = useContext(AutomationRowContext);
  const headline =
    canvasEditing && automation.kind === "pr-closure"
      ? "Closes tasks when all linked pull requests merge or close"
      : columnAutomationHeadline(automation);
  return (
    <>
      <span className={cn(ICON_SLOT_CLASSNAME, "pointer-events-none")}>
        <StageAutomationGlyph automation={automation} />
      </span>
      <span className="min-w-0 flex-1 truncate">{headline}</span>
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
  const { move, canvasEditing = false } = useContext(AutomationRowContext);
  if (!move) return null;

  return (
    <Button
      type="button"
      variant="ghost"
      size="icon-xs"
      className="size-4 shrink-0"
      style={{ cursor: "inherit" }}
      aria-label={`Move ${automation.name}`}
      title={
        canvasEditing
          ? "Drag to another stage, or use the up and down arrow keys."
          : "Drag to another stage, or use the left and right arrow keys."
      }
      data-automation-handle={automation.id}
      onClick={(event) => event.stopPropagation()}
      onKeyDown={(event) => {
        const direction = stageMoveDirection(event.key, canvasEditing);
        if (direction) {
          event.preventDefault();
          move.keyboard(automation, direction);
        }
      }}
    >
      <GripVertical aria-hidden />
    </Button>
  );
}

// A negative margin keeps the source outside the stage while its height sizes the matching row.
function IncomingEvents({ events }: { events: ExternalEvent[] }) {
  return (
    <div className="pointer-events-none relative -ml-[373px] -mr-2.5 flex w-[373px] shrink-0 flex-col gap-1 pr-[85px]">
      {events.map(({ source, event, icon }) => (
        <div
          key={source + event}
          role="group"
          aria-label={`External event from ${source}: ${event}`}
          className="flex min-h-9 items-center gap-2 rounded-md border border-teal-400 bg-teal-50 px-3 py-1.5 text-[13px] text-teal-950 dark:border-teal-700 dark:bg-teal-950 dark:text-teal-50"
        >
          <img className="size-4 shrink-0 dark:rounded-sm dark:bg-white" src={icon} alt="" draggable={false} />
          <span className="font-semibold">{source}</span>
          <span className="border-l border-teal-600/40 pl-2">{event}</span>
        </div>
      ))}
      <svg
        aria-hidden
        className="absolute top-1/2 right-[21px] -translate-y-1/2 text-teal-600 dark:text-teal-400"
        width="64"
        height="12"
        fill="currentColor"
      >
        <path d="M0 6H59" stroke="currentColor" strokeWidth="2" />
        <path d="M56 1v10l8-5z" />
      </svg>
    </div>
  );
}
