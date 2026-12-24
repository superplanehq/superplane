import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";

import type { AgentActivityRecord } from "./agentActivity";
import { useAgentActivityStream } from "./useAgentActivityStream";

const { pumpMock, stopMock } = vi.hoisted(() => ({
  pumpMock: vi.fn(),
  stopMock: vi.fn(),
}));

vi.mock("@/ui/CanvasPage/RunnerLiveLogDialog/liveLogStream", () => {
  class LiveLogStreamMock {
    pump = pumpMock;
    stop = stopMock;
  }

  return { LiveLogStream: LiveLogStreamMock };
});

type StreamHandlers = {
  onOpen?: () => void;
  onRecord?: (record: AgentActivityRecord) => void;
};

const activityRecord: AgentActivityRecord = {
  schema_version: 2,
  type: "activity_start",
  activity_id: "activity-1",
  event_id: "event-1",
  sequence: 1,
  provider: "claude",
};

beforeEach(() => {
  pumpMock.mockReset();
  stopMock.mockReset();
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

function hangAfterOpen(onReady?: (handlers: StreamHandlers) => void) {
  return (handlers: StreamHandlers) => {
    handlers.onOpen?.();
    onReady?.(handlers);
    return new Promise<boolean>((resolve) => {
      stopMock.mockImplementation(() => resolve(false));
    });
  };
}

function renderStream() {
  return renderHook(
    ({ executionId }) =>
      useAgentActivityStream({
        organizationId: "organization-1",
        canvasId: "canvas-1",
        executionId,
        active: true,
      }),
    { initialProps: { executionId: "execution-1" } },
  );
}

describe("useAgentActivityStream", () => {
  it("delivers records in arrival order per frame and cancels pending delivery on execution change", () => {
    let nextFrame = 1;
    const requestFrame = vi.spyOn(window, "requestAnimationFrame").mockImplementation(() => nextFrame++);
    const cancelFrame = vi.spyOn(window, "cancelAnimationFrame").mockImplementation(() => undefined);
    pumpMock.mockImplementation(hangAfterOpen());

    const { result, rerender } = renderStream();
    const initialStream: StreamHandlers = pumpMock.mock.calls[0][0];

    act(() => {
      initialStream.onRecord?.(activityRecord);
      initialStream.onRecord?.({ ...activityRecord, activity_id: "activity-2", event_id: "event-2" });
    });
    expect(requestFrame).toHaveBeenCalledTimes(1);
    expect(result.current.activities).toEqual([]);

    act(() => requestFrame.mock.calls[0][0](performance.now()));
    expect(result.current.activities.map(({ id }) => id)).toEqual(["activity-1", "activity-2"]);

    act(() => {
      initialStream.onRecord?.({ ...activityRecord, activity_id: "pending", event_id: "event-3" });
    });
    expect(requestFrame).toHaveBeenCalledTimes(2);
    rerender({ executionId: "execution-2" });
    expect(cancelFrame).toHaveBeenCalledWith(2);
    expect(result.current.activities).toEqual([]);

    const replacementStream: StreamHandlers = pumpMock.mock.calls[1][0];
    act(() => replacementStream.onRecord?.({ ...activityRecord, activity_id: "replacement" }));
    act(() => requestFrame.mock.calls[2][0](performance.now()));
    expect(result.current.activities.map(({ id }) => id)).toEqual(["replacement"]);
  });

  it("stops a silent open feed after 15 seconds and starts another session", async () => {
    vi.useFakeTimers();
    pumpMock.mockImplementation(hangAfterOpen());

    const { result } = renderStream();

    await act(async () => {
      await Promise.resolve();
    });
    expect(pumpMock).toHaveBeenCalledTimes(1);
    expect(result.current.isConnected).toBe(true);
    expect(result.current.hasConnectedOnce).toBe(true);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(14_000);
    });
    expect(pumpMock).toHaveBeenCalledTimes(1);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_000);
    });
    expect(stopMock).toHaveBeenCalled();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(2_000);
    });
    expect(pumpMock).toHaveBeenCalledTimes(2);
    await waitFor(() => expect(result.current.isConnected).toBe(true));
    expect(result.current.hasConnectedOnce).toBe(true);
    expect(result.current.error).toBeUndefined();
  });

  it("stops the current feed on unmount without reconnecting", async () => {
    vi.useFakeTimers();
    pumpMock.mockImplementation(hangAfterOpen());
    const { unmount } = renderStream();
    expect(pumpMock).toHaveBeenCalledTimes(1);

    unmount();
    expect(stopMock).toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(17_000);

    expect(pumpMock).toHaveBeenCalledTimes(1);
  });

  it("does not stop a replacement stream with a prior quiet timer", async () => {
    vi.useFakeTimers();
    pumpMock
      .mockImplementationOnce((handlers: StreamHandlers) => {
        handlers.onOpen?.();
        return Promise.resolve();
      })
      .mockImplementation(() => new Promise(() => undefined));

    const { result } = renderStream();

    await act(async () => {
      await Promise.resolve();
    });
    expect(pumpMock).toHaveBeenCalledTimes(1);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(2_000);
    });
    expect(pumpMock).toHaveBeenCalledTimes(2);
    const stopsAfterReconnect = stopMock.mock.calls.length;

    await act(async () => {
      await vi.advanceTimersByTimeAsync(13_000);
    });
    expect(stopMock.mock.calls.length).toBe(stopsAfterReconnect);
    expect(result.current.error).toBeUndefined();
  });

  it("resets the quiet timer on a later record and does not reconnect again", async () => {
    vi.useFakeTimers();
    let handlers: StreamHandlers | undefined;
    pumpMock.mockImplementation(
      hangAfterOpen((next) => {
        handlers = next;
      }),
    );

    renderStream();

    await act(async () => {
      await Promise.resolve();
    });
    expect(pumpMock).toHaveBeenCalledTimes(1);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(15_000);
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2_000);
    });
    expect(pumpMock).toHaveBeenCalledTimes(2);
    const stopsAfterReconnect = stopMock.mock.calls.length;

    act(() => {
      handlers?.onRecord?.(activityRecord);
    });

    await act(async () => {
      await vi.advanceTimersByTimeAsync(14_000);
    });
    expect(pumpMock).toHaveBeenCalledTimes(2);
    expect(stopMock.mock.calls.length).toBe(stopsAfterReconnect);
  });
});
