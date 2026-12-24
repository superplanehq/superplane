import { useSearchParams } from "react-router";
import { useRef } from "react";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { useStageRuns } from "./stageRunsContext";
import { StageRunHistory } from "./StageRunHistory";
import { StageRunSummary, type StageRunSummaryContext } from "./StageRunSummary";
import "./stageRuns.css";

export function StageRunDialogs({ exactRunContext }: { exactRunContext?: StageRunSummaryContext } = {}) {
  const returnFocus = useRef<HTMLElement | null>(null);
  const board = useStageRuns();
  const [params, setParams] = useSearchParams();
  const exactRunId = params.get("stageRunExact");
  const runId = exactRunId || params.get("stageRun");
  const stageKey = params.get("stageHistory");
  const summaryContext = exactRunId && exactRunContext ? exactRunContext : board;
  if (!summaryContext) return null;
  const close = () =>
    setParams(
      (current) => {
        const next = new URLSearchParams(current);
        if (runId) {
          next.delete("stageRunExact");
          next.delete("stageRun");
        } else {
          for (const key of ["stageHistory", "stageRunStatus", "stageRunAutomation", "stageRunSearch"])
            next.delete(key);
        }
        return next;
      },
      { replace: Boolean(exactRunContext) },
    );
  return (
    <Dialog
      open={Boolean(runId || stageKey)}
      onOpenChange={(open) => {
        if (!open) close();
      }}
    >
      <DialogContent
        size="large"
        onOpenAutoFocus={(event) => {
          if (document.activeElement instanceof HTMLElement) returnFocus.current = document.activeElement;
          event.preventDefault();
          if (event.target instanceof HTMLElement) event.target.focus();
        }}
        onCloseAutoFocus={(event) => {
          if (returnFocus.current?.isConnected) {
            event.preventDefault();
            returnFocus.current.focus();
          }
        }}
        className={`stage-run-dialog flex max-h-[calc(100dvh-2rem)] w-[calc(100vw-2rem)] flex-col overflow-y-auto px-[26px] py-[22px] outline-none ${runId ? "sm:min-h-[441px] sm:max-w-[684px]" : "sm:min-h-[541px] sm:max-w-[1008px]"}`}
      >
        <DialogTitle className="sr-only">{runId ? "Automation run" : "Run history"}</DialogTitle>
        {runId ? (
          <StageRunSummary key={runId} runId={runId} exactRun={Boolean(exactRunId)} context={summaryContext} />
        ) : stageKey ? (
          <StageRunHistory key={stageKey} stageKey={stageKey} />
        ) : null}
      </DialogContent>
    </Dialog>
  );
}
