import type { FactoriesWorkOrder } from "@/api-client";
import { useAutoLoadMoreOnScroll } from "@/hooks/useAutoLoadMoreOnScroll";
import { Button } from "@/components/ui/button";
import { usePermissions } from "@/contexts/usePermissions";
import { cn } from "@/lib/utils";
import { Inbox, Loader2 } from "lucide-react";
import { useCallback, useEffect, useLayoutEffect, useRef, type ReactNode, type RefObject } from "react";

import { LineBoardColumnCardList } from "../pages/LineBoardOrderCard";
import type { MobileBoardColumn } from "./mobileBoardColumns";
import { MOBILE_BOARD_COPY } from "./mobileCopy";

export type ColumnPaging = {
  hasMore: boolean;
  isFetching: boolean;
  isLoading: boolean;
  hasPageError: boolean;
  canRetryFromStart?: boolean;
  onLoadMore: () => void;
};

export function MobileColumn({
  column,
  action,
  hidden,
  cardsPending,
  lane,
  paging,
  renderCard,
}: {
  column: MobileBoardColumn;
  action?: ReactNode;
  hidden: boolean;
  cardsPending: boolean;
  lane: { className?: string; surfaceClassName?: string };
  paging: ColumnPaging;
  renderCard: (order: FactoriesWorkOrder) => ReactNode;
}) {
  const { canAct } = usePermissions();
  const showCreateHint = column.key === "backlog" && canAct("work_orders", "create");
  const listRef = useRef<HTMLUListElement>(null);
  const loadIfVisible = useVisibleColumnLoadMore(listRef, hidden, column.cards.length, paging);
  const showEmpty = !cardsPending && column.cards.length === 0 && !paging.hasMore && !paging.canRetryFromStart;

  return (
    <section
      aria-label={column.title}
      aria-hidden={hidden || undefined}
      inert={hidden || undefined}
      data-testid={`mobile-board-column-${column.key}`}
      className={cn("flex h-full w-full shrink-0 snap-start flex-col p-3", lane.className, lane.surfaceClassName)}
    >
      {action}
      {showEmpty ? (
        <div className="flex flex-1 flex-col items-center justify-center gap-3 px-4 pb-12 text-center">
          <Inbox className="mb-2 size-12 text-muted-foreground/60" strokeWidth={1.25} aria-hidden />
          <h2 className="text-lg font-semibold">{column.emptyDescription}</h2>
          {showCreateHint ? <p className="text-sm text-muted-foreground">Create a task to start work.</p> : null}
        </div>
      ) : (
        <LineBoardColumnCardList
          ref={listRef}
          pending={cardsPending}
          className="flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto pb-24 [scrollbar-width:none]"
          testId={`mobile-board-column-scroll-${column.key}`}
          onRetryFromStart={
            paging.canRetryFromStart && !paging.isFetching && !paging.hasPageError ? paging.onLoadMore : undefined
          }
          onScroll={loadIfVisible}
        >
          {column.cards.map((card) => (
            <li key={card.key}>{renderCard(card.order)}</li>
          ))}
        </LineBoardColumnCardList>
      )}
      {paging.isLoading ? <MobileColumnLoadingMore /> : null}
      {paging.hasPageError && !paging.isFetching ? <MobileColumnPageError onRetry={paging.onLoadMore} /> : null}
    </section>
  );
}

function MobileColumnLoadingMore() {
  return (
    <div
      role="status"
      aria-label={MOBILE_BOARD_COPY.loadingMore}
      className="mt-2 flex h-8 shrink-0 items-center justify-center"
    >
      <Loader2 className="size-4 animate-spin text-muted-foreground" aria-hidden />
    </div>
  );
}

function MobileColumnPageError({ onRetry }: { onRetry: () => void }) {
  return (
    <div className="mt-2 flex shrink-0 flex-col items-center gap-2 px-1">
      <p className="text-center text-[13px] text-destructive" role="alert">
        {MOBILE_BOARD_COPY.loadMoreError}
      </p>
      <Button type="button" variant="outline" size="sm" onClick={onRetry}>
        {MOBILE_BOARD_COPY.loadMoreRetry}
      </Button>
    </div>
  );
}

function useVisibleColumnLoadMore(
  listRef: RefObject<HTMLUListElement | null>,
  hidden: boolean,
  cardCount: number,
  paging: ColumnPaging,
) {
  const pageErrorRef = useRef(paging.hasPageError);
  pageErrorRef.current = paging.hasPageError;
  const loadMoreIfNeeded = useAutoLoadMoreOnScroll({
    hasMore: paging.hasMore && !paging.hasPageError,
    isLoading: paging.isFetching,
    onLoadMore: paging.onLoadMore,
  });
  const hiddenRef = useRef(hidden);
  hiddenRef.current = hidden;
  const loadIfVisible = useCallback(
    (element: HTMLElement | null) => {
      if (hiddenRef.current || pageErrorRef.current) {
        return;
      }
      loadMoreIfNeeded(element);
    },
    [loadMoreIfNeeded],
  );

  useLayoutEffect(() => {
    loadIfVisible(listRef.current);
  }, [cardCount, hidden, paging.hasPageError, listRef, loadIfVisible]);

  useEffect(() => {
    const list = listRef.current;
    if (!list || hidden || paging.hasPageError) {
      return;
    }
    const observer = new ResizeObserver(() => {
      loadIfVisible(list);
    });
    observer.observe(list);
    return () => observer.disconnect();
  }, [cardCount, hidden, paging.hasPageError, listRef, loadIfVisible]);

  return loadIfVisible;
}
