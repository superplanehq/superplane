import { useSubscriptionActionGuard } from "@/pages/factories/subscriptions/subscriptionActionContext";
import {
  factoriesAddWorkOrderComment,
  factoriesCloseWorkOrder,
  factoriesCreateFactory,
  factoriesCreateFactoryLine,
  factoriesCreateWorkOrder,
  factoriesDeleteFactory,
  factoriesDescribeFactory,
  factoriesDescribeWorkOrder,
  factoriesDispatchWorkOrder,
  factoriesResumeHandOffWorkOrder,
  factoriesCreateFactoryAutomation,
  factoriesPreviewFactorySchedule,
  factoriesDeleteFactoryAutomation,
  factoriesListFactories,
  factoriesListFactoryAutomations,
  factoriesListWorkOrderArtifacts,
  factoriesListWorkOrderEvents,
  factoriesListWorkOrders,
  factoriesSendWorkOrderToBacklog,
  factoriesSelectFactoryVcsProviderRepository,
  factoriesSetFactoryVisibility,
  factoriesUpdateFactory,
  factoriesUpdateFactoryLine,
  factoriesUpdateWorkOrder,
  factoriesUpdateWorkOrderAssignees,
  factoriesUpdateWorkOrderStatus,
} from "@/api-client";
import type {
  FactoriesFactory,
  FactoriesFactoryLine,
  FactoriesWorkOrder,
  FactoriesWorkOrderArtifact,
  FactoriesWorkOrderSummary,
  FactoriesWorkOrderResult,
  FactoriesWorkOrderState,
  FactoryAutomation,
  FactoryLineStageConfiguration,
  FactoriesFactoryLineStep,
  OrganizationsDescribeOrganizationBillingResponse,
} from "@/api-client";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { markBacklogAnalysisPending } from "@/pages/factories/lib/backlogAnalysis";
import { buildOptimisticDispatchedOrder } from "@/pages/factories/lib/dispatchOptimistic";
import { factoryPlanningEnabled } from "@/pages/factories/pages/planningSettingsModel";
import {
  getWorkOrderEventsNextPageParam,
  WORK_ORDER_EVENTS_PAGE_LIMIT,
} from "@/pages/factories/lib/workOrderEventsPagination";
import {
  BOARD_BACKLOG_PAGE_SIZE,
  BOARD_BACKLOG_STATES,
  BOARD_DONE_PAGE_SIZE,
  BOARD_DONE_RESULTS,
  BOARD_DONE_STATES,
  BOARD_OPEN_PAGE_SIZE,
  BOARD_OPEN_STATES,
  describedOrderBelongsOnPage,
  factoryWorkOrdersPageKey,
  factoryWorkOrdersPagePrefix,
  flattenWorkOrdersPages,
  getWorkOrdersNextPageParam,
  needsBoardStart,
  normalizeWorkOrdersPageQuery,
  uniqueWorkOrdersById,
  WORK_ORDER_LIST_PAGE_SIZE,
  workOrdersPageFromResponse,
  type WorkOrdersPage,
  type WorkOrdersPageCursor,
  type WorkOrdersPageQuery,
} from "@/pages/factories/lib/workOrderListPagination";
import {
  applyWorkOrderToListCaches,
  cachedWorkOrderFromLists,
  historicalWorkOrdersKey,
  pageKeysWithUnknownWorkOrderMembership,
  reconcileWorkOrderPageFetch,
  updateWorkOrderListsAfterArchive,
} from "./workOrderListCache";
import {
  observeOptimisticBoardMoves,
  overlayBoardMoves,
  recordOptimisticBoardMove,
  useBoardOptimisticMoves,
} from "./workOrderBoardOptimistic";
import { boardCountBasis, nextBoardCountVersion, type BoardPages } from "./workOrderBoardRepair";
import { newerSnapshot, preserveTaskLabels } from "./workOrderListSummary";
import { integrationKeys } from "./useIntegrations";
import { organizationBillingQueryKey } from "./useOrganizationBilling";
import {
  hashKey,
  keepPreviousData,
  replaceEqualDeep,
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
  type UseInfiniteQueryResult,
  type InfiniteData,
  type QueryFunctionContext,
} from "@tanstack/react-query";
import { useEffect, useState } from "react";

export const factoryQueryKeys = {
  taskLabels: (organizationId: string, factoryId: string) =>
    ["factories", organizationId, factoryId, "task-labels"] as const,
  list: (organizationId: string) => ["factories", organizationId] as const,
  detail: (organizationId: string, factoryId: string) => ["factories", organizationId, factoryId] as const,
  metrics: (organizationId: string, factoryId: string) =>
    [...factoryQueryKeys.detail(organizationId, factoryId), "metrics"] as const,
  workOrders: (organizationId: string, factoryId: string) =>
    ["factories", organizationId, factoryId, "work-orders"] as const,
  historicalWorkOrders: historicalWorkOrdersKey,
  workOrdersPagePrefix: factoryWorkOrdersPagePrefix,
  workOrdersPage: factoryWorkOrdersPageKey,
  workOrderDetail: (organizationId: string, factoryId: string, orderId: string) =>
    ["factories", organizationId, factoryId, "work-orders", orderId] as const,
  workOrderEvents: (organizationId: string, factoryId: string, orderId: string) =>
    ["factories", organizationId, factoryId, "work-orders", orderId, "events"] as const,
  workOrderArtifacts: (organizationId: string, factoryId: string, orderId: string) =>
    ["factories", organizationId, factoryId, "work-orders", orderId, "artifacts"] as const,
  planningSessions: (organizationId: string, factoryId: string) =>
    ["planning-session-by-work-order", organizationId, factoryId] as const,
  planningSession: (organizationId: string, factoryId: string, workOrderId: string) =>
    [...factoryQueryKeys.planningSessions(organizationId, factoryId), workOrderId] as const,
  pullRequestMergeability: (organizationId: string, factoryId: string, pullRequestId: string) =>
    ["factories", organizationId, factoryId, "pull-requests", pullRequestId, "mergeability"] as const,
  apps: (organizationId: string, factoryId: string) => ["factories", organizationId, factoryId, "apps"] as const,
  configurationSource: (organizationId: string, factoryId: string) =>
    ["factory-configuration-source", organizationId, factoryId] as const,
};

