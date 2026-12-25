import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";

import {
  clearGitHubInstallStarted,
  githubAccessKeys,
  markGitHubInstallStarted,
  useGitHubInstallReturn,
} from "./githubInstallReturn";

const scope = { accountId: "account-1", factoryId: "factory-1", githubUserId: "101" };

describe("useGitHubInstallReturn", () => {
  beforeEach(() => {
    localStorage.clear();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("does not check when the user did not go to GitHub", () => {
    const { result } = renderHook(() => useGitHubInstallReturn(scope, ["installation:101"], vi.fn()));

    expect(result.current).toBe(false);
  });

  it("ends the wait after a signed return when new access arrives", () => {
    markGitHubInstallStarted(scope, ["installation:101"]);
    const refetch = vi.fn();
    const { result, rerender } = renderHook(
      ({ keys, returned }) => useGitHubInstallReturn(scope, keys, refetch, returned),
      { initialProps: { keys: ["installation:101"], returned: true } },
    );
    expect(result.current).toBe(true);

    rerender({ keys: ["installation:101", "repository:201"], returned: false });

    expect(result.current).toBe(false);
    const again = renderHook(() => useGitHubInstallReturn(scope, ["installation:101", "repository:201"], refetch));
    expect(again.result.current).toBe(false);
  });

  it("stops the short check when there is no install return", () => {
    vi.useFakeTimers();
    markGitHubInstallStarted(scope, ["installation:101"]);
    const refetch = vi.fn();
    const first = renderHook(() => useGitHubInstallReturn(scope, ["installation:101"], refetch));
    act(() => vi.advanceTimersByTime(6_001));
    expect(first.result.current).toBe(false);

    const later = renderHook(() => useGitHubInstallReturn(scope, ["installation:101"], refetch));

    expect(later.result.current).toBe(false);
  });

  it("keeps waiting after a signed return and stops when the attempt expires", () => {
    vi.useFakeTimers();
    const refetch = vi.fn();
    markGitHubInstallStarted(scope, []);
    const original = renderHook(() => useGitHubInstallReturn(scope, [], refetch));
    act(() => vi.advanceTimersByTime(7_000));
    expect(original.result.current).toBe(false);
    const returned = renderHook(() => useGitHubInstallReturn(scope, [], refetch, true));
    act(() => {
      window.dispatchEvent(new StorageEvent("storage", { storageArea: localStorage }));
    });
    act(() => vi.advanceTimersByTime(7_000));
    expect(original.result.current).toBe(true);
    expect(returned.result.current).toBe(true);
    refetch.mockClear();
    act(() => vi.advanceTimersByTime(3_000));
    expect(refetch).toHaveBeenCalled();

    returned.unmount();
    const reloaded = renderHook(() => useGitHubInstallReturn(scope, [], refetch));
    expect(reloaded.result.current).toBe(true);
    act(() => vi.advanceTimersByTime(120_000));
    expect(original.result.current).toBe(false);
    expect(reloaded.result.current).toBe(false);
  });

  it("does not check for another person or workspace", () => {
    markGitHubInstallStarted(scope, []);

    const otherPerson = renderHook(() =>
      useGitHubInstallReturn({ ...scope, accountId: "account-2" }, [], vi.fn(), true),
    );
    const otherWorkspace = renderHook(() =>
      useGitHubInstallReturn({ ...scope, factoryId: "factory-2" }, [], vi.fn(), true),
    );

    expect(otherPerson.result.current).toBe(false);
    expect(otherWorkspace.result.current).toBe(false);
  });

  it("pauses the signed return check for another GitHub identity and resumes it on switch-back", () => {
    vi.useFakeTimers();
    const otherIdentity = { ...scope, githubUserId: "202" };
    const refetch = vi.fn();
    markGitHubInstallStarted(scope, []);
    const { result, rerender } = renderHook(
      ({ selected, keys, returned }) => useGitHubInstallReturn(selected, keys, refetch, returned),
      { initialProps: { selected: scope, keys: [] as string[], returned: true } },
    );
    expect(result.current).toBe(true);

    rerender({ selected: otherIdentity, keys: ["repository:202"], returned: false });
    expect(result.current).toBe(false);
    act(() => vi.advanceTimersByTime(7_000));
    expect(refetch).not.toHaveBeenCalled();

    rerender({ selected: scope, keys: [], returned: false });
    expect(result.current).toBe(true);
    act(() => vi.advanceTimersByTime(3_000));
    expect(refetch).toHaveBeenCalled();
  });

  it("does not check after the GitHub launch fails", () => {
    markGitHubInstallStarted(scope, []);
    clearGitHubInstallStarted(scope);

    const { result } = renderHook(() => useGitHubInstallReturn(scope, [], vi.fn()));

    expect(result.current).toBe(false);
  });
});

describe("githubAccessKeys", () => {
  it("lists installations, repositories, and install requests once", () => {
    expect(
      githubAccessKeys({
        repositories: [
          { installationId: "101", repositoryId: "201", fullName: "acme/api" },
          { installationId: "101", repositoryId: "202", fullName: "acme/web" },
        ],
        pendingRequests: [{ requestId: "7", accountLogin: "octo" }],
      }),
    ).toEqual(["installation:101", "repository:201", "repository:202", "request:7"]);
  });
});
