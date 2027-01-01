import { Navigate, useNavigate, useParams, useSearchParams } from "react-router";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { useWorkOrder } from "@/hooks/useFactoryData";
import { useDescribeRun } from "@/hooks/useCanvasData";
import { useRunFactoryCustomAutomation } from "@/hooks/useFactoryCustomAutomationData";
import { WorkspacePageHeader } from "../layout/WorkspacePageHeader";
import { parseFactoryAppNavFrom, workOrderDetailPath } from "../lib/factoryPagePaths";
import { factoryAutomationRunHistoryPath } from "../lib/factoryAutomationRunHistoryPath";
import { FactoryAutomationRunHistory } from "./automationRunHistory/FactoryAutomationRunHistory";
import { taskPageNumber } from "./automationRunHistory/runHistoryData";
import { FactoryAppCanvasRedirect } from "./factoryAppCanvasGuards";
import { useFactoryAppCanvasRoute } from "./useFactoryAppCanvasRoute";

/** Run inspection keeps the automation implementation out of the task flow. */
export function FactoryAutomationRunPage() {
  const route = useFactoryAppCanvasRoute();
  const { runId } = useParams<{ runId: string }>();
  const navigate = useNavigate();
  const [params] = useSearchParams();
  if (route.shouldRedirect) {
    return <FactoryAppCanvasRedirect organizationId={route.organizationId} factoryKey={route.factoryKey} />;
  }
  if (route.canvas && runId && params.get("view") === "task") {
    return <ReviewTaskRedirect route={route} runId={runId} />;
  }
  return (
    <div className="absolute inset-0 flex flex-col bg-background" data-testid="factory-automation-run-page">
      <WorkspacePageHeader
        variant="entity"
        title={route.canvas?.metadata?.name?.trim() || "Run history"}
        backHref={route.back.href}
        backLabel={route.back.label}
      />
      {route.canvas && runId && params.get("retrigger") === "review" && <RetriggerReview route={route} runId={runId} />}
      {route.canvasLoading ? (
        <p role="status" className="p-6 text-sm text-muted-foreground">
          Loading run history…
        </p>
      ) : (
        <FactoryAutomationRunHistory
          organizationId={route.organizationId}
          factoryId={route.factoryId}
          canvasId={route.appId}
          selectedRunId={runId ?? null}
          onSelectRun={(id) =>
            navigate(
              factoryAutomationRunHistoryPath(route.organizationId, route.factoryKey, route.appId, id, {
                from: parseFactoryAppNavFrom(route.from),
                lineId: route.lineId ?? undefined,
                orderNumber: route.orderNumber ?? undefined,
              }),
            )
          }
        />
      )}
    </div>
  );
}

type ReviewLinkProps = { route: ReturnType<typeof useFactoryAppCanvasRoute>; runId: string };

function ReviewTaskRedirect({ route, runId }: ReviewLinkProps) {
  const { organizationId, factoryKey, appId } = route;
  const review = useDescribeRun(appId, runId, true, true);
  const linked = review.data?.run?.task;
  // Archived tasks still appear on runs, but the task popup cannot load them.
  const order = useWorkOrder(organizationId, route.factoryId, linked?.id ?? "");
  if (review.isLoading || order.isFetching) return <p role="status">Loading task…</p>;

  const number = taskPageNumber(linked?.key);
  if (!number || order.isError || !order.data)
    return <Navigate replace to={factoryAutomationRunHistoryPath(organizationId, factoryKey, appId, runId)} />;

  const task = workOrderDetailPath(organizationId, factoryKey, number);
  return <Navigate replace to={`${task}?reviewRun=${encodeURIComponent(runId)}`} />;
}

function RetriggerReview({ route, runId }: ReviewLinkProps) {
  const navigate = useNavigate();
  const { organizationId, factoryId, factoryKey, appId } = route;
  const start = useRunFactoryCustomAutomation(organizationId, factoryId);
  const showRun = (id: string) =>
    navigate(factoryAutomationRunHistoryPath(organizationId, factoryKey, appId, id), { replace: true });
  const cancel = () => {
    if (!start.isPending) showRun(runId);
  };
  const retrigger = () =>
    start.mutate(
      { automationId: appId, reviewRunId: runId },
      {
        onSuccess: (data) => {
          if (data.runId) showRun(data.runId);
        },
      },
    );

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) cancel();
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Retrigger review?</DialogTitle>
          <DialogDescription>Review the latest commit on this pull request.</DialogDescription>
        </DialogHeader>
        {start.isError && <p role="alert">{start.error.message}</p>}
        <DialogFooter>
          <Button variant="outline" disabled={start.isPending} onClick={cancel}>
            Cancel
          </Button>
          <Button disabled={start.isPending} onClick={retrigger}>
            {start.isPending ? "Starting…" : "Retrigger"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