function factoryListKey(organizationId: string) {
  return factoryQueryKeys.list(organizationId);
}

function factoryDetailKey(organizationId: string, factoryId: string) {
  return factoryQueryKeys.detail(organizationId, factoryId);
}

function workOrdersKey(organizationId: string, factoryId: string) {
  return factoryQueryKeys.workOrders(organizationId, factoryId);
}

function workOrderDetailKey(organizationId: string, factoryId: string, orderId: string) {
  return factoryQueryKeys.workOrderDetail(organizationId, factoryId, orderId);
}

function workOrderEventsKey(organizationId: string, factoryId: string, orderId: string) {
  return factoryQueryKeys.workOrderEvents(organizationId, factoryId, orderId);
}

function workOrderArtifactsKey(organizationId: string, factoryId: string, orderId: string) {
  return factoryQueryKeys.workOrderArtifacts(organizationId, factoryId, orderId);
}

export function factoryAppsKey(organizationId: string, factoryId: string) {
  return factoryQueryKeys.apps(organizationId, factoryId);
}

export function workOrderUpdateMutationKey(organizationId: string, factoryId: string) {
  return ["factories", organizationId, factoryId, "workOrderUpdate"] as const;
}

export function useFactories(organizationId: string, enabled = true) {
  return useQuery({
    queryKey: factoryListKey(organizationId),
    queryFn: async (): Promise<FactoriesFactory[]> => {
      const response = await factoriesListFactories(withOrganizationHeader({ organizationId }));
      return response.data?.factories ?? [];
    },
    enabled: Boolean(organizationId) && enabled,
  });
}

export function useFactory(organizationId: string, factoryId: string) {
  return useQuery({
    queryKey: factoryDetailKey(organizationId, factoryId),
    queryFn: async (): Promise<FactoriesFactory> => {
      const response = await factoriesDescribeFactory(
        withOrganizationHeader({
          organizationId,
          path: { id: factoryId },
        }),
      );
      if (!response.data?.factory) {
        throw new Error("Factory not found");
      }
      return response.data.factory;
    },
    enabled: Boolean(organizationId && factoryId),
  });
}

export function useFactoryWorkOrders(
  organizationId: string,
  factoryId: string,
  options?: { includeArchived?: boolean },
) {
  const includeArchived = options?.includeArchived === true;
  const queryClient = useQueryClient();
  const moves = useBoardOptimisticMoves(organizationId, factoryId);
  const query = useQuery({
    queryKey: includeArchived
      ? factoryQueryKeys.historicalWorkOrders(organizationId, factoryId)
      : workOrdersKey(organizationId, factoryId),
    queryFn: async ({ queryKey }): Promise<FactoriesWorkOrderSummary[]> => {
      const orders: FactoriesWorkOrderSummary[] = [];
      let beforeId: string | undefined;
      for (;;) {
        const response = await factoriesListWorkOrders(
          withOrganizationHeader({
            organizationId,
            path: { factoryId },
            query: {
              limit: WORK_ORDER_LIST_PAGE_SIZE,
              ...(includeArchived ? { includeArchived: true } : {}),
              ...(beforeId ? { beforeId } : {}),
            },
          }),
        );
        const page = response.data?.orders ?? [];
        orders.push(...page);
        beforeId = response.data?.hasNextPage ? page.at(-1)?.id : undefined;
        if (!beforeId) break;
      }
      const existing = queryClient.getQueryData<FactoriesWorkOrderSummary[]>(queryKey);
      const cached = new Map(existing?.map((order) => [order.id, order]));
      const latest = orders.map((order) => preserveTaskLabels(order, cached.get(order.id)));
      if (!includeArchived) observeOptimisticBoardMoves(queryClient, organizationId, factoryId, latest);
      return latest;
    },
    enabled: Boolean(organizationId && factoryId),
    // Live via websocket; remount must refetch instead of serving 5m global stale cache.
    staleTime: 0,
  });
  if (includeArchived || !query.data || !moves?.length) return query;
  return { ...query, data: overlayBoardMoves(query.data, moves).orders };
}

export type FactoryWorkOrdersPageOptions = Partial<WorkOrdersPageQuery> & {
  requireUser?: boolean;
  enabled?: boolean;
};

export type FactoryBoardDoneQuery = {
  lineId?: string;
  results?: readonly FactoriesWorkOrderResult[];
  enabled?: boolean;
};

export type FactoryBoardWorkOrdersOptions = FactoryWorkOrdersPageOptions & {
  done?: FactoryBoardDoneQuery;
};

function workOrdersPageQueryFromOptions(options?: FactoryWorkOrdersPageOptions): WorkOrdersPageQuery {
  return normalizeWorkOrdersPageQuery({
    userId: options?.userId,
    unassigned: options?.unassigned,
    results: options?.results,
    lineId: options?.lineId,
    labelIds: options?.labelIds,
  });
}

