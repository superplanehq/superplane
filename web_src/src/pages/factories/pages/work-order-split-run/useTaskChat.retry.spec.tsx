import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { expect, it, vi } from "bun:test";

import type * as ApiClient from "@/api-client";
import { unmockedSrc } from "@/test/unmockedModule";

import { useTaskChat } from "./useTaskChat";

const send =
  vi.fn<(input: { body?: { retryAttemptId?: string } }) => Promise<{ data: { chat: ApiClient.FactoriesTaskChat } }>>();
vi.mock("@/api-client", () => ({
  ...unmockedSrc<typeof ApiClient>("api-client"),
  factoriesSendTaskChatMessage: (input: Parameters<typeof send>[0]) => send(input),
}));

it("reuses a retry attempt after the chat remounts until the server acknowledges it", async () => {
  send.mockRejectedValueOnce(new Error("Response lost")).mockResolvedValue({ data: { chat: { state: "idle" } } });
  const client = new QueryClient();
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  );
  const mount = () =>
    renderHook(
      () => useTaskChat({ organizationId: "org", factoryId: "factory", workOrderId: "task", enabled: false }),
      {
        wrapper,
      },
    );
  const first = mount();
  act(() => first.result.current.retryRun("run"));
  await waitFor(() => expect(first.result.current.errorMessage).toBeTruthy());
  const attempt = send.mock.calls[0]?.[0].body?.retryAttemptId;
  expect(attempt).toBeTruthy();
  first.unmount();

  const reopened = mount();
  act(() => reopened.result.current.retryRun("run"));
  await waitFor(() => expect(reopened.result.current.chat?.state).toBe("idle"));
  expect(send.mock.calls[1]?.[0].body?.retryAttemptId).toBe(attempt);
  act(() => reopened.result.current.retryRun("run"));
  await waitFor(() => expect(send).toHaveBeenCalledTimes(3));
  expect(send.mock.calls[2]?.[0].body?.retryAttemptId).not.toBe(attempt);
  reopened.unmount();
  client.clear();
});
