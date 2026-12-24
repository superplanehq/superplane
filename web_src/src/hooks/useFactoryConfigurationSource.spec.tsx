import { focusManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { createElement, type ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";

const { describeSource, configureSource, disableSource, listIntakes, listPRFeedbackHandlers, useWebSocketMock } =
  vi.hoisted(() => ({
    describeSource: vi.fn(),
    configureSource: vi.fn(),
    disableSource: vi.fn(),
    listIntakes: vi.fn(),
    listPRFeedbackHandlers: vi.fn(),
    useWebSocketMock: vi.fn(),
  }));
vi.mock("@/api-client", () => ({
  factoriesDescribeFactoryConfigurationSource: describeSource,
  factoriesConfigureFactoryConfigurationSource: configureSource,
  factoriesDisableFactoryConfigurationSource: disableSource,
  factoriesListFactoryIntakes: listIntakes,
  factoriesListFactoryPrFeedbackHandlers: listPRFeedbackHandlers,
}));

vi.mock("@/lib/reactUseWebsocket", () => ({ useWebSocket: useWebSocketMock }));

import { useFactoryWebsocket } from "./useFactoryWebsocket";
import { useWorkspaceWebsocket } from "./useWorkspaceWebsocket";
import { GitHubSyncStatus } from "@/pages/factories/pages/settings/GitHubSyncStatus";
import { render, screen, within } from "@testing-library/react";
import { factoryQueryKeys } from "./useFactoryData";
import { useFactoryIntakes } from "./useFactoryIntakeData";
import { useFactoryPRFeedbackHandlers } from "./useFactoryPRFeedbackData";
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
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, retryDelay: 0 }, mutations: { retry: false } },
  });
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
  vi.useRealTimers();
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
    listIntakes.mockResolvedValue({ data: { intakes: [{ id: "intake", paused: false }] } });
    listPRFeedbackHandlers.mockResolvedValue({
      data: { handlers: [{ id: "handler", settings: { checks: { maximumAttempts: 3 } } }] },
    });
    const { result: settings } = renderHook(
      () => ({
        intake: useFactoryIntakes("org", "workspace").data?.[0],
        handler: useFactoryPRFeedbackHandlers("org", "workspace").data?.[0],
      }),
      { wrapper },
    );
    await waitFor(() => {
      expect(settings.current.intake?.paused).toBe(false);
      expect(settings.current.handler?.settings?.checks?.maximumAttempts).toBe(3);
    });
    listIntakes.mockResolvedValue({ data: { intakes: [{ id: "intake", paused: true }] } });
    listPRFeedbackHandlers.mockResolvedValue({
      data: { handlers: [{ id: "handler", settings: { checks: { maximumAttempts: 5 } } }] },
    });
    describeSource.mockResolvedValue({ data: { source: success } });
    const { result } = renderHook(() => useFactoryConfigurationSource("org", "workspace"), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    await waitFor(() => {
      expect(settings.current.intake?.paused).toBe(true);
      expect(settings.current.handler?.settings?.checks?.maximumAttempts).toBe(5);
    });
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

  it.each(["workspace", "settings"] as const)(
    "loads configuration on %s and updates it only when relevant events arrive",
    async (layout) => {
      focusManager.setFocused(true);
      vi.useFakeTimers();
      const { client, wrapper } = setup();
      const orders = factoryQueryKeys.workOrders("org", "workspace");
      const stageRuns = ["factory-stage-runs", "org", "workspace"];
      client.setQueryData(orders, []);
      client.setQueryData(stageRuns, []);
      describeSource.mockResolvedValue({ data: { source: success } });
      const useSocket = layout === "settings" ? useWorkspaceWebsocket : useFactoryWebsocket;
      const { result } = renderHook(
        () => {
          useSocket("org", "workspace");
          return useFactoryConfigurationSource("org", "workspace");
        },
        { wrapper },
      );
      await act(async () => {});
      expect(client.getQueryData(sourceKey())).toMatchObject(success);
      const [socketUrl, options] = useWebSocketMock.mock.calls.at(-1)!;
      expect(new URL(socketUrl).searchParams.get("stream")).toBe(layout === "settings" ? "configuration" : null);
      await act(async () => options.onOpen(new Event("open")));
      expect(client.isFetching({ queryKey: sourceKey() })).toBe(0);

      const initialRequests = describeSource.mock.calls.length;
      expect(initialRequests).toBe(2);
      await act(async () => vi.advanceTimersByTimeAsync(60_000));
      expect(describeSource).toHaveBeenCalledTimes(initialRequests);
      vi.useRealTimers();

      const emit = (factoryId: string, reason = "configuration_source") =>
        act(async () =>
          options.onMessage(
            new MessageEvent("message", {
              data: JSON.stringify({ event: "work_order_updated", payload: { factoryId, reason } }),
            }),
          ),
        );

      await emit("other-workspace");
      if (layout === "settings") await emit("workspace", "runner_capacity");
      expect(describeSource).toHaveBeenCalledTimes(initialRequests);
      describeSource.mockResolvedValue({ data: { source: { ...success, status: "syncing" } } });
      await emit("workspace");
      await waitFor(() => expect(result.current.data?.status).toBe("syncing"));

      const failed = { ...success, status: "failed", diagnostics: [{ path: "team.yaml", message: "Invalid YAML" }] };
      describeSource
        .mockResolvedValueOnce({ response: { status: 503 } })
        .mockResolvedValue({ data: { source: failed } });
      await emit("workspace");
      await waitFor(() => expect(result.current.data).toMatchObject(failed));
      expect(client.getQueryState(orders)?.isInvalidated).toBe(false);
      expect(client.getQueryState(stageRuns)?.isInvalidated).toBe(false);

      describeSource.mockResolvedValue({ data: { source: { ...success, status: "syncing" } } });
      await emit("workspace");
      await waitFor(() => expect(result.current.data?.status).toBe("syncing"));
      expect(result.current.data?.unresolvedFailure).toMatchObject(failed);

      describeSource.mockResolvedValue({
        data: { source: { ...success, successfulAt: new Date(Date.now() + 1_000).toISOString() } },
      });
      await emit("workspace");
      await waitFor(() => expect(result.current.data?.status).toBe("successful"));
      expect(result.current.data?.unresolvedFailure).toBeUndefined();
      expect(client.getQueryState(orders)?.isInvalidated).toBe(false);
      expect(client.getQueryState(stageRuns)?.isInvalidated).toBe(false);

      describeSource.mockResolvedValue({
        data: { source: { enabled: false, status: "disabled", generation: "2" } },
      });
      await act(async () => options.onOpen(new Event("open")));
      await waitFor(() => expect(result.current.data?.status).toBe("disabled"));
      expect(client.getQueryState(orders)?.isInvalidated).toBe(layout === "workspace");
      expect(client.getQueryState(stageRuns)?.isInvalidated).toBe(layout === "workspace");
    },
  );
});
