import { afterEach, describe, expect, it, vi } from "bun:test";

import {
  isBenignLiveLogWait,
  LIVE_LOG_ERROR_CODE_HEADER,
  LIVE_LOG_SESSION_NOT_READY_CODE,
  LiveLogRequestError,
} from "./liveLogErrors";
import {
  consumeLiveLogNdjsonLine,
  LiveLogStream,
  reducePromptUsageFromLiveLogLines,
  type LiveLogStreamHandlers,
} from "./liveLogStream";

function handlers(overrides: Partial<LiveLogStreamHandlers> = {}): LiveLogStreamHandlers {
  return {
    onLogLine: vi.fn(),
    onStreamError: vi.fn(),
    onTurn: vi.fn(),
    ...overrides,
  };
}

describe("consumeLiveLogNdjsonLine", () => {
  it("ignores heartbeat records before activity dispatch", () => {
    const next = handlers({ onRecord: vi.fn() });
    consumeLiveLogNdjsonLine('{"type":"ping"}', next);
    consumeLiveLogNdjsonLine('{"type":"ping","schema_version":2}', next);

    expect(next.onLogLine).not.toHaveBeenCalled();
    expect(next.onStreamError).not.toHaveBeenCalled();
    expect(next.onRecord).not.toHaveBeenCalled();
    expect(next.onTurn).not.toHaveBeenCalled();
  });
  it("routes a structured turn record to onTurn", () => {
    const next = handlers();
    consumeLiveLogNdjsonLine('{"type":"turn","turn":3,"usage":{"input_tokens":10,"output_tokens":2}}', next);

    expect(next.onTurn).toHaveBeenCalledWith(3, { input_tokens: 10, output_tokens: 2 }, undefined);
    expect(next.onLogLine).not.toHaveBeenCalled();
  });

  it("routes the agent message from a turn record", () => {
    const next = handlers();
    consumeLiveLogNdjsonLine(
      '{"type":"turn","turn":1,"usage":{"input_tokens":10,"output_tokens":2},"message":"I will inspect the remotes."}',
      next,
    );

    expect(next.onTurn).toHaveBeenCalledWith(1, { input_tokens: 10, output_tokens: 2 }, "I will inspect the remotes.");
  });

  it("unwraps a turn record that arrived as a plaintext line", () => {
    const next = handlers();
    consumeLiveLogNdjsonLine(
      JSON.stringify({
        type: "line",
        text: '{"type":"turn","turn":4,"usage":{"input_tokens":20,"output_tokens":1}}',
      }),
      next,
    );

    expect(next.onTurn).toHaveBeenCalledWith(
      4,
      {
        input_tokens: 20,
        output_tokens: 1,
        cache_read_input_tokens: 0,
        cache_creation_input_tokens: 0,
        reasoning_tokens: 0,
      },
      undefined,
    );
    expect(next.onLogLine).not.toHaveBeenCalled();
  });

  it("keeps ordinary log lines", () => {
    const next = handlers();
    consumeLiveLogNdjsonLine(JSON.stringify({ type: "line", text: "Claude Code started" }), next);

    expect(next.onLogLine).toHaveBeenCalledWith("Claude Code started");
    expect(next.onTurn).not.toHaveBeenCalled();
  });

  it("forwards a command index on a log line", () => {
    const next = handlers();
    consumeLiveLogNdjsonLine(JSON.stringify({ type: "line", index: 2, text: "Hello" }), next);

    expect(next.onLogLine).toHaveBeenCalledWith("Hello", 2);
  });

  it("sends version 2 activity records only to the activity consumer", () => {
    const next = handlers({ onRecord: vi.fn(), onToolStart: vi.fn() });
    const record = { schema_version: 2, type: "tool_start", id: "call-1", kind: "bash", text: "pwd" };

    consumeLiveLogNdjsonLine(JSON.stringify(record), next);

    expect(next.onRecord).toHaveBeenCalledWith(record);
    expect(next.onToolStart).not.toHaveBeenCalled();
    expect(next.onLogLine).not.toHaveBeenCalled();
  });

  it("unwraps a namespaced tool record that arrived as a plaintext line", () => {
    const next = handlers({ onRecord: vi.fn(), onToolStart: vi.fn() });
    const record = {
      schema_version: 2,
      type: "activity_tool_start",
      activity_id: "activity-1",
      event_id: "activity-1:3",
      sequence: 3,
      id: "call-1",
      kind: "bash",
      input: "git status",
    };

    consumeLiveLogNdjsonLine(JSON.stringify({ type: "line", text: JSON.stringify(record) }), next);

    expect(next.onRecord).toHaveBeenCalledTimes(1);
    expect(next.onRecord).toHaveBeenCalledWith(record);
    expect(next.onToolStart).not.toHaveBeenCalled();
    expect(next.onLogLine).not.toHaveBeenCalled();
  });

  it("splits each prompt command into its own usage series", () => {
    const series = reducePromptUsageFromLiveLogLines([
      JSON.stringify({ type: "cmd_start", index: 2, text: "Implementation", kind: "prompt" }),
      JSON.stringify({ type: "line", text: '{"type":"turn","turn":1,"usage":{"input_tokens":10,"output_tokens":4}}' }),
      JSON.stringify({ type: "tool_start", id: "a", kind: "bash", text: "git status" }),
      JSON.stringify({ type: "line", text: '{"type":"turn","turn":2,"usage":{"input_tokens":8,"output_tokens":3}}' }),
      JSON.stringify({ type: "cmd_end", index: 2, status: "passed", duration_ms: 1000 }),
      JSON.stringify({ type: "cmd_start", index: 4, text: "Generate PR title and description", kind: "prompt" }),
      JSON.stringify({ type: "line", text: '{"type":"turn","turn":1,"usage":{"input_tokens":2,"output_tokens":5}}' }),
      JSON.stringify({ type: "tool_start", id: "b", kind: "bash", text: "git log main..feature --oneline" }),
    ]);

    expect(series).toHaveLength(2);
    expect(series[0].name).toBe("Implementation");
    expect(series[0].telemetry.num_turns).toBe(2);
    expect(series[0].telemetry.turns[0].tools[0].text).toBe("git status");
    expect(series[1].name).toBe("Generate PR title and description");
    expect(series[1].telemetry.num_turns).toBe(1);
    expect(series[1].telemetry.turns[0].usage.input_tokens).toBe(2);
    expect(series[1].telemetry.turns[0].tools[0].text).toContain("git log");
  });

  it("keeps the agent message from the turn record only", () => {
    const series = reducePromptUsageFromLiveLogLines([
      JSON.stringify({ type: "cmd_start", index: 2, text: "Implementation", kind: "prompt" }),
      JSON.stringify({ type: "line", text: "I will inspect the remotes." }),
      JSON.stringify({
        type: "line",
        text: '{"type":"turn","turn":1,"usage":{"input_tokens":10,"output_tokens":4},"message":"I will inspect the remotes."}',
      }),
      JSON.stringify({ type: "line", text: "partial stream" }),
      JSON.stringify({
        type: "line",
        text: '{"type":"turn","turn":2,"usage":{"input_tokens":8,"output_tokens":3}}',
      }),
    ]);

    expect(series[0].telemetry.turns[0].message).toBe("I will inspect the remotes.");
    expect(series[0].telemetry.turns[1].message).toBeUndefined();
  });
});

