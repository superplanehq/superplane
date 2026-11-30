import type { FactoriesWorkOrderCheckScore, FactoriesWorkOrderSummary } from "@/api-client";
import { useRevealAfterPending } from "@/hooks/useRevealAfterPending";
import { cn } from "@/lib/utils";
import { Skeleton } from "@/ui/skeleton";
import { useContext, useMemo, type ComponentProps, type ReactNode, type Ref } from "react";
import { LineBoardAutomationContext } from "./lineBoardAutomationContext";
import { eligibleTaskAutomations } from "../lib/customAutomationEligibility";
import { CustomAutomationRunAction } from "./CustomAutomationRunAction";

import { useFactoriesLayout } from "../layout/factoriesLayoutContext";
import {
  boardCardLoadsConfidenceChecks,
  clarityScoreFromChecks,
  confidenceScoreFromChecks,
} from "../lib/confidenceScore";
import { planningReviewFromChecks, planningReviewLevel } from "../lib/planningReviewScore";
import { mergeConfidenceHeadline } from "../lib/mergeConfidenceScore";
import { LOADING_REVEAL_CLASSNAME } from "../lib/loadingReveal";
import { buildWorkOrderListEntry } from "../lib/workOrderListModel";
import { WorkOrderCard, type WorkOrderCardContext } from "../workOrders/WorkOrderCard";
import { draftCardAgentIsWorking, planningSessionHasPendingSurvey } from "./planningSessionView";
import { factoryShowsClarity, factoryShowsConfidence } from "./planningSettingsModel";

const FILTER_CARD_SKELETON_COUNT = 3;
const FILTER_LOADING_LABEL = "Loading tasks";

export function LineBoardOrderCardSkeleton() {
  return (
    <div className="w-full rounded-md border border-border bg-card p-2.5 shadow-sm">
      <Skeleton className="h-4 w-3/4" />
      <div className="mt-3 flex items-center justify-between gap-2">
        <Skeleton className="h-3 w-16" />
        <Skeleton className="size-5 rounded-full" />
      </div>
    </div>
  );
}

export function LineBoardColumnCardList({
  pending,
  className,
  testId,
  onScroll,
  children,
  ref,
}: {
  pending: boolean;
  className: string;
  testId?: string;
  onScroll?: (element: HTMLElement) => void;
  children: ReactNode;
  ref?: Ref<HTMLUListElement>;
}) {
  const reveal = useRevealAfterPending(pending);

  return (
    <ul
      ref={ref}
      className={cn(className, reveal && LOADING_REVEAL_CLASSNAME)}
      data-testid={testId}
      data-reveal={reveal ? "" : undefined}
      role={pending ? "status" : undefined}
      aria-label={pending ? FILTER_LOADING_LABEL : undefined}
      aria-busy={pending || undefined}
      onScroll={onScroll ? (event) => onScroll(event.currentTarget) : undefined}
    >
      {pending
        ? Array.from({ length: FILTER_CARD_SKELETON_COUNT }, (_, index) => (
            <li key={index}>
              <LineBoardOrderCardSkeleton />
            </li>
          ))
        : children}
    </ul>
  );
}

export function LineBoardOrderCard({
  order,
  workOrderCardContext,
  onOpenWorkOrder,
  isAnalyzing = false,
  creditLabel,
  showMergeConfidence = true,
}: {
  order: FactoriesWorkOrderSummary;
  workOrderCardContext: WorkOrderCardContext;
  onOpenWorkOrder: (orderId: string, order?: FactoriesWorkOrderSummary) => void;
  isAnalyzing?: boolean;
  creditLabel?: string;
  showMergeConfidence?: boolean;
}) {
  return (
    <LineBoardWorkOrderCard
      order={order}
      workOrderCardContext={workOrderCardContext}
      isAnalyzing={isAnalyzing}
      creditLabel={creditLabel}
      showMergeConfidence={showMergeConfidence}
      onOpen={() => {
        if (order.id) {
          onOpenWorkOrder(order.id, order);
        }
      }}
    />
  );
}

