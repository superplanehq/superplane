import type { FactoriesFactoryLine, FactoriesWorkOrder } from "@/api-client";

import type { ColumnKey } from "../lib/columnAutomations";
import { orderedLineBoardStages } from "../lib/lineBoardStages";
import {
  buildLinePhaseBoard,
  collectLineBacklogOrders,
  collectLineDoneOrders,
  collectLineVerifyOrders,
  resolveColumnGlyph,
  visibleLineStageColumns,
  type PhaseGlyphKind,
} from "../lib/linePhaseRuns";

export type MobileBoardPagingKey = "backlog" | "open" | "done";

export type MobileBoardColumnTotalCounts = {
  backlog?: number | null;
  done?: number | null;
};

export type MobileBoardCard = {
  /** Stable React key: the task id, or the execution id on a phase column. */
  key: string;
  order: FactoriesWorkOrder;
};

export type MobileBoardColumn = {
  key: ColumnKey;
  title: string;
  cards: MobileBoardCard[];
  /** Which paged query feeds this column, for load-more on scroll. */
  paging: MobileBoardPagingKey;
  /** Live state glyph on a phase column. Bookend columns have none. */
  glyph?: PhaseGlyphKind;
  emptyDescription: string;
  /** Null hides an uncertain total; an absent total permits a local card count. */
  totalCount?: number | null;
};

function cardsForOrders(orders: FactoriesWorkOrder[]): MobileBoardCard[] {
  return orders.flatMap((order) => (order.id ? [{ key: order.id, order }] : []));
}

function doneColumnTotalCount(serverTotal: MobileBoardColumn["totalCount"], cards: MobileBoardCard[]) {
  if (serverTotal == null) return serverTotal;
  const openOnDoneStep = cards.filter((card) => card.order.state !== "STATE_CLOSED").length;
  return serverTotal + openOnDoneStep;
}

/**
 * One flat list of columns for the phone board, in the same order as the
 * desktop line board: Backlog, each line phase, Verify, Done. The phone shows
 * one column at a time, so every column gets a title and an empty-state line.
 */
export function buildMobileBoardColumns(
  line: FactoriesFactoryLine,
  workOrders: FactoriesWorkOrder[],
  apps: Array<{ id?: string; name?: string; columnKey?: string }>,
  totalCounts?: MobileBoardColumnTotalCounts,
): MobileBoardColumn[] {
  const fullBoard = buildLinePhaseBoard(line, workOrders, apps);
  const verifyOrders = collectLineVerifyOrders(fullBoard, workOrders, line);
  const hasVerifyStage = orderedLineBoardStages(line).some((stage) => stage.key === "verify");
  const stageColumns = visibleLineStageColumns(fullBoard, verifyOrders, hasVerifyStage);
  const backlogOrders = collectLineBacklogOrders(workOrders);
  const doneCards = cardsForOrders(collectLineDoneOrders(workOrders, line, fullBoard));

  const systemColumns: MobileBoardColumn[] = [
    {
      key: "backlog",
      title: "Backlog",
      cards: cardsForOrders(backlogOrders),
      paging: "backlog",
      emptyDescription: "No tasks in Backlog.",
      totalCount: totalCounts?.backlog,
    },
    ...stageColumns.map(
      (column): MobileBoardColumn => ({
        key: (column.stageKey ?? `phase-${column.stepIndex}`) as ColumnKey,
        title: column.stepName,
        cards: column.runs.map((run) => ({ key: run.executionId, order: run.order })),
        paging: "open",
        glyph: resolveColumnGlyph(column),
        emptyDescription: `No tasks in ${column.stepName}.`,
      }),
    ),
    {
      key: "verify",
      title: "Verify",
      cards: cardsForOrders(verifyOrders),
      paging: "open",
      emptyDescription: "No tasks in Verify.",
    },
    {
      key: "done",
      title: "Done",
      cards: doneCards,
      paging: "done",
      emptyDescription: "No tasks in Done.",
      totalCount: doneColumnTotalCount(totalCounts?.done, doneCards),
    },
  ];
  const byKey = new Map(systemColumns.map((column) => [column.key, column]));
  const phaseNames = new Map(stageColumns.map((column) => [column.stepIndex, column.stepName]));

  return orderedLineBoardStages(line, phaseNames).flatMap((stage) => {
    if (stage.kind === "STAGE_KIND_PHASE" && stage.stepIndex === undefined && stage.key !== "verify") {
      return [
        {
          key: stage.key as ColumnKey,
          title: stage.name,
          cards: [],
          paging: "open" as const,
          emptyDescription: "No tasks in this stage.",
        },
      ];
    }
    const column = byKey.get(stage.key as ColumnKey);
    return column ? [{ ...column, title: stage.name }] : [];
  });
}

/** Index of the column currently snapped into view, from the carousel scroll offset. */
export function activeColumnIndex(scrollLeft: number, columnWidth: number, columnCount: number): number {
  if (columnWidth <= 0 || columnCount <= 0) {
    return 0;
  }
  const index = Math.round(scrollLeft / columnWidth);
  return Math.min(Math.max(index, 0), columnCount - 1);
}
