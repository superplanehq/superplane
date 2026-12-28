import { focusManager, QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { createElement, type ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";

const { describeSource, configureSource, disableSource } = vi.hoisted(() => ({
  describeSource: vi.fn(),
  configureSource: vi.fn(),
  disableSource: vi.fn(),
}));
vi.mock("@/api-client", () => ({
  factoriesDescribeFactoryConfigurationSource: describeSource,
  factoriesConfigureFactoryConfigurationSource: configureSource,
  factoriesDisableFactoryConfigurationSource: disableSource,
}));

import { GitHubSyncStatus } from "@/pages/factories/pages/settings/GitHubSyncStatus";
import { render, screen, within } from "@testing-library/react";
import { factoryQueryKeys } from "./useFactoryData";
import {
  useFactoryConfigurationSource,
  useConfigureFactoryConfigurationSource,
  useDisableFactoryConfigurationSource,
} from "./useFactoryConfigurationSource";

const sourceKey = () => factoryQueryKeys.configurationSource("org", "workspace");
const detailKey = () => factoryQueryKeys.detail("org", "workspace");
const success = {
  enabled: true,
  status: "successful",
  successfulCommit: "abc",
  successfulAt: new Date().toISOString(),
};
const clients: QueryClient[] = [];
function setup() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  clients.push(client);
  client.setQueryData(detailKey(), { id: "workspace", name: "Before", configurationSource: { enabled: false } });
  return {
    client,
    wrapper: ({ children }: { children: ReactNode }) => createElement(QueryClientProvider, { client }, children),
  };
}

beforeEach(() => vi.clearAllMocks());
afterEach(() => {
  clients.splice(0).forEach((client) => client.clear());
  focusManager.setFocused(undefined);
});

describe("workspace configuration source", () => {
  it("refreshes applied workspace and automation data only when the successful check changes", async () => {
    const { client, wrapper } = setup();
    const appsKey = factoryQueryKeys.apps("org", "workspace");
    client.setQueryData(appsKey, [{ id: "canvas-a" }]);
    const ownCanvasKey = ["canvases", "detail", "org", "canvas-a"];
    const otherCanvasKey = ["canvases", "detail", "org", "canvas-b"];
    const otherAppsKey = factoryQueryKeys.apps("org", "other-workspace");
    client.setQueryData(ownCanvasKey, {});
    client.setQueryData(otherCanvasKey, {});
    client.setQueryData(otherAppsKey, [{ id: "canvas-b" }]);
    describeSource.mockResolvedValue({ data: { source: success } });
    const { result } = renderHook(() => useFactoryConfigurationSource("org", "workspace"), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(client.getQueryState(appsKey)?.isInvalidated).toBe(true);
    expect(client.getQueryState(ownCanvasKey)?.isInvalidated).toBe(true);
    expect(client.getQueryState(otherCanvasKey)?.isInvalidated).toBe(false);
    expect(client.getQueryState(otherAppsKey)?.isInvalidated).toBe(false);
    expect(client.getQueryData(detailKey())).toMatchObject({ configurationSource: success });
    client.setQueryData(appsKey, []);
    await act(async () => {
      await result.current.refetch();
    });
    expect(client.getQueryState(appsKey)?.isInvalidated).toBe(false);
    // A retry can reapply the same Git commit after a manual edit.
    describeSource.mockResolvedValue({
      data: { source: { ...success, successfulAt: new Date(Date.parse(success.successfulAt) + 1000).toISOString() } },
    });
    await act(async () => {
      await result.current.refetch();
    });
    expect(client.getQueryState(appsKey)?.isInvalidated).toBe(true);
  });

  it("refreshes applied data when disable reveals a completed sync", async () => {
    const { client, wrapper } = setup();
    const appsKey = factoryQueryKeys.apps("org", "workspace");
    client.setQueryData(appsKey, []);
    client.setQueryData(sourceKey(), { enabled: true, status: "syncing" });
    disableSource.mockResolvedValue({ data: { source: { ...success, enabled: false, status: "disabled" } } });
    const { result } = renderHook(() => useDisableFactoryConfigurationSource("org", "workspace"), { wrapper });
    await act(async () => {
      await result.current.mutateAsync();
    });
    expect(client.getQueryState(appsKey)?.isInvalidated).toBe(true);
    client.setQueryData(appsKey, []);
    await act(async () => {
      await result.current.mutateAsync();
    });
    expect(client.getQueryState(appsKey)?.isInvalidated).toBe(false);
  });

  it("refreshes workspace configuration while an active Spend request finishes", async () => {
    const { client, wrapper } = setup();
    const listKey = factoryQueryKeys.list("org");
    const day = new Date().toISOString().slice(0, 10);
    const spendKey = [
      ...factoryQueryKeys.metrics("org", "workspace"),
      "spend",
      false,
      { from: day, to: day, labels: [], automationIds: [], ownerIds: [] },
    ];
    const cachedSpend = { view: "spend", current: { modelMicros: "1000000" } };
    const refreshedSpend = { view: "spend", current: { modelMicros: "2000000" } };
    const refreshedWorkspace = { id: "workspace", name: "After", configurationSource: success };
    client.setQueryData(listKey, [{ id: "workspace", name: "Before" }]);
    client.setQueryData(spendKey, cachedSpend);

    let finishSpend: (report: typeof refreshedSpend) => void = () => {};
    const requestSpend = vi.fn(
      ({ signal }: { signal: AbortSignal }) =>
        new Promise<typeof refreshedSpend>((resolve, reject) => {
          finishSpend = resolve;
          signal.addEventListener("abort", () => reject(signal.reason), { once: true });
        }),
    );
    const { result: spend } = renderHook(
      () => {
        useQuery({ queryKey: detailKey(), staleTime: Infinity, queryFn: async () => refreshedWorkspace });
        return useQuery({ queryKey: spendKey, queryFn: requestSpend });
      },
      { wrapper },
    );
    await waitFor(() => expect(requestSpend).toHaveBeenCalledTimes(1));
    const [{ signal }] = requestSpend.mock.calls[0];
    expect(spend.current.isRefetching).toBe(true);

    describeSource.mockResolvedValue({ data: { source: success } });
    const { result: source } = renderHook(() => useFactoryConfigurationSource("org", "workspace"), { wrapper });
    await waitFor(() => expect(source.current.data).toEqual(success));

    expect(signal.aborted).toBe(false);
    expect(requestSpend).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(client.getQueryData(listKey)).toEqual([refreshedWorkspace]));
    expect(client.getQueryData(detailKey())).toEqual(refreshedWorkspace);
    expect(spend.current.data).toEqual(cachedSpend);

    await act(async () => finishSpend(refreshedSpend));
    await waitFor(() => expect(spend.current.data).toEqual(refreshedSpend));

    const nextSpend = { view: "spend", current: { modelMicros: "3000000" } };
    requestSpend.mockResolvedValueOnce(nextSpend);
    describeSource.mockResolvedValue({
      data: { source: { ...success, successfulAt: new Date(Date.parse(success.successfulAt) + 1_000).toISOString() } },
    });
    await act(async () => {
      await source.current.refetch();
    });
    await waitFor(() => expect(spend.current.data).toEqual(nextSpend));
  });

  it("resumes polling after an initial error when the loaded workspace has sync enabled", async () => {
    focusManager.setFocused(true);
    const { client, wrapper } = setup();
    client.setQueryData(detailKey(), { id: "workspace", configurationSource: { enabled: true } });
    describeSource.mockRejectedValueOnce(new Error("Unavailable")).mockResolvedValue({ data: { source: success } });
    const { result } = renderHook(() => useFactoryConfigurationSource("org", "workspace"), { wrapper });
    await waitFor(() => expect(result.current.isError).toBe(true));
    await waitFor(() => expect(result.current.data?.status).toBe("successful"), { timeout: 7_000 });
  }, 10_000);

  it("keeps the last confirmed source and success until configure and disable are confirmed", async () => {
    const { client, wrapper } = setup();
    client.setQueryData(sourceKey(), success);
    client.setQueryData(detailKey(), { id: "workspace", configurationSource: success });
    let resolveConfigure: (value: unknown) => void = () => {};
    configureSource.mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveConfigure = resolve;
        }),
    );
    const { result } = renderHook(
      () => ({
        configure: useConfigureFactoryConfigurationSource("org", "workspace"),
        disable: useDisableFactoryConfigurationSource("org", "workspace"),
      }),
      { wrapper },
    );
    act(() =>
      result.current.configure.mutate({
        repositoryId: 42,
        branch: "release/test",
        manifestPath: "workspaces/delivery.yaml",
      }),
    );
    await waitFor(() => expect(configureSource).toHaveBeenCalled());
    expect(client.getQueryData(sourceKey())).toEqual(success);
    const pending = { ...success, status: "pending", generation: "2" };
    await act(async () => {
      resolveConfigure({ data: { source: pending } });
    });
    await waitFor(() => expect(result.current.configure.isSuccess).toBe(true));
    expect(client.getQueryData(sourceKey())).toEqual(pending);
    expect(configureSource.mock.calls[0][0].body).toMatchObject({
      manifestPath: "workspaces/delivery.yaml",
      branch: "release/test",
    });

    let resolveDisable: (value: unknown) => void = () => {};
    disableSource.mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveDisable = resolve;
        }),
    );
    act(() => result.current.disable.mutate());
    await waitFor(() => expect(disableSource).toHaveBeenCalled());
    expect(client.getQueryData(detailKey())).toMatchObject({ configurationSource: { enabled: true } });
    await act(async () => {
      resolveDisable({ data: { source: { ...pending, enabled: false, status: "disabled" } } });
    });
    await waitFor(() => expect(result.current.disable.isSuccess).toBe(true));
    expect(client.getQueryData(detailKey())).toMatchObject({ configurationSource: { enabled: false } });
  });

  it("retains the failed source when status refresh is unavailable", async () => {
    const { client, wrapper } = setup();
    const failed = {
      ...success,
      status: "failed",
      attemptedCommit: "def",
      diagnostics: [{ path: "automations/review.yml", field: "spec", line: 9, column: 2 }],
    };
    describeSource.mockResolvedValueOnce({ data: { source: failed } }).mockRejectedValue(new Error("Unavailable"));
    const { result, unmount } = renderHook(() => useFactoryConfigurationSource("org", "workspace"), { wrapper });
    await waitFor(() => expect(result.current.data?.status).toBe("failed"));
    await act(async () => {
      await result.current.refetch();
    });
    expect(result.current.data).toMatchObject(failed);
    expect(client.getQueryData(detailKey())).toMatchObject({
      configurationSource: { enabled: true, status: "failed" },
    });
    unmount();
    expect(client.getQueryCache().find({ queryKey: sourceKey() })?.getObserversCount()).toBe(0);
  });

  it("ignores an abandoned status read after a new source is confirmed", async () => {
    const { client, wrapper } = setup();
    let finishRead: (value: unknown) => void = () => {};
    describeSource.mockImplementation(
      () =>
        new Promise((resolve) => {
          finishRead = resolve;
        }),
    );
    const configured = { ...success, generation: "2" };
    configureSource.mockResolvedValue({ data: { source: configured } });
    const { result } = renderHook(
      () => ({
        source: useFactoryConfigurationSource("org", "workspace"),
        configure: useConfigureFactoryConfigurationSource("org", "workspace"),
      }),
      { wrapper },
    );
    await waitFor(() => expect(describeSource).toHaveBeenCalled());
    await act(async () => {
      await result.current.configure.mutateAsync({ repositoryId: 42, branch: "main", manifestPath: "team.yml" });
      finishRead({ data: { source: { enabled: false, status: "disabled", generation: "1" } } });
    });
    expect(client.getQueryData(sourceKey())).toMatchObject(configured);
    expect(client.getQueryData(detailKey())).toMatchObject({ configurationSource: { enabled: true, generation: "2" } });
  });

  it("keeps diagnostic links on the failed source while retries retain diagnostics", async () => {
    const { wrapper } = setup();
    const failed = {
      ...success,
      status: "failed",
      source: { repository: "acme/original", branch: "main", manifestPath: "old.yaml" },
      latestAttempt: {
        id: "failed-attempt",
        outcome: "failed",
        commit: "failed-commit",
        source: { repository: "acme/original", branch: "main", manifestPath: "old.yaml" },
      },
      diagnostics: [{ line: 9, message: "Invalid YAML" }],
    };
    describeSource.mockResolvedValue({ data: { source: failed } });
    const { result } = renderHook(() => useFactoryConfigurationSource("org", "workspace"), { wrapper });
    await waitFor(() => expect(result.current.data?.status).toBe("failed"));
    for (const commit of ["", "retry-commit"]) {
      describeSource.mockResolvedValue({
        data: {
          source: {
            ...failed,
            status: "syncing",
            source: { repository: "acme/new", branch: "release", manifestPath: "new.yaml" },
            latestAttempt: { id: "retry", outcome: "syncing", commit },
          },
        },
      });
      await act(async () => {
        await result.current.refetch();
      });
      const view = render(<GitHubSyncStatus source={result.current.data} />);
      expect(
        within(screen.getByRole("list", { name: "Sync diagnostics" }))
          .getByRole("link")
          .getAttribute("href"),
      ).toBe("https://github.com/acme/original/blob/failed-commit/old.yaml#L9");
      view.unmount();
    }
  });

  it("polls while mounted and retains failure through retry until a successful check", async () => {
    focusManager.setFocused(true);
    const { wrapper } = setup();
    const failed = { ...success, status: "failed", diagnostics: [{ path: "team.yaml", message: "Invalid YAML" }] };
    describeSource.mockResolvedValueOnce({ data: { source: failed } });
    const { result, unmount } = renderHook(() => useFactoryConfigurationSource("org", "workspace"), { wrapper });
    await waitFor(() => expect(result.current.data?.status).toBe("failed"));
    describeSource.mockResolvedValue({ data: { source: { ...success, status: "syncing" } } });
    await waitFor(() => expect(result.current.data?.status).toBe("syncing"), { timeout: 7_000 });
    expect(result.current.data?.unresolvedFailure).toMatchObject(failed);
    describeSource.mockResolvedValue({
      data: { source: { ...success, successfulAt: new Date(Date.now() + 1_000).toISOString() } },
    });
    await waitFor(() => expect(result.current.data?.status).toBe("successful"), { timeout: 7_000 });
    expect(result.current.data?.unresolvedFailure).toBeUndefined();
    const calls = describeSource.mock.calls.length;
    unmount();
    await new Promise((resolve) => setTimeout(resolve, 5_500));
    expect(describeSource).toHaveBeenCalledTimes(calls);
  }, 25_000);
});
