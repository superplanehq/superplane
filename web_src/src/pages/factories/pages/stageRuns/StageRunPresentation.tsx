import { Check, CircleDashed, Clock3, Loader2, TriangleAlert } from "lucide-react";
import { cn } from "@/lib/utils";
import { STAGE_RUN_STATUSES } from "../../lib/stageRunPresentation";

export function StageRunStatus({ status = "unknown", badge = false }: { status?: string; badge?: boolean }) {
  const label = STAGE_RUN_STATUSES[status as keyof typeof STAGE_RUN_STATUSES] ?? "Unknown";
  return (
    <span
      className={cn(
        "whitespace-nowrap text-xs font-medium",
        badge && "rounded-full px-2 py-0.5",
        ["running", "queued"].includes(status) && "text-blue-700 dark:text-blue-300",
        status === "completed" && "text-emerald-700 dark:text-emerald-300",
        status === "failed" && "text-red-700 dark:text-red-300",
        badge && status === "failed" && "bg-red-500/15",
        badge && status === "completed" && "bg-emerald-500/15",
        badge && ["running", "queued"].includes(status) && "bg-blue-500/15",
        !["running", "queued", "completed", "failed"].includes(status) && "text-muted-foreground",
      )}
    >
      {label}
    </span>
  );
}

export function StageRunIcon({ status }: { status?: string }) {
  if (status === "failed") return <TriangleAlert className="size-3.5 text-red-600 dark:text-red-300" aria-hidden />;
  if (status === "completed") return <Check className="size-3.5 text-emerald-600 dark:text-emerald-300" aria-hidden />;
  if (status === "queued") return <Clock3 className="size-3.5 text-blue-600 dark:text-blue-300" aria-hidden />;
  if (status === "running" || status === "cancelling")
    return (
      <Loader2
        className="size-3.5 animate-spin text-blue-600 motion-reduce:animate-none dark:text-blue-300"
        aria-hidden
      />
    );
  return <CircleDashed className="size-3.5 text-muted-foreground" aria-hidden />;
}
