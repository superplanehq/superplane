import * as apiClient from "@/api-client";
import { factoryQueryKeys } from "@/hooks/useFactoryData";
import { QueryClient } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, vi } from "bun:test";
import {
  PRIMARY_FACTORY_ID,
  PRIMARY_FACTORY_ROUTE_SEGMENT,
  REFUND_LINE_PLAN_ID,
} from "../__fixtures__/factoryPageResponses";
import { DEFAULT_CHECKS_BY_ORDER_ID } from "../__fixtures__/workOrderCheckFixtures";
import { factoryHomePath } from "../lib/factoryPagePaths";
import { LinesBoardSpecHarness } from "./linesPageSpecRender";
import { REVIEW_CANDIDATE_WORK_ORDERS } from "./onboarding/first-run/reviewCandidates";

function mockArchiveRefresh(order: apiClient.FactoriesWorkOrder) {
  const response = { request: new Request("http://localhost/tasks"), response: new Response() };
  let draftAvailable = true;
  let resolveClose!: (value: { data: { order: apiClient.FactoriesWorkOrder } } & typeof response) => void;
  const closeResponse = new Promise<Parameters<typeof resolveClose>[0]>((resolve) => {
    resolveClose = resolve;
  });
  const close = vi.spyOn(apiClient, "factoriesCloseWorkOrder").mockReturnValue(closeResponse);
  const list = vi.spyOn(apiClient, "factoriesListWorkOrders").mockImplementation(async ({ query }) => ({
    ...response,
    data: { orders: draftAvailable && query?.states?.includes("STATE_DRAFT") ? [order] : [] },
  }));
  const describe = vi.spyOn(apiClient, "factoriesDescribeWorkOrder").mockImplementation(async () => {
    if (!draftAvailable) throw new Error("Not Found");
    return { ...response, data: { order } };
  });
  const artifacts = vi.spyOn(apiClient, "factoriesListWorkOrderArtifacts").mockResolvedValue({
    ...response,
    data: { artifacts: [] },
  });
  return {
    close,
    describe,
    makeDraftUnavailable() {
      draftAvailable = false;
    },
    resolveArchive() {
      resolveClose({
        ...response,
        data: { order: { ...order, state: "STATE_CLOSED", result: "RESULT_ARCHIVED" } },
      });
    },
    cleanup() {
      close.mockRestore();
      list.mockRestore();
      describe.mockRestore();
      artifacts.mockRestore();
    },
  };
}

export async function expectArchiveAfterBoardRefresh() {
  const [candidate] = REVIEW_CANDIDATE_WORK_ORDERS;
  const order = { ...candidate, origin: undefined, checks: DEFAULT_CHECKS_BY_ORDER_ID[candidate.id ?? ""] };
  const board = factoryHomePath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const { close, describe, makeDraftUnavailable, resolveArchive, cleanup } = mockArchiveRefresh(order);
  const view = render(
    <LinesBoardSpecHarness path={`${board}/task/${order.number}?lineId=${REFUND_LINE_PLAN_ID}`} queryClient={client} />,
  );
  try {
    const popup = within(await screen.findByTestId("work-order-split-run"));
    const card = screen.getByTestId(`work-order-card-${order.id}`);
    expect(card).toBeVisible();
    fireEvent.click(popup.getByRole("button", { name: "Archive" }));
    await waitFor(() => expect(close).toHaveBeenCalledTimes(1));

    makeDraftUnavailable();
    await act(async () => {
      await client.invalidateQueries({ queryKey: factoryQueryKeys.workOrdersPagePrefix("org-1", PRIMARY_FACTORY_ID) });
    });
    // Poll a boolean to avoid formatting the whole popup while it is still mounted.
    await waitFor(() => expect(screen.queryByTestId("work-order-split-run") !== null).toBe(false));
    // The list refresh can trigger a permalink lookup before the archive response arrives.
    await waitFor(() =>
      expect(
        client.getQueryState(factoryQueryKeys.workOrderDetail("org-1", PRIMARY_FACTORY_ID, order.number ?? ""))?.status,
      ).toBe("error"),
    );
    describe.mockClear();

    await act(async () => {
      resolveArchive();
    });

    await waitFor(() => expect(screen.getByTestId("lines-test-location").textContent).toBe(board));
    expect(card).not.toBeInTheDocument();
    expect(screen.queryByTestId("work-order-split-run")).not.toBeInTheDocument();
    expect(describe).not.toHaveBeenCalled();
  } finally {
    view.unmount();
    cleanup();
  }
}