describe("LiveLogStream polling", () => {
  it("preserves the opaque cursor and stops at the archived state", async () => {
    let archivedBody: ReadableStreamDefaultController<Uint8Array> | undefined;
    const archivedResponse = new ReadableStream<Uint8Array>({
      start: (controller) => {
        archivedBody = controller;
        controller.enqueue(new TextEncoder().encode('{"type":"line","text":"second"}\n'));
      },
    });
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            backend: "integrated",
            stream_url: "/runner-logs",
          }),
          { status: 200 },
        ),
      )
      .mockResolvedValueOnce(
        new Response('{"type":"line","text":"first"}\n', {
          status: 200,
          headers: {
            "X-SuperPlane-Log-Cursor": "cursor-1",
            "X-SuperPlane-Log-State": "active",
          },
        }),
      )
      .mockResolvedValueOnce(
        new Response(archivedResponse, {
          status: 200,
          headers: {
            "X-SuperPlane-Log-Cursor": "cursor-2",
            "X-SuperPlane-Log-State": "archived",
          },
        }),
      );
    vi.stubGlobal("fetch", fetchMock);

    const stream = new LiveLogStream("organization-1", "canvas-1", "execution-1", 0);
    try {
      let markArchivedBodyRead: () => void = () => undefined;
      const archivedBodyRead = new Promise<void>((resolve) => {
        markArchivedBodyRead = resolve;
      });
      const onOpen = vi.fn();
      const onLogLine = vi.fn((text: string) => {
        if (text === "second") markArchivedBodyRead();
      });
      const onComplete = vi.fn();
      const final = stream.pump(handlers({ onLogLine, onOpen }));
      void final.then(onComplete);

      await archivedBodyRead;
      expect(onOpen).toHaveBeenCalledOnce();
      expect(onComplete).not.toHaveBeenCalled();
      archivedBody?.enqueue(new TextEncoder().encode('{"type":"line","text":"last"}\n'));
      archivedBody?.close();

      expect(await final).toBe(true);
      expect(fetchMock.mock.calls[2]?.[0]).toBe("/runner-logs?after=cursor-1");
      expect(onLogLine).toHaveBeenNthCalledWith(1, "first");
      expect(onLogLine).toHaveBeenNthCalledWith(2, "second");
      expect(onLogLine).toHaveBeenNthCalledWith(3, "last");
    } finally {
      stream.stop();
      vi.unstubAllGlobals();
    }
  });

  it("clears a stale cursor before loading the final object", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ backend: "integrated", stream_url: "/runner-logs" }), { status: 200 }),
      )
      .mockResolvedValueOnce(
        new Response('{"type":"line","text":"active"}\n', {
          status: 200,
          headers: {
            "X-SuperPlane-Log-Cursor": "cursor-1",
            "X-SuperPlane-Log-State": "active",
          },
        }),
      )
      .mockResolvedValueOnce(
        new Response(null, {
          status: 409,
          headers: { "X-SuperPlane-Log-Reset": "true" },
        }),
      )
      .mockResolvedValueOnce(
        new Response('{"type":"line","text":"final"}\n', {
          status: 200,
          headers: {
            "X-SuperPlane-Log-Cursor": "cursor-2",
            "X-SuperPlane-Log-State": "archived",
          },
        }),
      );
    vi.stubGlobal("fetch", fetchMock);

    try {
      const onReset = vi.fn();
      const final = await new LiveLogStream("organization-1", "canvas-1", "execution-1", 0).pump(handlers({ onReset }));

      expect(final).toBe(true);
      expect(onReset).toHaveBeenCalledTimes(1);
      expect(fetchMock.mock.calls[2]?.[0]).toBe("/runner-logs?after=cursor-1");
      expect(fetchMock.mock.calls[3]?.[0]).toBe("/runner-logs");
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it.each(["integrated", "legacy"])("downloads an archived %s log from the signed URL", async (backend) => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(JSON.stringify({ backend, stream_url: "/runner-logs" }), { status: 200 }))
      .mockResolvedValueOnce(
        new Response(null, {
          status: 204,
          headers: {
            "X-SuperPlane-Log-Cursor": "cursor-final",
            "X-SuperPlane-Log-State": "archived",
            "X-SuperPlane-Log-URL": "https://storage.example/logs",
          },
        }),
      )
      .mockResolvedValueOnce(new Response('{"type":"line","text":"from-blob"}\n', { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);

    try {
      const onLogLine = vi.fn();
      const final = await new LiveLogStream("organization-1", "canvas-1", "execution-1", 0).pump(
        handlers({ onLogLine }),
      );

      expect(final).toBe(true);
      expect(fetchMock.mock.calls[1]?.[1]).toMatchObject({
        credentials: "include",
        headers: { "x-organization-id": "organization-1" },
      });
      expect(fetchMock.mock.calls[2]?.[0]).toBe("https://storage.example/logs");
      expect(fetchMock.mock.calls[2]?.[1]).toMatchObject({ credentials: "omit" });
      expect(onLogLine).toHaveBeenCalledWith("from-blob");
    } finally {
      vi.unstubAllGlobals();
    }
  });
});

