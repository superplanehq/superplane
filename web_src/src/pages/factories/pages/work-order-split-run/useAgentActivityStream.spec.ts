import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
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
  cleanup();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

function abortError() {
  const error = new Error("Aborted");
  error.name = "AbortError";
  return error;
}

function hangAfterOpen(onReady?: (handlers: StreamHandlers) => void) {
  return (handlers: StreamHandlers) => {
    handlers.onOpen?.();
    onReady?.(handlers);
    return new Promise<void>((_resolve, reject) => {
      stopMock.mockImplementation(() => reject(abortError()));
    });
  };
}

function renderStream() {
  return renderHook(
    ({ executionId, active }) =>
      useAgentActivityStream({
        organizationId: "organization-1",
        canvasId: "canvas-1",
        executionId,
        active,
      }),
    { initialProps: { executionId: "execution-1", active: true } },
  );
}

function controlAnimationFrames() {
  const frames = new Map<number, FrameRequestCallback>();
  let nextFrame = 0;
  const request = vi.spyOn(window, "requestAnimationFrame").mockImplementation((callback) => {
    frames.set(++nextFrame, callback);
    return nextFrame;
  });
  const cancel = vi.spyOn(window, "cancelAnimationFrame").mockImplementation((frame) => {
    frames.delete(frame);
  });
  const flush = () => {
    const callbacks = [...frames.values()];
    frames.clear();
    act(() => callbacks.forEach((callback) => callback(0)));
  };
  return { frames, request, cancel, flush };
}

function contentRecord(sequence: number, text: string): AgentActivityRecord {
  return {
    ...activityRecord,
    event_id: `event-${sequence}`,
    sequence,
    type: "line",
    channel: "assistant",
    content_id: "content-1",
    text,
  };
}

describe("useAgentActivityStream", () => {
  it("delivers records in order once per animation frame", () => {
    const frames = controlAnimationFrames();
    let handlers: StreamHandlers = {};
    pumpMock.mockImplementation(hangAfterOpen((next) => (handlers = next)));
    const { result } = renderStream();

    act(() => {
      handlers.onRecord?.(activityRecord);
      handlers.onRecord?.({
        ...activityRecord,
        event_id: "event-2",
        sequence: 2,
        type: "content_start",
        id: "content-1",
      });
      handlers.onRecord?.(contentRecord(3, "First "));
      handlers.onRecord?.(contentRecord(4, "batch"));
    });
    expect(result.current.activities).toEqual([]);
    expect(frames.request).toHaveBeenCalledTimes(1);

    frames.flush();
    expect(result.current.activities).toMatchObject([
      { id: "activity-1", sequence: 4, items: [{ type: "content", text: "First batch" }] },
    ]);

    act(() => handlers.onRecord?.(contentRecord(5, " then next")));
    expect(result.current.activities[0].items[0]).toMatchObject({ text: "First batch" });
    expect(frames.request).toHaveBeenCalledTimes(2);
    frames.flush();
    expect(result.current.activities).toMatchObject([{ sequence: 5, items: [{ text: "First batch then next" }] }]);
  });

  it("cancels and discards pending records when deactivated", () => {
    const frames = controlAnimationFrames();
    let handlers: StreamHandlers = {};
    pumpMock.mockImplementation(hangAfterOpen((next) => (handlers = next)));
    const { result, rerender } = renderStream();

    act(() => handlers.onRecord?.(activityRecord));
    const [frame, callback] = [...frames.frames.entries()][0];
    rerender({ executionId: "execution-1", active: false });

    expect(frames.cancel).toHaveBeenCalledWith(frame);
    expect(frames.frames.size).toBe(0);
    act(() => callback(0));
    expect(result.current.activities).toEqual([]);
  });

  it("hides prior activity and isolates pending records when execution changes", () => {
    const frames = controlAnimationFrames();
    let handlers: StreamHandlers = {};
    pumpMock.mockImplementation(hangAfterOpen((next) => (handlers = next)));
    const { result, rerender } = renderStream();

    act(() => handlers.onRecord?.(activityRecord));
    frames.flush();
    expect(result.current.activities).toMatchObject([{ id: "activity-1" }]);
    act(() => handlers.onRecord?.(contentRecord(2, "Discard this")));
    const [frame, callback] = [...frames.frames.entries()][0];

    rerender({ executionId: "execution-2", active: true });
    expect(result.current.activities).toEqual([]);
    expect(frames.cancel).toHaveBeenCalledWith(frame);
    act(() => callback(0));
    expect(result.current.activities).toEqual([]);

    act(() => handlers.onRecord?.({ ...activityRecord, activity_id: "activity-2" }));
    frames.flush();
    expect(result.current.activities).toMatchObject([{ id: "activity-2", sequence: 1, items: [] }]);
    expect(result.current.activities).toHaveLength(1);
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