export function useFactoryWorkOrdersPage(
  organizationId: string,
  factoryId: string,
  states: readonly FactoriesWorkOrderState[],
  pageSize: number,
  options?: FactoryWorkOrdersPageOptions,
) {
  const pageQuery = workOrdersPageQueryFromOptions(options);
  const queryClient = useQueryClient();
  const moves = useBoardOptimisticMoves(organizationId, factoryId);
  const fetchPage = async (pageParam: WorkOrdersPageCursor | undefined, signal: AbortSignal, limit = pageSize) => {
    const countVersion = nextBoardCountVersion();
    const response = await factoriesListWorkOrders(
      withOrganizationHeader({
        organizationId,
        path: { factoryId },
        signal,
        query: {
          states: [...states],
          limit,
          ...(pageQuery.userId ? { userId: pageQuery.userId } : {}),
          ...(pageQuery.unassigned ? { unassigned: true } : {}),
          ...(pageQuery.results.length > 0 ? { results: [...pageQuery.results] } : {}),
          ...(pageQuery.lineId ? { lineId: pageQuery.lineId } : {}),
          ...(pageQuery.labelIds ? { labelIds: [...pageQuery.labelIds] } : {}),
          ...(pageParam ? { beforeId: pageParam.beforeId } : {}),
        },
      }),
    );
    return {
      ...workOrdersPageFromResponse(response.data),
      countVersion,
      countFinishedVersion: nextBoardCountVersion(),
    };
  };
  type PageKey = ReturnType<typeof factoryWorkOrdersPageKey>;
  type PageContext = QueryFunctionContext<PageKey, WorkOrdersPageCursor | undefined>;
  const queryKey = factoryQueryKeys.workOrdersPage(organizationId, factoryId, states, pageQuery);
  const query = useInfiniteQuery<WorkOrdersPage, Error, BoardPages, PageKey, WorkOrdersPageCursor | undefined>({
    queryKey,
    queryFn: ({ pageParam, signal }) => fetchPage(pageParam, signal),
    persister: (fetch, context, query) =>
      reconcileWorkOrderPageFetch(
        () => fetch(context as PageContext),
        query,
        context,
        fetchPage,
        (rows) => observeOptimisticBoardMoves(queryClient, organizationId, factoryId, rows),
      ),
    networkMode: "online", // This persister reconciles responses; it does not provide offline data.
    getNextPageParam: getWorkOrdersNextPageParam,
    initialPageParam: undefined as WorkOrdersPageCursor | undefined,
    enabled:
      options?.enabled !== false &&
      Boolean(organizationId && factoryId) &&
      (!options?.requireUser || Boolean(pageQuery.userId)),
    staleTime: 0,
    placeholderData: keepPreviousData,
  });

  const visible = overlayBoardMoves(
    flattenWorkOrdersPages(query.data?.pages),
    query.isPlaceholderData ? undefined : moves,
    (order) => describedOrderBelongsOnPage(order, states, pageQuery),
    boardCountBasis(query.data, hashKey(queryKey)),
  );
  return {
    ...visible,
    isLoading: query.isLoading,
    isFetching: query.isFetching,
    isPlaceholderData: query.isPlaceholderData,
    ...workOrderBoardPaging(query),
  };
}

function workOrderBoardPaging(query: UseInfiniteQueryResult<InfiniteData<WorkOrdersPage>>) {
  const canRetryFromStart = Boolean(!query.isPlaceholderData && query.data && needsBoardStart(query.data));
  return {
    hasNextPage: query.hasNextPage,
    canRetryFromStart,
    fetchNextPage: () =>
      canRetryFromStart ? query.refetch({ cancelRefetch: false }) : query.fetchNextPage({ cancelRefetch: false }),
    isFetchingNextPage: canRetryFromStart ? query.isFetching : query.isFetchingNextPage,
    isFetchNextPageError: canRetryFromStart ? query.isRefetchError : query.isFetchNextPageError,
  };
}

export type FactoryBoardColumnPage = {
  hasNextPage: boolean;
  canRetryFromStart?: boolean;
  isFetching: boolean;
  isFetchingNextPage: boolean;
  isFetchNextPageError: boolean;
  fetchNextPage: () => void;
  totalCount?: number | null;
};

export type FactoryBoardWorkOrders = {
  workOrders: FactoriesWorkOrderSummary[];
  isLoading: boolean;
  isPlaceholderData: boolean;
  backlog: FactoryBoardColumnPage;
  open: FactoryBoardColumnPage;
  done: FactoryBoardColumnPage;
};

function boardColumnPage(page: ReturnType<typeof useFactoryWorkOrdersPage>): FactoryBoardColumnPage {
  return {
    hasNextPage: page.hasNextPage,
    canRetryFromStart: page.canRetryFromStart,
    isFetching: page.isFetching,
    isFetchingNextPage: page.isFetchingNextPage,
    isFetchNextPageError: page.isFetchNextPageError,
    fetchNextPage: () => {
      void page.fetchNextPage();
    },
    totalCount: page.totalCount,
  };
}

export function mergeFactoryBoardWorkOrders(
  backlog: FactoriesWorkOrderSummary[],
  open: FactoriesWorkOrderSummary[],
  done: FactoriesWorkOrderSummary[],
): FactoriesWorkOrderSummary[] {
  return uniqueWorkOrdersById([...backlog, ...open, ...done]);
}

function sharedBoardPageOptions(options?: FactoryBoardWorkOrdersOptions): FactoryWorkOrdersPageOptions | undefined {
  if (!options) {
    return undefined;
  }
  return {
    userId: options.userId,
    unassigned: options.unassigned,
    labelIds: options.labelIds,
    requireUser: options.requireUser,
  };
}

export function useFactoryBoardWorkOrders(
  organizationId: string,
  factoryId: string,
  options?: FactoryBoardWorkOrdersOptions,
): FactoryBoardWorkOrders {
  const shared = sharedBoardPageOptions(options);
  const backlog = useFactoryWorkOrdersPage(
    organizationId,
    factoryId,
    BOARD_BACKLOG_STATES,
    BOARD_BACKLOG_PAGE_SIZE,
    shared,
  );
  const open = useFactoryWorkOrdersPage(organizationId, factoryId, BOARD_OPEN_STATES, BOARD_OPEN_PAGE_SIZE, shared);
  const doneResults = options?.done?.results;
  const closed = useFactoryWorkOrdersPage(organizationId, factoryId, BOARD_DONE_STATES, BOARD_DONE_PAGE_SIZE, {
    ...shared,
    lineId: options?.done?.lineId,
    results: doneResults && doneResults.length > 0 ? doneResults : BOARD_DONE_RESULTS,
    enabled: options?.done?.enabled,
  });

  return {
    workOrders: mergeFactoryBoardWorkOrders(backlog.orders, open.orders, closed.orders),
    isLoading: backlog.isLoading || open.isLoading || closed.isLoading,
    isPlaceholderData: backlog.isPlaceholderData || open.isPlaceholderData || closed.isPlaceholderData,
    backlog: boardColumnPage(backlog),
    open: boardColumnPage(open),
    done: boardColumnPage(closed),
  };
}

