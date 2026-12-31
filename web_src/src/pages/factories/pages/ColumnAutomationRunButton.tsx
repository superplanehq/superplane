import { Loader2 } from "lucide-react";
import { useContext } from "react";

import { Button } from "@/components/ui/button";

import type { ColumnAutomation } from "../lib/columnAutomations";
import { AutomationRowContext } from "./AutomationRowContext";
import { AutomationPlay } from "./stageRuns/StageRunSymbols";

export function ColumnAutomationRunButton({
  automation,
  testId,
  onRun,
  isRunPending,
}: {
  automation: ColumnAutomation;
  testId: string;
  onRun?: (automation: ColumnAutomation) => void;
  isRunPending?: (id: string) => boolean;
}) {
  const board = useContext(AutomationRowContext);
  const run = board.onRun ?? onRun;
  if (!run || !automation.canRunNow) return null;

  const starting = Boolean(automation.canvasId && (board.isRunPending ?? isRunPending)?.(automation.canvasId));

  return (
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
          run(automation);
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
  );
}
