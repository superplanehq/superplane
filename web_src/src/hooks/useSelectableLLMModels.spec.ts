import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { createElement, type ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "bun:test";

const { organizationsListSelectableLlmModels, organizationsSyncOrganizationBilling } = vi.hoisted(() => ({
  organizationsListSelectableLlmModels: vi.fn(),
  organizationsSyncOrganizationBilling: vi.fn(),
}));

vi.mock("@/api-client", () => ({
  organizationsListSelectableLlmModels,
  organizationsSyncOrganizationBilling,
}));

import { syncOrganizationBilling, organizationBillingQueryKey } from "./useOrganizationBilling";

import { useSelectableLLMModels } from "./useSelectableLLMModels";

function createWrapper(queryClient: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return createElement(QueryClientProvider, { client: queryClient }, children);
  };
}

describe("useSelectableLLMModels", () => {
  beforeEach(() => {
    organizationsListSelectableLlmModels.mockReset();
  });

  it("does not reuse the default owner's Cursor catalog for a task created by another member", async () => {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    organizationsListSelectableLlmModels
      .mockResolvedValueOnce({ data: { effectiveDefaultModelId: "shared" } })
      .mockResolvedValueOnce({ data: { effectiveDefaultModelId: "personal" } });
    const { result, rerender } = renderHook(
      (personalCursor: boolean) =>
        useSelectableLLMModels("org", { factoryId: "factory", sources: ["subscription"], personalCursor }),
      { wrapper: createWrapper(queryClient), initialProps: false },
    );
    await waitFor(() => expect(result.current.effectiveDefaultModelId).toBe("shared"));
    rerender(true);
    await waitFor(() => expect(result.current.effectiveDefaultModelId).toBe("personal"));
    expect(organizationsListSelectableLlmModels).toHaveBeenLastCalledWith(
      expect.objectContaining({
        query: { factoryId: "factory", provider: "cursor", fundingSource: "subscription" },
      }),
    );
  });

  it("maps the union list and filters by source", async () => {
    organizationsListSelectableLlmModels.mockResolvedValue({
      data: {
        defaultThinking: {},
        models: [
          {
            source: { id: "subscription", name: "Claude subscription" },
            provider: { id: "anthropic", name: "Anthropic" },
            model: { id: "claude-sonnet-4-6", name: "claude-sonnet-4-6" },
            key: "claude-sonnet-4-6",
            label: "anthropic/claude-sonnet-4-6",
            thinking: { supportedEffortLevels: ["low", "high", "max"] },
          },
          {
            source: { id: "byok", name: "Your keys" },
            provider: { id: "anthropic", name: "Anthropic" },
            model: { id: "claude-sonnet-4-6", name: "claude-sonnet-4-6" },
            key: "byok::anthropic::claude-sonnet-4-6",
            label: "anthropic/claude-sonnet-4-6",
          },
        ],
      },
    });
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { result } = renderHook(
      () => useSelectableLLMModels("org-1", { factoryId: "factory-1", sources: ["subscription"] }),
      { wrapper: createWrapper(queryClient) },
    );

    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toEqual([
      {
        source: { id: "subscription", name: "Claude subscription" },
        provider: { id: "anthropic", name: "Anthropic" },
        model: { id: "claude-sonnet-4-6", name: "claude-sonnet-4-6" },
        key: "claude-sonnet-4-6",
        label: "anthropic/claude-sonnet-4-6",
        thinkingLevels: ["low", "high", "max"],
      },
    ]);
    expect(result.current.defaultThinkingLevels).toEqual([]);
    expect(organizationsListSelectableLlmModels).toHaveBeenCalledWith(
      expect.objectContaining({
        path: { id: "org-1" },
        query: { factoryId: "factory-1" },
      }),
    );
  });
});

it("refreshes an active model catalog when billing synchronization removes BYOK access", async () => {
  const byok = {
    source: { id: "byok", name: "Your keys" },
    provider: { id: "openai", name: "OpenAI" },
    model: { id: "gpt-5", name: "gpt-5" },
    key: "byok::openai::gpt-5",
    label: "openai/gpt-5",
  };
  organizationsListSelectableLlmModels.mockResolvedValue({ data: { models: [byok] } });
  organizationsSyncOrganizationBilling.mockImplementation(async () => {
    organizationsListSelectableLlmModels.mockResolvedValue({ data: { models: [] } });
    return { data: { productFeatures: { byo_key: false } } };
  });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const { result } = renderHook(() => useSelectableLLMModels("org-1"), { wrapper: createWrapper(queryClient) });
  await waitFor(() => expect(result.current.data).toHaveLength(1));
  await act(async () => syncOrganizationBilling("org-1", queryClient));
  await waitFor(() => expect(result.current.data).toEqual([]));
  expect(queryClient.getQueryData(organizationBillingQueryKey("org-1"))).toEqual({
    productFeatures: { byo_key: false },
  });
});