function invalidateWorkOrderLists(
  queryClient: ReturnType<typeof useQueryClient>,
  organizationId: string,
  factoryId: string,
) {
  void queryClient.invalidateQueries({ queryKey: workOrdersKey(organizationId, factoryId) });
  void queryClient.invalidateQueries({ queryKey: factoryWorkOrdersPagePrefix(organizationId, factoryId) });
}

export function invalidateAfterTaskLabelDeletion(
  queryClient: ReturnType<typeof useQueryClient>,
  organizationId: string,
  factoryId: string,
) {
  void queryClient.invalidateQueries({ queryKey: factoryQueryKeys.taskLabels(organizationId, factoryId) });
  // Deletion removes the label from every task, including archived tasks and open details.
  invalidateWorkOrderLists(queryClient, organizationId, factoryId);
}

const workOrderDetailReads = new WeakMap<object, Promise<unknown>>();
const supersededWorkOrderDetailReads = new WeakSet<Promise<unknown>>();

export function useWorkOrder(organizationId: string, factoryId: string, orderId: string) {
  const client = useQueryClient();
  return useQuery({
    queryKey: workOrderDetailKey(organizationId, factoryId, orderId),
    queryFn: async ({ signal, queryKey }): Promise<FactoriesWorkOrder | null> => {
      const read = client.getQueryCache().find({ queryKey })?.promise;
      const response = await factoriesDescribeWorkOrder(
        withOrganizationHeader({
          organizationId,
          path: { factoryId, orderId },
          signal,
        }),
      );
      if (!response.data?.order) {
        throw new Error("Task not found");
      }
      const order = preserveTaskLabels(
        { ...response.data.order },
        client.getQueryData<FactoriesWorkOrder | null>(queryKey),
      );
      if (read) workOrderDetailReads.set(order, read);
      return order;
    },
    structuralSharing: (current, incoming) => {
      // Check at cache write time: dispatch can finish after the response arrives.
      const read = incoming && typeof incoming === "object" ? workOrderDetailReads.get(incoming) : undefined;
      if (read && supersededWorkOrderDetailReads.has(read) && current !== undefined) return current;
      return replaceEqualDeep(current, incoming);
    },
    enabled: (query) => Boolean(organizationId && factoryId && orderId) && query.state.data !== null,
    select: (order) => order ?? undefined,
    staleTime: 0,
  });
}

export function useWorkOrderEvents(organizationId: string, factoryId: string, orderId: string) {
  return useInfiniteQuery({
    queryKey: workOrderEventsKey(organizationId, factoryId, orderId),
    queryFn: async ({ pageParam }: { pageParam?: string }) => {
      const response = await factoriesListWorkOrderEvents(
        withOrganizationHeader({
          organizationId,
          path: { factoryId, orderId },
          query: {
            limit: WORK_ORDER_EVENTS_PAGE_LIMIT,
            ...(pageParam ? { before: pageParam } : {}),
          },
        }),
      );
      return response.data;
    },
    getNextPageParam: getWorkOrderEventsNextPageParam,
    initialPageParam: undefined as string | undefined,
    enabled: Boolean(organizationId && factoryId && orderId),
    staleTime: 0,
  });
}

export function useCreateFactory(organizationId: string) {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (input: { name: string; description: string; key: string }) => {
      const response = await factoriesCreateFactory(
        withOrganizationHeader({
          organizationId,
          body: {
            name: input.name,
            description: input.description,
            key: input.key,
          },
        }),
      );
      if (!response.data?.factory) {
        throw new Error("Failed to create factory");
      }
      return response.data.factory;
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: factoryListKey(organizationId) });
    },
  });
}

export function useUpdateFactory(organizationId: string, factoryId: string) {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (input: {
      name?: string;
      description?: string;
      key?: string;
      hostedSpendBudgetCents?: number | null;
      planning?: {
        enabled: boolean;
        clarity: boolean;
        confidence: boolean;
        setupCompleted?: boolean;
        autoStartLineId?: string;
      };
      publicBadgeEnabled?: boolean;
      publicBadgeShowCost?: boolean;
    }) => {
      const response = await factoriesUpdateFactory(
        withOrganizationHeader({
          organizationId,
          path: { id: factoryId },
          body: {
            name: input.name,
            description: input.description,
            key: input.key,
            hostedSpendBudgetCents:
              input.hostedSpendBudgetCents === null || input.hostedSpendBudgetCents === undefined
                ? undefined
                : String(input.hostedSpendBudgetCents),
            clearHostedSpendBudget: input.hostedSpendBudgetCents === null ? true : undefined,
            planning: input.planning,
            ...(input.publicBadgeEnabled !== undefined ? { publicBadgeEnabled: input.publicBadgeEnabled } : {}),
            ...(input.publicBadgeShowCost !== undefined ? { publicBadgeShowCost: input.publicBadgeShowCost } : {}),
          },
        }),
      );
      if (!response.data?.factory) {
        throw new Error("Failed to update factory");
      }
      return response.data.factory;
    },
    onSuccess: (factory) => {
      queryClient.setQueryData(factoryDetailKey(organizationId, factoryId), factory);
      void queryClient.invalidateQueries({ queryKey: factoryListKey(organizationId) });
      void queryClient.invalidateQueries({ queryKey: factoryDetailKey(organizationId, factoryId) });
    },
  });
}

export function useSetFactoryVisibility(organizationId: string, factoryId: string) {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (isPublic: boolean) => {
      const response = await factoriesSetFactoryVisibility(
        withOrganizationHeader({
          organizationId,
          path: { id: factoryId },
          body: { public: isPublic },
        }),
      );
      if (!response.data?.factory) {
        throw new Error("Failed to update workspace visibility");
      }
      return response.data.factory;
    },
    onSuccess: (factory) => {
      queryClient.setQueryData(factoryDetailKey(organizationId, factoryId), factory);
      void queryClient.invalidateQueries({ queryKey: factoryListKey(organizationId) });
      void queryClient.invalidateQueries({ queryKey: factoryDetailKey(organizationId, factoryId) });
    },
  });
}

