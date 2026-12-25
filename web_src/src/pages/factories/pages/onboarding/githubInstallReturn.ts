import type { MeDescribeVcsProviderOnboardingResponse } from "@/api-client";
import { useEffect, useState } from "react";

const STORAGE_PREFIX = "superplane:github-install-started";
const MARKER_MAX_AGE_MS = 10 * 60_000;
const CHECK_DURATION_MS = 6_000;
const RETURN_CHECK_DURATION_MS = 2 * 60_000;
const CHECK_POLL_INTERVAL_MS = 1_000;
const RETURN_POLL_INTERVAL_MS = 3_000;
export const GITHUB_INSTALL_RETURN_PARAM = "githubInstallReturned";

interface InstallMarker {
  startedAt: number;
  knownKeys: string[];
  checkStartedAt?: number;
  returnedAt?: number;
}

interface InstallCheck {
  storageKey: string;
  startedAt: number;
  until: number;
  pollInterval: number;
  knownKeys: string[];
}

/** Each person tracks their own GitHub round trip per workspace. */
export interface GitHubInstallScope {
  accountId: string;
  factoryId: string;
}

function storageKey({ accountId, factoryId }: GitHubInstallScope): string | null {
  if (!accountId || !factoryId) return null;
  return `${STORAGE_PREFIX}:${accountId}:${factoryId}`;
}

/** Installations, repositories, and install requests that the user can already see. */
export function githubAccessKeys(data: MeDescribeVcsProviderOnboardingResponse | undefined): string[] | undefined {
  if (!data) return undefined;
  const repositories = (data.repositories ?? []).flatMap((repository) => [
    `installation:${repository.installationId}`,
    `repository:${repository.repositoryId}`,
  ]);
  const requests = (data.pendingRequests ?? []).map((request) => `request:${request.requestId}`);
  return [...new Set([...repositories, ...requests])];
}

export function markGitHubInstallStarted(scope: GitHubInstallScope, knownKeys: string[]): void {
  const key = storageKey(scope);
  if (!key) return;
  const marker: InstallMarker = { startedAt: Date.now(), knownKeys };
  localStorage.setItem(key, JSON.stringify(marker));
}

export function clearGitHubInstallStarted(scope: GitHubInstallScope): void {
  const key = storageKey(scope);
  if (key) localStorage.removeItem(key);
}

function readMarker(key: string): InstallMarker | null {
  try {
    const marker = JSON.parse(localStorage.getItem(key) ?? "null") as InstallMarker | null;
    if (!marker) return null;
    const expiresAt =
      marker.returnedAt === undefined
        ? marker.startedAt + MARKER_MAX_AGE_MS
        : marker.returnedAt + RETURN_CHECK_DURATION_MS;
    if (Date.now() >= expiresAt) return null;
    return marker;
  } catch {
    return null;
  }
}

function activeCheck(key: string, marker: InstallMarker | null): InstallCheck | null {
  if (!marker || marker.checkStartedAt === undefined) return null;
  const until =
    marker.returnedAt === undefined
      ? Math.min(marker.checkStartedAt + CHECK_DURATION_MS, marker.startedAt + MARKER_MAX_AGE_MS)
      : marker.returnedAt + RETURN_CHECK_DURATION_MS;
  if (Date.now() >= until) return null;
  return {
    storageKey: key,
    startedAt: marker.startedAt,
    until,
    pollInterval: marker.returnedAt === undefined ? CHECK_POLL_INTERVAL_MS : RETURN_POLL_INTERVAL_MS,
    knownKeys: marker.knownKeys,
  };
}

/**
 * Check briefly when the user returns to the tab, including for install requests.
 * A signed setup return gives the catalog more time to verify access. The marker
 * only affects this account and workspace's UI; it does not identify an installation.
 */
export function useGitHubInstallReturn(
  scope: GitHubInstallScope,
  keys: string[] | undefined,
  refetch: () => unknown,
  returnedFromGitHub = false,
): boolean {
  const key = storageKey(scope);
  const [pendingCheck, setCheck] = useState<InstallCheck | null>(null);
  const check = pendingCheck?.storageKey === key ? pendingCheck : null;

  useEffect(() => {
    if (!key) return;
    const onVisible = () => {
      if (document.visibilityState !== "visible") return;
      const marker = readMarker(key);
      if (marker && marker.checkStartedAt === undefined) {
        marker.checkStartedAt = Date.now();
        localStorage.setItem(key, JSON.stringify(marker));
      }
      setCheck(activeCheck(key, marker));
    };
    if (returnedFromGitHub) {
      const marker = readMarker(key);
      if (marker && marker.returnedAt === undefined) {
        marker.returnedAt = Date.now();
        marker.checkStartedAt ??= marker.returnedAt;
        localStorage.setItem(key, JSON.stringify(marker));
      }
    }
    const syncCheck = () => setCheck(activeCheck(key, readMarker(key)));
    const onStorage = (event: StorageEvent) => {
      if (event.storageArea === localStorage && (event.key === key || event.key === null)) syncCheck();
    };
    if (document.visibilityState === "visible") onVisible();
    else syncCheck();
    document.addEventListener("visibilitychange", onVisible);
    window.addEventListener("storage", onStorage);
    return () => {
      document.removeEventListener("visibilitychange", onVisible);
      window.removeEventListener("storage", onStorage);
    };
  }, [key, returnedFromGitHub]);

  const arrived = Boolean(check && keys?.some((key) => !check.knownKeys.includes(key)));

  useEffect(() => {
    if (!check) return;
    if (arrived) {
      if (readMarker(check.storageKey)?.startedAt === check.startedAt) localStorage.removeItem(check.storageKey);
      setCheck(null);
      return;
    }
    const poll = window.setInterval(() => void refetch(), check.pollInterval);
    const stop = window.setTimeout(() => setCheck(null), Math.max(0, check.until - Date.now()));
    return () => {
      window.clearInterval(poll);
      window.clearTimeout(stop);
    };
  }, [check, arrived, refetch]);

  return Boolean(check) && !arrived;
}
