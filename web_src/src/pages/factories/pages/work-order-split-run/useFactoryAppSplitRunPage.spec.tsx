import type { FactoriesFactory, FactoryLineStage } from "@/api-client";
import { factoryQueryKeys } from "@/hooks/useFactoryData";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderHook } from "@testing-library/react";
import { describe, expect, it } from "bun:test";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";

import { DRAFT_WORK_ORDER } from "../../__fixtures__/factoryPageResponses";
import { FactoriesLayoutContext } from "../../layout/factoriesLayoutContext";
import { useFactoryAppSplitRunPage } from "./useFactoryAppSplitRunPage";

const requestedStages: FactoryLineStage[] = [{ key: "requested-qa", name: "QA", kind: "STAGE_KIND_PHASE" }];
const otherStages: FactoryLineStage[] = [{ key: "other-qa", name: "Other QA", kind: "STAGE_KIND_PHASE" }];

function renderSplitRunHook(factory: FactoriesFactory | null, lineId = "requested-line") {
  const queryClient = new QueryClient({ defaultOptions: { queries: { enabled: false, retry: false } } });
  queryClient.setQueryData(factoryQueryKeys.workOrders("org-1", "factory-1"), [DRAFT_WORK_ORDER]);
  queryClient.setQueryData(
    factoryQueryKeys.workOrderDetail("org-1", "factory-1", DRAFT_WORK_ORDER.id ?? ""),
    DRAFT_WORK_ORDER,
  );

  return renderHook(() => useFactoryAppSplitRunPage(), {
    wrapper: ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={queryClient}>
        <MemoryRouter initialEntries={[`/?lineId=${lineId}&orderNumber=${DRAFT_WORK_ORDER.number}`]}>
          <FactoriesLayoutContext.Provider
            value={{
              organizationId: "org-1",
              factoryId: "factory-1",
              factoryKey: "SP",
              factory,
              factories: [],
              openCreateWorkOrder: () => {},
            }}
          >
            {children}
          </FactoriesLayoutContext.Provider>
        </MemoryRouter>
      </QueryClientProvider>
    ),
  });
}

describe("useFactoryAppSplitRunPage line stages", () => {
  it("uses the first requested line after an unrelated line", () => {
    const { result } = renderSplitRunHook({
      lines: [
        { id: "other-line", stages: otherStages },
        { id: "requested-line", stages: requestedStages },
        { id: "requested-line", stages: otherStages },
      ],
    });

    expect(result.current.fixture?.stageColumns).toEqual([{ id: "requested-qa", title: "QA" }]);
  });

  it.each<[string, FactoriesFactory | null]>([
    ["missing factory", null],
    ["missing lines", {}],
    ["unmatched ID", { lines: [{ id: "other-line", stages: otherStages }] }],
    [
      "missing stages on the first match",
      { lines: [{ id: "requested-line" }, { id: "requested-line", stages: otherStages }] },
    ],
    ["empty stages", { lines: [{ id: "requested-line", stages: [] }] }],
  ])("keeps the selected task available with %s", (_name, factory) => {
    const { result } = renderSplitRunHook(factory);

    expect(result.current.fixture?.title).toBe(DRAFT_WORK_ORDER.title);
    expect(result.current.fixture?.stageColumns).toBeUndefined();
  });
});