export function LineBoardWorkOrderCard({
  order,
  workOrderCardContext,
  onOpen,
  isAnalyzing = false,
  creditLabel,
  showMergeConfidence = true,
}: {
  order: FactoriesWorkOrderSummary;
  workOrderCardContext: WorkOrderCardContext;
  onOpen: () => void;
  isAnalyzing?: boolean;
  creditLabel?: string;
  showMergeConfidence?: boolean;
}) {
  const { factory } = useFactoriesLayout();
  const { automations, canUpdate } = useContext(LineBoardAutomationContext);
  const eligibleAutomations = canUpdate ? eligibleTaskAutomations(automations, order) : [];
  const entry = useMemo(() => buildWorkOrderListEntry(order, factory), [factory, order]);
  const showConfidence = boardCardLoadsConfidenceChecks(entry.displayStatus);
  const session = order.planningSession;
  const scores = cardScores(showConfidence, order.checkScores, session, isAnalyzing, {
    showClarity: factoryShowsClarity(factory),
    showConfidence: factoryShowsConfidence(factory),
    showMergeConfidence,
  });

  return (
    <div>
      <WorkOrderCard
        {...workOrderCardContext}
        entry={entry}
        {...scores}
        hasAgentQuestion={showConfidence && planningSessionHasPendingSurvey(session)}
        creditLabel={creditLabel}
        onOpen={onOpen}
      />
      {order.id && workOrderCardContext.factoryId && eligibleAutomations.length > 0 ? (
        <CustomAutomationRunAction
          organizationId={workOrderCardContext.organizationId}
          factoryId={workOrderCardContext.factoryId}
          workOrderId={order.id}
          automations={eligibleAutomations}
        />
      ) : null}
    </div>
  );
}

/**
 * Scores come from the list. The thinking state follows the planning session
 * summary on that list. A local backlog run still counts until the first score.
 * The opened card loads the full session.
 */
function cardScores(
  showConfidence: boolean,
  checks: FactoriesWorkOrderCheckScore[] | undefined,
  session: FactoriesWorkOrderSummary["planningSession"],
  backlogAnalyzing: boolean,
  visibility: { showClarity: boolean; showConfidence: boolean; showMergeConfidence: boolean },
): Pick<
  ComponentProps<typeof WorkOrderCard>,
  | "clarityScore"
  | "confidenceScore"
  | "isAnalyzing"
  | "showClarity"
  | "showConfidenceScore"
  | "reviewMetrics"
  | "mergeConfidence"
> {
  const mergeConfidence = mergeConfidenceFields(checks, visibility.showMergeConfidence);
  if (!showConfidence) {
    return { isAnalyzing: false, showClarity: false, showConfidenceScore: false, ...mergeConfidence };
  }
  const review = planningReviewFromChecks(
    checks?.map((check) => ({
      id: check.key || check.name || "check",
      key: check.key,
      name: check.name ?? "",
      score: check.score ?? 0,
      maxScore: check.maxScore ?? 0,
      level: planningReviewLevel(check.score ?? 0),
    })),
  );
  if (review) {
    // Review scoring is not optional, so the stored Confidence setting
    // never hides review scores.
    return {
      clarityScore: undefined,
      confidenceScore: review.headline.score,
      showClarity: false,
      showConfidenceScore: true,
      reviewMetrics: review.metrics,
      isAnalyzing: draftCardAgentIsWorking(session, backlogAnalyzing, review.headline.score),
      ...mergeConfidence,
    };
  }
  const clarityScore = visibility.showClarity ? clarityScoreFromChecks(checks) : undefined;
  const confidenceScore = visibility.showConfidence ? confidenceScoreFromChecks(checks) : undefined;
  return {
    clarityScore,
    confidenceScore,
    showClarity: visibility.showClarity,
    showConfidenceScore: visibility.showConfidence,
    isAnalyzing: draftCardAgentIsWorking(session, backlogAnalyzing, clarityScore ?? confidenceScore),
    ...mergeConfidence,
  };
}

function mergeConfidenceFields(
  checks: FactoriesWorkOrderCheckScore[] | undefined,
  showMergeConfidence: boolean,
): { mergeConfidence?: ReturnType<typeof mergeConfidenceHeadline> } {
  if (!showMergeConfidence) {
    return {};
  }
  return { mergeConfidence: mergeConfidenceHeadline(checks) };
}