export function useSelectFactoryVcsProviderRepository(organizationId: string, factoryId: string, provider: string) {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (selection: string | { repositoryId?: string; repository?: string }) => {
      const repositoryId = typeof selection === "string" ? selection : selection.repositoryId;
      const repository = typeof selection === "string" ? undefined : selection.repository;
      const response = await factoriesSelectFactoryVcsProviderRepository(
        withOrganizationHeader({
          organizationId,
          path: { id: factoryId },
          body: {
            provider,
            ...(repositoryId ? { repositoryId } : {}),
            ...(repository ? { repository } : {}),
          },
        }),
      );
      if (!response.data?.factory) throw new Error("Failed to select the repository");
      return response.data.factory;
    },
    onSuccess: async (factory) => {
      queryClient.setQueryData(factoryDetailKey(organizationId, factoryId), factory);
      void queryClient.invalidateQueries({ queryKey: factoryListKey(organizationId) });
      // Repository selection can create the connection that onboarding reads next.
      await queryClient.invalidateQueries({ queryKey: integrationKeys.connected(organizationId) });
    },
  });
}

export function useDeleteFactory(organizationId: string) {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (factoryId: string) => {
      await factoriesDeleteFactory(
        withOrganizationHeader({
          organizationId,
          path: { id: factoryId },
        }),
      );
      return factoryId;
    },
    onSuccess: (factoryId) => {
      queryClient.setQueryData<FactoriesFactory[]>(factoryListKey(organizationId), (current) =>
        (current ?? []).filter((factory) => factory.id !== factoryId),
      );
      queryClient.removeQueries({ queryKey: factoryDetailKey(organizationId, factoryId) });
      void queryClient.invalidateQueries({ queryKey: factoryListKey(organizationId) });
    },
  });
}

export function useCreateWorkOrder(organizationId: string, factoryId: string) {
  const queryClient = useQueryClient();
  const guardSubscriptionAction = useSubscriptionActionGuard(organizationId, factoryId);

  return useMutation({
    mutationFn: async (input: {
      title: string;
      description: string;
      assigneeIds?: string[];
      unassigned?: boolean;
      model?: string;
    }) => {
      return guardSubscriptionAction(async () => {
        const response = await factoriesCreateWorkOrder(
          withOrganizationHeader({
            organizationId,
            path: { factoryId },
            body: {
              title: input.title,
              description: input.description,
              assigneeIds: input.assigneeIds,
              ...(input.unassigned ? { unassigned: true } : {}),
              ...(input.model ? { model: input.model } : {}),
            },
          }),
        );
        if (!response.data?.order) {
          throw new Error("Failed to create task");
        }
        return response.data.order;
      });
    },
    onSuccess: (order) => {
      invalidateWorkOrderLists(queryClient, organizationId, factoryId);
      const factory = queryClient.getQueryData<FactoriesFactory>(factoryDetailKey(organizationId, factoryId));
      const billing = queryClient.getQueryData<OrganizationsDescribeOrganizationBillingResponse>(
        organizationBillingQueryKey(organizationId),
      );
      // Predict analysis only when the server permits runs. Otherwise wait
      // for a real run, including when billing has not loaded yet.
      if (factoryPlanningEnabled(factory) && billing?.hostedExecutionAllowed === true) {
        markBacklogAnalysisPending(order.id);
      }
      void queryClient.invalidateQueries({ queryKey: ["backlog-analysis-runs", organizationId] });
      if (order.id) {
        void queryClient.invalidateQueries({
          queryKey: workOrderEventsKey(organizationId, factoryId, order.id),
        });
      }
    },
  });
}

export function useUpdateWorkOrder(organizationId: string, factoryId: string) {
  const queryClient = useQueryClient();

  return useMutation({
    mutationKey: workOrderUpdateMutationKey(organizationId, factoryId),
    mutationFn: async (input: { orderId: string; title?: string; description?: string; refinementModel?: string }) => {
      const response = await factoriesUpdateWorkOrder(
        withOrganizationHeader({
          organizationId,
          path: { factoryId, orderId: input.orderId },
          body: {
            title: input.title,
            description: input.description,
            refinementModel: input.refinementModel,
          },
        }),
      );
      if (!response.data?.order) {
        throw new Error("Failed to update task");
      }
      return response.data.order;
    },
    onSuccess: (order, variables) => {
      invalidateWorkOrderLists(queryClient, organizationId, factoryId);
      queryClient.setQueryData<FactoriesWorkOrder>(
        workOrderDetailKey(organizationId, factoryId, variables.orderId),
        (previous) => preserveTaskLabels(order, previous),
      );
      void queryClient.invalidateQueries({
        queryKey: workOrderDetailKey(organizationId, factoryId, variables.orderId),
      });
      void queryClient.invalidateQueries({
        queryKey: workOrderEventsKey(organizationId, factoryId, variables.orderId),
      });
      void queryClient.invalidateQueries({
        queryKey: factoryQueryKeys.workOrderArtifacts(organizationId, factoryId, variables.orderId),
      });
      if (variables.refinementModel !== undefined) {
        void queryClient.invalidateQueries({ queryKey: ["backlog-analysis-runs", organizationId] });
        void queryClient.invalidateQueries({
          queryKey: factoryQueryKeys.planningSession(organizationId, factoryId, variables.orderId),
        });
      }
    },
  });
}

