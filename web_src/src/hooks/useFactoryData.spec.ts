import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { createElement, type ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";

import { clearBacklogAnalysisPending, pendingBacklogAnalysisIds } from "@/pages/factories/lib/backlogAnalysis";

const {
  factoriesCreateFactoryAutomation,
  factoriesDeleteFactoryAutomation,
  factoriesCreateWorkOrder,
  factoriesDescribeWorkOrder,
  factoriesListWorkOrders,
  factoriesSelectFactoryVcsProviderRepository,
  factoriesUpdateFactoryLine,
  organizationsListIntegrations,
} = vi.hoisted(() => ({
  factoriesCreateFactoryAutomation: vi.fn(),
  factoriesDeleteFactoryAutomation: vi.fn(),
  factoriesCreateWorkOrder: vi.fn(),
  factoriesDescribeWorkOrder: vi.fn(),
  factoriesListWorkOrders: vi.fn(),
  factoriesSelectFactoryVcsProviderRepository: vi.fn(),
  factoriesUpdateFactoryLine: vi.fn(),
  organizationsListIntegrations: vi.fn(),
}));

vi.mock("@/api-client", () => ({
  factoriesCreateFactoryAutomation,
  factoriesDeleteFactoryAutomation,
  factoriesCreateWorkOrder,
  factoriesDescribeWorkOrder,
  factoriesListWorkOrders,
  factoriesSelectFactoryVcsProviderRepository,
  factoriesUpdateFactoryLine,
  organizationsListIntegrations,
}));

import {
  factoryQueryKeys,
  mergeFactoryBoardWorkOrders,
  useFactoryBoardWorkOrders,
  useCreateFactoryAutomation,
  useDeleteFactoryAutomation,
  useCreateWorkOrder,
  useSelectFactoryVcsProviderRepository,
  useUpdateFactoryLine,
  useWorkOrder,
} from "./useFactoryData";
import { useConnectedIntegrations } from "./useIntegrations";
import { organizationBillingQueryKey } from "./useOrganizationBilling";
import { queryRetry } from "@/lib/queryRetry";

function createWrapper(queryClient: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return createElement(QueryClientProvider, { client: queryClient }, children);
  };
}

describe("useFactoryBoardWorkOrders", () => {
  beforeEach(() => {
    factoriesListWorkOrders.mockReset().mockResolvedValue({ data: { orders: [], hasNextPage: false } });
  });

  it("requests the selected labels on every page and limits the line and close result to Done", async () => {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderHook(
      () =>
        useFactoryBoardWorkOrders("org-1", "factory-1", {
          userId: "user-1",
          labelIds: ["security", "dependency"],
          done: { lineId: "line-1", results: ["RESULT_FAILED"] },
        }),
      { wrapper: createWrapper(queryClient) },
    );

    await waitFor(() => expect(factoriesListWorkOrders).toHaveBeenCalledTimes(3));
    const queries = factoriesListWorkOrders.mock.calls.map(
      (call) => call[0].query as { states?: string[]; lineId?: string; results?: string[]; labelIds?: string[] },
    );
    for (const query of queries) expect(query.labelIds).toEqual(["dependency", "security"]);
    const closed = queries.find((query) => query.states?.[0] === "STATE_CLOSED");
    const draft = queries.find((query) => query.states?.[0] === "STATE_DRAFT");
    const open = queries.find((query) => query.states?.[0] === "STATE_OPEN");

    expect(closed).toEqual(
      expect.objectContaining({
        states: ["STATE_CLOSED"],
        results: ["RESULT_FAILED"],
        lineId: "line-1",
        userId: "user-1",
      }),
    );
    expect(draft).toEqual(expect.objectContaining({ states: ["STATE_DRAFT"], userId: "user-1" }));
    expect(draft?.lineId).toBeUndefined();
    expect(draft?.results).toBeUndefined();
    expect(open?.lineId).toBeUndefined();
    expect(open?.results).toBeUndefined();
  });

  it("does not request Done while the line is unknown", async () => {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderHook(() => useFactoryBoardWorkOrders("org-1", "factory-1", { done: { enabled: false } }), {
      wrapper: createWrapper(queryClient),
    });

    await waitFor(() => expect(factoriesListWorkOrders).toHaveBeenCalledTimes(2));
    const queries = factoriesListWorkOrders.mock.calls.map((call) => call[0].query as { states?: string[] });
    expect(queries.some((query) => query.states?.[0] === "STATE_CLOSED")).toBe(false);
    expect(queries.some((query) => query.states?.[0] === "STATE_DRAFT")).toBe(true);
    expect(queries.some((query) => query.states?.[0] === "STATE_OPEN")).toBe(true);
  });
});

