import { useCallback, useEffect, useLayoutEffect, useRef } from "react";

const AUTO_LOAD_SCROLL_THRESHOLD_PX = 160;

export function useAutoLoadMoreOnScroll({
  hasMore,
  isLoading,
  onLoadMore,
  resumeAfterLoading,
}: {
  hasMore?: boolean;
  isLoading?: boolean;
  onLoadMore?: () => void;
  resumeAfterLoading?: boolean;
}) {
  const requestedRef = useRef(false);
  const resetTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const deferredScroll = useRef<HTMLElement | null>(null);

  useLayoutEffect(() => {
    if (isLoading) {
      return;
    }
    requestedRef.current = false;
  }, [hasMore, isLoading]);

  useEffect(() => {
    return () => {
      if (resetTimerRef.current == null) {
        return;
      }
      clearTimeout(resetTimerRef.current);
    };
  }, []);

  const loadMoreIfNeeded = useCallback(
    (element: HTMLElement | null) => {
      if (!element || !hasMore || !onLoadMore) return;

      const remainingScroll = element.scrollHeight - element.scrollTop - element.clientHeight;
      if (remainingScroll > AUTO_LOAD_SCROLL_THRESHOLD_PX) return;

      if (isLoading) {
        if (resumeAfterLoading) deferredScroll.current = element;
        return;
      }
      if (requestedRef.current) return;
      requestedRef.current = true;
      onLoadMore();
      if (isLoading !== undefined) {
        return;
      }
      if (resetTimerRef.current != null) {
        clearTimeout(resetTimerRef.current);
      }
      resetTimerRef.current = setTimeout(() => {
        requestedRef.current = false;
        resetTimerRef.current = null;
      }, 0);
    },
    [hasMore, isLoading, onLoadMore, resumeAfterLoading],
  );

  useEffect(() => {
    if (isLoading) return;
    const element = deferredScroll.current;
    deferredScroll.current = null;
    if (element?.isConnected) loadMoreIfNeeded(element);
  }, [isLoading, loadMoreIfNeeded]);

  return loadMoreIfNeeded;
}