export function useUpdateWorkOrderAssignees(organizationId: string, factoryId: string) {
  const queryClient = useQueryClient();
  const guardSubscriptionAction = useSubscriptionActionGuard(organizationId, factoryId);

  return useMutation({
    mutationFn: async (input: { orderId: string; assigneeIds: string[] }) => {
      return guardSubscriptionAction(async () => {
        const response = await factoriesUpdateWorkOrderAssignees(
          withOrganizationHeader({
            organizationId,
            path: { factoryId, orderId: input.orderId },
            body: {
              assigneeIds: input.assigneeIds,
            },
          }),
        );
        if (!response.data?.order) {
          throw new Error("Failed to update task assignees");
        }
        return response.data.order;
      });
    },
    onSuccess: (order, variables) => {
      void queryClient.invalidateQueries({ queryKey: ["factories", organizationId, factoryId, "owner-eligibility"] });
      void queryClient.invalidateQueries({ queryKey: ["factories", organizationId, factoryId, "line-runner-models"] });
      void queryClient.invalidateQueries({
        queryKey: ["organizations", organizationId, "selectable-llm-models", factoryId],
      });
      // Assignee saves bump updated_at on the server, so a ListWorkOrders
      // refetch would resort the backlog and jump the card. Patch in place
      // instead and keep the column order the user was looking at.
      const source = applyWorkOrderToListCaches(queryClient, organizationId, factoryId, variables.orderId, order);
      const detailKey = workOrderDetailKey(organizationId, factoryId, variables.orderId);
      if (source === "incoming") queryClient.setQueryData(detailKey, order);
      if (source === "summary") void queryClient.invalidateQueries({ queryKey: detailKey, exact: true });
      void queryClient.invalidateQueries({
        queryKey: workOrderEventsKey(organizationId, factoryId, variables.orderId),
      });
    },
  });
}

function reconcileDispatchedWorkOrderDetail(
  client: ReturnType<typeof useQueryClient>,
  queryKey: ReturnType<typeof workOrderDetailKey>,
  order: FactoriesWorkOrder,
) {
  const filter = { queryKey, exact: true };
  const query = client.getQueryCache().find(filter);
  const pending = query?.state.fetchStatus !== "idle" ? query?.promise : undefined;
  const refreshQueued = pending && supersededWorkOrderDetailReads.has(pending);
  if (pending) supersededWorkOrderDetailReads.add(pending);
  client.setQueryData<FactoriesWorkOrder>(queryKey, (previous) => preserveTaskLabels(order, previous));

  const refresh = () => client.invalidateQueries(filter, { cancelRefetch: false });
  if (!pending) {
    void refresh();
    return;
  }
  if (refreshQueued) return;

  // Let the old read settle before starting a read that can see the dispatch.
  const refreshAfterPendingRead = () => {
    if (client.getQueryCache().find(filter)?.promise === pending) void refresh();
  };
  void pending.then(refreshAfterPendingRead, refreshAfterPendingRead);
}

export function useDispatchWorkOrder(organizationId: string, factoryId: string) {
  const queryClient = useQueryClient();
  const guardSubscriptionAction = useSubscriptionActionGuard(organizationId, factoryId);

  return useMutation({
    mutationFn: async (input: {
      orderId: string;
      lineName: string;
      startStepIndex?: number;
      replaceActive?: boolean;
      model?: string;
      thinkingLevel?: string;
      cursorVariant?: string;
    }) => {
      return guardSubscriptionAction(async () => {
        const current =
          queryClient.getQueryData<FactoriesWorkOrder>(workOrderDetailKey(organizationId, factoryId, input.orderId)) ??
          cachedWorkOrderFromLists(queryClient, organizationId, factoryId, input.orderId);
        if (current?.pendingHandoff) {
          const response = await factoriesResumeHandOffWorkOrder(
            withOrganizationHeader({
              organizationId,
              path: { factoryId, orderId: input.orderId },
              body: { model: input.model, thinkingLevel: input.thinkingLevel, cursorVariant: input.cursorVariant },
            }),
          );
          if (!response.data?.order) throw new Error("Could not start the pending handoff.");
          return response.data.order;
        }
        const response = await factoriesDispatchWorkOrder(
          withOrganizationHeader({
            organizationId,
            path: { factoryId, orderId: input.orderId },
            body: {
              lineName: input.lineName,
              startStepIndex: input.startStepIndex,
              replaceActive: input.replaceActive,
              model: input.model,
              thinkingLevel: input.thinkingLevel,
              cursorVariant: input.cursorVariant,
            },
          }),
        );
        if (!response.data?.order) {
          throw new Error("Failed to dispatch task");
        }
        return response.data.order;
      });
    },
    // Move the visible card immediately without changing confirmed rows or cursors.
    onMutate: (variables) => {
      const factory = queryClient.getQueryData<FactoriesFactory>(factoryDetailKey(organizationId, factoryId));
      const line = factory?.lines?.find((candidate) => candidate.name === variables.lineName);
      const current = newerSnapshot(
        cachedWorkOrderFromLists(queryClient, organizationId, factoryId, variables.orderId),
        queryClient.getQueryData<FactoriesWorkOrder>(workOrderDetailKey(organizationId, factoryId, variables.orderId)),
      );

      const optimisticMove =
        line?.id && current
          ? recordOptimisticBoardMove(queryClient, organizationId, factoryId, variables.orderId, {
              previous: current,
              order: buildOptimisticDispatchedOrder(current, line, new Date().toISOString()),
            })
          : undefined;

      return { optimisticMove };
    },
    onError: (_error, _variables, context) => {
      context?.optimisticMove?.clear();
    },
    onSuccess: (order, variables, context) => {
      context?.optimisticMove?.confirm(order);
      // Reconcile the optimistic placeholder with the real dispatch id,
      // execution id, and run refs, so the card doesn't flicker back to
      // Backlog before the invalidated queries below refetch.
      applyWorkOrderToListCaches(queryClient, organizationId, factoryId, variables.orderId, order);
      context?.optimisticMove?.clear();
      for (const id of new Set([variables.orderId, order.id, order.number])) {
        if (!id) continue;
        const queryKey = workOrderDetailKey(organizationId, factoryId, id);
        if (id === variables.orderId || queryClient.getQueryState(queryKey)) {
          reconcileDispatchedWorkOrderDetail(queryClient, queryKey, order);
        }
        void queryClient.invalidateQueries({ queryKey, predicate: (query) => query.queryKey.length > queryKey.length });
      }
      void queryClient.invalidateQueries({ queryKey: workOrdersKey(organizationId, factoryId), exact: true });
      void queryClient.invalidateQueries({
        queryKey: factoryQueryKeys.historicalWorkOrders(organizationId, factoryId),
        exact: true,
      });
      void queryClient.invalidateQueries({ queryKey: factoryWorkOrdersPagePrefix(organizationId, factoryId) });
    },
  });
}

