const NOT_FOUND_STATUS = 404;
const MAX_RETRIES = 1;

type ErrorWithStatus = { status?: number };

/**
 * Shared retry policy for react-query: never retry a deterministic 404
 * (the resource is gone — retrying only delays the not-found state the UI
 * renders), and retry every other failure at most once.
 */
export const queryRetry = (failureCount: number, error: unknown): boolean => {
  if ((error as ErrorWithStatus | null | undefined)?.status === NOT_FOUND_STATUS) {
    return false;
  }

  return failureCount < MAX_RETRIES;
};