describe("useUpdateFactoryLine", () => {
  it("refreshes automation, feedback, and line data after a saved deletion without moves", async () => {
    const queryClient = new QueryClient();
    const keys = [
      ["integrations", "connected", "org-1", "workspace", "factory-1"],
      factoryQueryKeys.apps("org-1", "factory-1"),
      ["factories", "org-1", "factory-1", "custom-automations"],
      ["factories", "org-1", "factory-1", "pr-feedback-handlers"],
      factoryQueryKeys.detail("org-1", "factory-1"),
    ];
    for (const key of keys) queryClient.setQueryData(key, { stale: true });
    factoriesUpdateFactoryLine.mockResolvedValue({ data: { line: { id: "line-1", stages: [] } } });
    const { result } = renderHook(() => useUpdateFactoryLine("org-1", "factory-1"), {
      wrapper: createWrapper(queryClient),
    });
    await act(async () => {
      await result.current.mutateAsync({ lineId: "line-1", stageConfiguration: { stages: [] } });
    });
    for (const key of keys) expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true);
  });
});

describe("useSelectFactoryVcsProviderRepository", () => {
  it("refreshes connections created by repository selection before the save completes", async () => {
    const integration = {
      metadata: { id: "bitbucket-1", name: "acme-bitbucket", integrationName: "bitbucket" },
      status: { state: "ready" },
    };
    organizationsListIntegrations.mockResolvedValueOnce({ data: { integrations: [] } });
    organizationsListIntegrations.mockResolvedValue({ data: { integrations: [integration] } });
    factoriesSelectFactoryVcsProviderRepository.mockResolvedValue({
      data: { factory: { id: "factory-1", onboarding: { vcsIntegrationId: "bitbucket-1" } } },
    });
    const queryClient = new QueryClient();
    const { result } = renderHook(
      () => ({
        connections: useConnectedIntegrations("org-1"),
        selectRepository: useSelectFactoryVcsProviderRepository("org-1", "factory-1", "bitbucket"),
      }),
      { wrapper: createWrapper(queryClient) },
    );

    await waitFor(() => expect(result.current.connections.isSuccess).toBe(true));
    expect(result.current.connections.data).toEqual([]);

    await act(async () => {
      await result.current.selectRepository.mutateAsync({ repository: "acme/api" });
      expect(queryClient.getQueryData(["integrations", "connected", "org-1"])).toEqual([integration]);
    });
  });
});

describe("mergeFactoryBoardWorkOrders", () => {
  it("keeps one row when backlog, open, and done share an id", () => {
    const shared = { id: "wo-1", title: "first" };
    expect(
      mergeFactoryBoardWorkOrders([shared], [{ id: "wo-1", title: "open copy" }], [{ id: "wo-1", title: "done copy" }]),
    ).toEqual([shared]);
  });
});