export function useUpdateWorkOrderStatus(organizationId: string, factoryId: string) {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (input: {
      orderId: string;
      state: FactoriesWorkOrderState;
      result?: FactoriesWorkOrderResult;
    }) => {
      const response = await factoriesUpdateWorkOrderStatus(
        withOrganizationHeader({
          organizationId,
          path: { factoryId, orderId: input.orderId },
          body: {
            state: input.state,
            result: input.result,
          },
        }),
      );
      if (!response.data?.order) {
        throw new Error("Failed to update task status");
      }
      return response.data.order;
    },
    onSuccess: (_data, variables) => {
      invalidateWorkOrderLists(queryClient, organizationId, factoryId);
      void queryClient.invalidateQueries({
        queryKey: workOrderDetailKey(organizationId, factoryId, variables.orderId),
      });
      void queryClient.invalidateQueries({
        queryKey: workOrderEventsKey(organizationId, factoryId, variables.orderId),
      });
    },
  });
}

export function useSendWorkOrderToBacklog(organizationId: string, factoryId: string) {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (input: { orderId: string; closePullRequests: boolean; clearArtifacts: boolean }) => {
      const response = await factoriesSendWorkOrderToBacklog(
        withOrganizationHeader({
          organizationId,
          path: { factoryId, orderId: input.orderId },
          body: {
            closePullRequests: input.closePullRequests,
            clearArtifacts: input.clearArtifacts,
          },
        }),
      );
      if (!response.data?.order) {
        throw new Error("Failed to send task to the Backlog");
      }
      return response.data.order;
    },
    onSuccess: (_data, variables) => {
      invalidateWorkOrderLists(queryClient, organizationId, factoryId);
      void queryClient.invalidateQueries({
        queryKey: workOrderDetailKey(organizationId, factoryId, variables.orderId),
      });
      void queryClient.invalidateQueries({
        queryKey: workOrderEventsKey(organizationId, factoryId, variables.orderId),
      });
      void queryClient.invalidateQueries({
        queryKey: workOrderArtifactsKey(organizationId, factoryId, variables.orderId),
      });
    },
  });
}

export function useAddWorkOrderComment(organizationId: string, factoryId: string) {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (input: { orderId: string; body: string; mentionedUserIds?: string[] }) => {
      const response = await factoriesAddWorkOrderComment(
        withOrganizationHeader({
          organizationId,
          path: { factoryId, orderId: input.orderId },
          body: {
            body: input.body,
            mentionedUserIds: input.mentionedUserIds,
          },
        }),
      );
      if (!response.data?.comment) {
        throw new Error("Failed to add comment");
      }
      return response.data.comment;
    },
    onSuccess: (_data, variables) => {
      void queryClient.invalidateQueries({
        queryKey: workOrderEventsKey(organizationId, factoryId, variables.orderId),
      });
    },
  });
}

export function useWorkOrderArtifacts(organizationId: string, factoryId: string, orderId: string) {
  return useQuery({
    queryKey: workOrderArtifactsKey(organizationId, factoryId, orderId),
    queryFn: async (): Promise<FactoriesWorkOrderArtifact[]> => {
      const response = await factoriesListWorkOrderArtifacts(
        withOrganizationHeader({
          organizationId,
          path: { factoryId, orderId },
        }),
      );
      return response.data?.artifacts ?? [];
    },
    enabled: Boolean(organizationId && factoryId && orderId),
  });
}

export function useCloseWorkOrder(organizationId: string, factoryId: string) {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (input: { orderId: string; result: FactoriesWorkOrderResult }) => {
      const response = await factoriesCloseWorkOrder(
        withOrganizationHeader({
          organizationId,
          path: { factoryId, orderId: input.orderId },
          body: {
            result: input.result,
          },
        }),
      );
      if (!response.data?.order) {
        throw new Error("Failed to close task");
      }
      return response.data.order;
    },
    onMutate: ({ orderId, result }) => {
      if (result !== "RESULT_ARCHIVED") return;
      // Check membership before the websocket can remove the task from loaded pages.
      const detail = queryClient.getQueryData<FactoriesWorkOrder>(
        workOrderDetailKey(organizationId, factoryId, orderId),
      );
      const order = detail ?? cachedWorkOrderFromLists(queryClient, organizationId, factoryId, orderId);
      if (!order) return;
      return {
        order,
        unknownMembershipKeys: pageKeysWithUnknownWorkOrderMembership(
          queryClient,
          organizationId,
          factoryId,
          order.id ?? orderId,
          order,
        ),
      };
    },
    onSuccess: (order, variables, archiveContext) => {
      if (variables.result === "RESULT_ARCHIVED") {
        // Remember that both detail addresses are unavailable while the popup leaves its route.
        for (const id of new Set([variables.orderId, order.id, order.number])) {
          if (!id) continue;
          const queryKey = workOrderDetailKey(organizationId, factoryId, id);
          void queryClient.cancelQueries({ queryKey });
          queryClient.setQueryData(queryKey, null);
        }
        updateWorkOrderListsAfterArchive(
          queryClient,
          organizationId,
          factoryId,
          order.id ?? variables.orderId,
          archiveContext,
        );
        void queryClient.invalidateQueries({ queryKey: workOrdersKey(organizationId, factoryId), exact: true });
        void queryClient.invalidateQueries({
          queryKey: factoryQueryKeys.historicalWorkOrders(organizationId, factoryId),
          exact: true,
        });
        return;
      }
      invalidateWorkOrderLists(queryClient, organizationId, factoryId);
      void queryClient.invalidateQueries({
        queryKey: workOrderDetailKey(organizationId, factoryId, variables.orderId),
      });
      void queryClient.invalidateQueries({
        queryKey: workOrderEventsKey(organizationId, factoryId, variables.orderId),
      });
    },
  });
}