describe("LiveLogStream cancellation", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it.each(["session request", "log request", "log body", "signed log request"])(
    "stops quietly during a %s",
    async (phase) => {
      let markPending!: () => void;
      const pending = new Promise<void>((resolve) => {
        markPending = resolve;
      });
      const abortableRequest = (_url: string, { signal }: { signal: AbortSignal }) =>
        new Promise<Response>((_resolve, reject) => {
          signal.addEventListener("abort", () => reject(signal.reason), { once: true });
          markPending();
        });
      const fetchMock = vi.fn();
      if (phase !== "session request") {
        fetchMock.mockResolvedValueOnce(Response.json({ stream_url: "/runner-logs" }));
      }
      if (phase === "signed log request") {
        fetchMock.mockResolvedValueOnce(
          new Response(null, {
            headers: {
              "X-SuperPlane-Log-State": "archived",
              "X-SuperPlane-Log-URL": "https://storage.example/logs",
            },
          }),
        );
      }
      if (phase === "log body") {
        fetchMock.mockImplementationOnce((_url: string, { signal }: { signal: AbortSignal }) => {
          const body = new ReadableStream<Uint8Array>(
            {
              pull: (controller) => {
                signal.addEventListener("abort", () => controller.error(signal.reason), { once: true });
                markPending();
              },
            },
            { highWaterMark: 0 },
          );
          return Promise.resolve(new Response(body));
        });
      } else {
        fetchMock.mockImplementationOnce(abortableRequest);
      }
      vi.stubGlobal("fetch", fetchMock);

      const next = handlers();
      const stream = new LiveLogStream("organization-1", "canvas-1", "execution-1");
      const result = stream.pump(next);
      await pending;
      const requestCount = fetchMock.mock.calls.length;
      stream.stop();
      stream.stop();

      expect(await result).toBe(false);
      expect(next.onStreamError).not.toHaveBeenCalled();
      expect(fetchMock).toHaveBeenCalledTimes(requestCount);
    },
  );

  it("cancels the poll delay without another request", async () => {
    vi.useFakeTimers();
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(Response.json({ stream_url: "/runner-logs" }))
      .mockResolvedValueOnce(new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetchMock);

    let markOpen!: () => void;
    const opened = new Promise<void>((resolve) => {
      markOpen = resolve;
    });
    const next = handlers({ onOpen: markOpen });
    const stream = new LiveLogStream("organization-1", "canvas-1", "execution-1");
    const result = stream.pump(next);
    await opened;
    await vi.advanceTimersByTimeAsync(100);

    stream.stop();

    expect(await result).toBe(false);
    await vi.advanceTimersByTimeAsync(2000);
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(next.onStreamError).not.toHaveBeenCalled();
  });

  it("preserves a request failure that races with stop", async () => {
    const failure = new TypeError("network error");
    vi.stubGlobal("fetch", vi.fn().mockRejectedValueOnce(failure));
    const stream = new LiveLogStream("organization-1", "canvas-1", "execution-1");
    const result = stream.pump(handlers());
    stream.stop();

    await expect(result).rejects.toBe(failure);
  });
});