describe("useCreateWorkOrder", () => {
  const createdOrderIds = ["wo-created-1", "wo-planning-on", "wo-planning-off"];

  beforeEach(() => {
    vi.clearAllMocks();
  });

  afterEach(() => {
    for (const orderId of createdOrderIds) {
      clearBacklogAnalysisPending(orderId);
    }
  });

  function seedFactory(queryClient: QueryClient, enabled: boolean) {
    queryClient.setQueryData(factoryQueryKeys.detail("org-1", "factory-1"), {
      id: "factory-1",
      planning: { enabled },
    });
  }

  function seedRunPermission(queryClient: QueryClient, hostedExecutionAllowed: boolean) {
    queryClient.setQueryData(organizationBillingQueryKey("org-1"), { hostedExecutionAllowed });
  }

  async function createOrder(queryClient: QueryClient, orderId: string, model?: string) {
    factoriesCreateWorkOrder.mockResolvedValue({ data: { order: { id: orderId } } });
    const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries");
    const { result } = renderHook(() => useCreateWorkOrder("org-1", "factory-1"), {
      wrapper: createWrapper(queryClient),
    });

    await act(async () => {
      await result.current.mutateAsync({ title: "New task", description: "", model });
    });

    return invalidateSpy;
  }

  function expectListAndRunInvalidation(invalidateSpy: ReturnType<typeof vi.spyOn>) {
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: factoryQueryKeys.workOrders("org-1", "factory-1"),
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: factoryQueryKeys.workOrdersPagePrefix("org-1", "factory-1"),
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: ["backlog-analysis-runs", "org-1"],
    });
  }

  it("marks the new order pending analysis when Planning is on", async () => {
    const queryClient = new QueryClient();
    seedFactory(queryClient, true);
    seedRunPermission(queryClient, true);

    const invalidateSpy = await createOrder(queryClient, "wo-planning-on");

    await waitFor(() => expect(pendingBacklogAnalysisIds().has("wo-planning-on")).toBe(true));
    expectListAndRunInvalidation(invalidateSpy);
  });

  it.each([undefined, "claude-opus-4-6"])("sends the optional model through the create API (%s)", async (model) => {
    await createOrder(new QueryClient(), "wo-created-1", model);
    const request = factoriesCreateWorkOrder.mock.calls.at(-1)?.[0];
    expect(request.body).toEqual({
      title: "New task",
      description: "",
      assigneeIds: undefined,
      ...(model ? { model } : {}),
    });
    if (!model) {
      expect(request.body).not.toHaveProperty("model");
    }
  });

  it("marks the new order pending analysis when the factory cache is missing", async () => {
    const queryClient = new QueryClient();
    seedRunPermission(queryClient, true);

    const invalidateSpy = await createOrder(queryClient, "wo-created-1");

    await waitFor(() => expect(pendingBacklogAnalysisIds().has("wo-created-1")).toBe(true));
    expectListAndRunInvalidation(invalidateSpy);
  });

  it("does not mark analysis pending when Planning is off", async () => {
    const queryClient = new QueryClient();
    seedFactory(queryClient, false);
    seedRunPermission(queryClient, true);

    const invalidateSpy = await createOrder(queryClient, "wo-planning-off");

    expect(pendingBacklogAnalysisIds().has("wo-planning-off")).toBe(false);
    expectListAndRunInvalidation(invalidateSpy);
  });

  it.each([
    { name: "the organization has no plan", billing: { planCategory: "none", hostedExecutionAllowed: false } },
    { name: "billing has not loaded", billing: undefined },
  ])("does not mark analysis pending when $name", async ({ billing }) => {
    const queryClient = new QueryClient();
    seedFactory(queryClient, true);
    if (billing) {
      queryClient.setQueryData(organizationBillingQueryKey("org-1"), billing);
    }

    const invalidateSpy = await createOrder(queryClient, "wo-created-1");

    expect(pendingBacklogAnalysisIds().has("wo-created-1")).toBe(false);
    expectListAndRunInvalidation(invalidateSpy);
  });
});

for (const change of ["create", "delete"] as const) {
  it(`refreshes workspace warnings after automation ${change}`, async () => {
    const queryClient = new QueryClient();
    const key = ["integrations", "connected", "org-1", "workspace", "factory-1"];
    queryClient.setQueryData(key, [{ metadata: { id: "jira-1" } }]);
    factoriesCreateFactoryAutomation.mockResolvedValue({ data: { automation: { id: "app-1" } } });
    factoriesDeleteFactoryAutomation.mockResolvedValue({});
    const { result } = renderHook(
      () => ({
        create: useCreateFactoryAutomation("org-1", "factory-1"),
        delete: useDeleteFactoryAutomation("org-1", "factory-1"),
      }),
      { wrapper: createWrapper(queryClient) },
    );
    await act(async () => {
      if (change === "create") await result.current.create.mutateAsync({ templateId: "template-1" });
      if (change === "delete") await result.current.delete.mutateAsync("app-1");
    });
    expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true);
  });
}

describe("useWorkOrder", () => {
  it("fails a missing task without retrying the describe request", async () => {
    factoriesDescribeWorkOrder.mockResolvedValue({ data: {} });
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: queryRetry } } });
    const { result } = renderHook(() => useWorkOrder("org-1", "factory-1", "order-404"), {
      wrapper: createWrapper(queryClient),
    });

    await waitFor(() => expect(result.current.isError).toBe(true));

    expect(factoriesDescribeWorkOrder).toHaveBeenCalledTimes(1);
    expect(result.current.error).toEqual(expect.objectContaining({ status: 404 }));
  });
});