export async function fetchFactoryAutomations(organizationId: string, factoryId: string): Promise<FactoryAutomation[]> {
  const response = await factoriesListFactoryAutomations(
    withOrganizationHeader({
      organizationId,
      path: { factoryId },
    }),
  );
  return response.data?.automations ?? [];
}

export function useFactoryAutomations(organizationId: string, factoryId: string) {
  return useQuery({
    queryKey: factoryAppsKey(organizationId, factoryId),
    queryFn: () => fetchFactoryAutomations(organizationId, factoryId),
    enabled: Boolean(organizationId && factoryId),
  });
}

export function useCreateFactoryAutomation(organizationId: string, factoryId: string) {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (input: {
      name?: string;
      columnKey?: string;
      templateId?: string;
      installParams?: Record<string, string>;
    }) => {
      const response = await factoriesCreateFactoryAutomation(
        withOrganizationHeader({
          organizationId,
          path: { factoryId },
          body: {
            name: input.name,
            columnKey: input.columnKey,
            templateId: input.templateId,
            installParams: input.installParams,
          },
        }),
      );
      if (!response.data?.automation) {
        throw new Error("Failed to create automation");
      }
      return response.data.automation;
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: factoryAppsKey(organizationId, factoryId) });
      void queryClient.invalidateQueries({ queryKey: integrationKeys.workspace(organizationId, factoryId) });
      void queryClient.invalidateQueries({ queryKey: factoryDetailKey(organizationId, factoryId) });
    },
  });
}

export function useDeleteFactoryAutomation(organizationId: string, factoryId: string) {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (automationId: string) => {
      await factoriesDeleteFactoryAutomation(
        withOrganizationHeader({
          organizationId,
          path: { factoryId, automationId },
        }),
      );
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: factoryAppsKey(organizationId, factoryId) });
      void queryClient.invalidateQueries({ queryKey: integrationKeys.workspace(organizationId, factoryId) });
      void queryClient.invalidateQueries({ queryKey: factoryDetailKey(organizationId, factoryId) });
    },
  });
}

export function useCreateFactoryLine(organizationId: string, factoryId: string) {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (input: { name: string; steps: FactoriesFactoryLineStep[] }) => {
      const response = await factoriesCreateFactoryLine(
        withOrganizationHeader({
          organizationId,
          path: { factoryId },
          body: {
            name: input.name,
            steps: input.steps,
          },
        }),
      );
      if (!response.data?.line) {
        throw new Error("Failed to create line");
      }
      return response.data.line;
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: factoryDetailKey(organizationId, factoryId) });
    },
  });
}

export function useUpdateFactoryLine(organizationId: string, factoryId: string) {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (input: {
      lineId: string;
      name?: string;
      steps?: FactoriesFactoryLineStep[];
      columnColors?: Record<string, string>;
      stageConfiguration?: FactoryLineStageConfiguration;
    }) => {
      const response = await factoriesUpdateFactoryLine(
        withOrganizationHeader({
          organizationId,
          path: { factoryId, lineId: input.lineId },
          body: {
            name: input.name,
            steps: input.steps,
            columnColors: input.columnColors,
            stageConfiguration: input.stageConfiguration,
          },
        }),
      );
      if (!response.data?.line) {
        throw new Error("Failed to update line");
      }
      return response.data.line;
    },
    onSuccess: (line, input) => {
      if (input.stageConfiguration) {
        void queryClient.invalidateQueries({ queryKey: integrationKeys.workspace(organizationId, factoryId) });
        void queryClient.invalidateQueries({ queryKey: factoryAppsKey(organizationId, factoryId) });
        void queryClient.invalidateQueries({
          queryKey: ["factories", organizationId, factoryId, "custom-automations"],
        });
        void queryClient.invalidateQueries({
          queryKey: ["factories", organizationId, factoryId, "pr-feedback-handlers"],
        });
      }
      queryClient.setQueryData<FactoriesFactory>(factoryDetailKey(organizationId, factoryId), (current) => {
        if (!current?.lines) {
          return current;
        }
        return {
          ...current,
          lines: current.lines.map((existing) => (existing.id === line.id ? line : existing)),
        };
      });
      void queryClient.invalidateQueries({ queryKey: factoryDetailKey(organizationId, factoryId) });
    },
  });
}

export type { FactoryAutomation, FactoriesFactoryLine, FactoriesFactoryLineStep as FactoryLineStep };

export {
  useFactoryConfigurationSource,
  useConfigureFactoryConfigurationSource,
  useSyncFactoryConfigurationNow,
  useDisableFactoryConfigurationSource,
} from "./useFactoryConfigurationSource";

export function useFactorySchedulePreview(
  organizationId: string,
  factoryId: string,
  params: Record<string, string>,
  enabled: boolean,
) {
  const [now, setNow] = useState(() => Date.now());
  const preview = useQuery({
    queryKey: ["factory-schedule-preview", organizationId, factoryId, params],
    enabled: enabled && Boolean(organizationId && factoryId),
    retry: false,
    staleTime: 0,
    refetchOnMount: "always",
    queryFn: async () => {
      const response = await factoriesPreviewFactorySchedule(
        withOrganizationHeader({ organizationId, path: { factoryId }, body: { installParams: params } }),
      );
      const nextRun = response.data?.nextRun;
      const timestamp = Date.parse(nextRun ?? "");
      if (!nextRun || !Number.isFinite(timestamp) || timestamp <= Date.now()) {
        throw new Error("Could not calculate a future run. Try again.");
      }
      return nextRun;
    },
  });
  const nextRunAt = Date.parse(preview.data ?? "");
  const { refetch } = preview;
  useEffect(() => {
    const remaining = nextRunAt - Date.now();
    if (!enabled || !Number.isFinite(remaining) || remaining <= 0) return;
    const timer = setTimeout(
      () => {
        setNow(Date.now());
        void refetch();
      },
      Math.min(remaining, 60_000),
    );
    return () => clearTimeout(timer);
  }, [enabled, nextRunAt, now, refetch]);
  return { ...preview, isFuture: nextRunAt > Math.max(now, Date.now()) };
}
