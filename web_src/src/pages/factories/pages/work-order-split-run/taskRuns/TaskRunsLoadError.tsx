import { Button } from "@/components/ui/button";
import { useTaskRunsContext } from "./taskRunsContext";

export function TaskRunsLoadError() {
  const taskRuns = useTaskRunsContext();
  if (!taskRuns?.loadFailed) return null;
  return (
    <div role="alert" className="flex shrink-0 items-center justify-between gap-3 px-5 py-3 text-sm text-destructive">
      <span>Could not load the automation runs of this task. Retry to update the runs.</span>
      <Button variant="outline" size="sm" disabled={taskRuns.refreshing} onClick={() => void taskRuns.refresh()}>
        {taskRuns.refreshing ? "Retrying…" : "Retry"}
      </Button>
    </div>
  );
}