describe("LiveLogStream session errors", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("resolves after a heartbeat and clean EOF without a stream error", async () => {
    vi.stubGlobal(
      "fetch",
      vi
        .fn()
        .mockResolvedValueOnce(Response.json({ backend: "legacy", stream_url: "/runner-logs" }))
        .mockResolvedValueOnce(
          new Response('{"type":"ping"}\n{"type":"line","text":"done"}\n', {
            headers: { "X-SuperPlane-Log-State": "archived" },
          }),
        ),
    );
    const next = handlers();
    await new LiveLogStream("organization-1", "canvas-1", "execution-1").pump(next);

    expect(next.onLogLine).toHaveBeenCalledTimes(1);
    expect(next.onLogLine).toHaveBeenCalledWith("done");
    expect(next.onStreamError).not.toHaveBeenCalled();
  });

  it("preserves a real stream network failure", async () => {
    const failure = new TypeError("network error");
    vi.stubGlobal(
      "fetch",
      vi
        .fn()
        .mockResolvedValueOnce(Response.json({ backend: "legacy", stream_url: "/runner-logs" }))
        .mockResolvedValueOnce(new Response(new ReadableStream({ start: (controller) => controller.error(failure) }))),
    );

    await expect(new LiveLogStream("organization-1", "canvas-1", "execution-1").pump(handlers())).rejects.toBe(failure);
  });

  it("preserves the not-ready session code from the response header", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response("Logs are not available for this execution yet. Check again shortly.", {
          status: 404,
          statusText: "Not Found",
          headers: { [LIVE_LOG_ERROR_CODE_HEADER]: LIVE_LOG_SESSION_NOT_READY_CODE },
        }),
      ),
    );

    const stream = new LiveLogStream("organization-1", "canvas-1", "execution-1");
    try {
      await stream.pump(handlers());
      throw new Error("expected session fetch to fail");
    } catch (error) {
      expect(error).toMatchObject({
        name: "LiveLogRequestError",
        code: LIVE_LOG_SESSION_NOT_READY_CODE,
      });
      expect(isBenignLiveLogWait(error)).toBe(true);
    }
  });

  it("does not treat a 404 copy match as a wait without the error code", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response("Logs are not available for this execution yet. Check again shortly.", {
          status: 404,
          statusText: "Not Found",
        }),
      ),
    );

    const stream = new LiveLogStream("organization-1", "canvas-1", "execution-1");
    try {
      await stream.pump(handlers());
      throw new Error("expected session fetch to fail");
    } catch (error) {
      expect(error).toMatchObject({
        name: "LiveLogRequestError",
        message: "Logs are not available for this execution yet. Check again shortly.",
      });
      expect(error).toBeInstanceOf(LiveLogRequestError);
      expect((error as LiveLogRequestError).code).toBeUndefined();
      expect(isBenignLiveLogWait(error)).toBe(false);
    }
  });
});
