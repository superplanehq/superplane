import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import {
  findPlanningSessionByWorkOrder,
  openTaskAssistant,
  sendPlanningSessionMessage,
} from "../planningSessionClient";
import { useAnalysisPlanningSession } from "./useAnalysisPlanningSession";

vi.mock("../planningSessionClient", () => ({
  findPlanningSessionByWorkOrder: vi.fn(),
  openTaskAssistant: vi.fn(),
  sendPlanningSessionMessage: vi.fn(),
  answerPlanningSessionSurvey: vi.fn(),
}));

function wrapperWithClient(client: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={client}>{children}</QueryClientProvider>;
  };
}
it("opens an assistant only on the first message and keeps its history after reopening", async () => {
  vi.mocked(findPlanningSessionByWorkOrder).mockResolvedValue(null);
  vi.mocked(openTaskAssistant).mockResolvedValue({ id: "assistant-1", state: "ended" });
  const saved = {
    id: "assistant-1",
    state: "ended",
    messages: [{ id: "m1", role: "user", text: "Keep the tone informal." }],
  };
  vi.mocked(sendPlanningSessionMessage).mockResolvedValue(saved);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const args = {
    organizationId: "org-1",
    factoryId: "factory-1",
    workOrderId: "order-1",
    enabled: true,
    canUpdate: true,
    assistant: true,
  };
  const first = renderHook(() => useAnalysisPlanningSession(args), { wrapper: wrapperWithClient(client) });
  await waitFor(() => expect(first.result.current.canSend).toBe(true));
  expect(openTaskAssistant).not.toHaveBeenCalled();
  await act(async () => {
    await first.result.current.onSend("Keep the tone informal.");
  });
  expect(sendPlanningSessionMessage).toHaveBeenCalledWith(
    "org-1",
    "factory-1",
    "assistant-1",
    "Keep the tone informal.",
  );
  first.unmount();
  vi.mocked(findPlanningSessionByWorkOrder).mockResolvedValue(saved);
  const reopened = renderHook(() => useAnalysisPlanningSession(args), {
    wrapper: wrapperWithClient(new QueryClient({ defaultOptions: { queries: { retry: false } } })),
  });
  await waitFor(() =>
    expect(
      reopened.result.current.view.messages.map((message) => ({
        role: message.role,
        text: message.kind === "text" ? message.text : undefined,
      })),
    ).toContainEqual({
      role: "user",
      text: "Keep the tone informal.",
    }),
  );
  expect(reopened.result.current.canSend).toBe(true);
});
