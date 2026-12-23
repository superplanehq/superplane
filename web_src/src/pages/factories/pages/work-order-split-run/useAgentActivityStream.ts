import { useEffect, useState, type Dispatch, type SetStateAction } from "react";

import { LiveLogStream } from "@/ui/CanvasPage/RunnerLiveLogDialog/liveLogStream";

import {
  emptyAgentActivityState,
  reduceAgentActivityRecords,
  type AgentActivity,
  type AgentActivityRecord,
  type AgentActivityState,
} from "./agentActivity";

const RECONNECT_DELAY_MS = 2000;
const QUIET_ABORT_MS = 15_000;

function isAbortError(error: unknown): boolean {
  return error instanceof Error && error.name === "AbortError";
}

type AgentActivityStreamResult = {
  activities: AgentActivity[];
  error?: string;
  isConnected: boolean;
  hasConnectedOnce: boolean;
};

type StreamConnection = Omit<AgentActivityStreamResult, "activities"> & { executionId?: string };
type ScopedActivityState = { executionId?: string; activity: AgentActivityState };

function waitToReconnect(signal: AbortSignal) {
  return new Promise<void>((resolve) => {
    const timeout = window.setTimeout(resolve, RECONNECT_DELAY_MS);
    signal.addEventListener(
      "abort",
      () => {
        window.clearTimeout(timeout);
        resolve();
      },
      { once: true },
    );
  });
}

function disconnectedConnection(current: StreamConnection, executionId: string, error: string): StreamConnection {
  return {
    executionId,
    error,
    isConnected: false,
    hasConnectedOnce: current.executionId === executionId && current.hasConnectedOnce,
  };
}

function reduceScopedActivityRecords(
  current: ScopedActivityState,
  executionId: string,
  records: AgentActivityRecord[],
): ScopedActivityState {
  const activity = current.executionId === executionId ? current.activity : emptyAgentActivityState;
  return { executionId, activity: reduceAgentActivityRecords(activity, records) };
}

function createActivityRecordQueue(deliver: (records: AgentActivityRecord[]) => void) {
  let pendingRecords: AgentActivityRecord[] = [];
  let animationFrame: number | undefined;

  function flush() {
    animationFrame = undefined;
    if (pendingRecords.length === 0) {
      return;
    }
    const batch = pendingRecords;
    pendingRecords = [];
    deliver(batch);
  }

  return {
    enqueue(record: AgentActivityRecord) {
      pendingRecords.push(record);
      if (animationFrame === undefined) {
        animationFrame = window.requestAnimationFrame(flush);
      }
    },
    clear() {
      if (animationFrame !== undefined) {
        window.cancelAnimationFrame(animationFrame);
        animationFrame = undefined;
      }
      pendingRecords = [];
    },
  };
}

export function useAgentActivityStream({
  organizationId,
  canvasId,
  executionId,
  active,
}: {
  organizationId?: string;
  canvasId?: string;
  executionId?: string;
  active: boolean;
}): AgentActivityStreamResult {
  const [scopedState, setScopedState] = useState<ScopedActivityState>({
    executionId,
    activity: emptyAgentActivityState,
  });
  const [connection, setConnection] = useState<StreamConnection>({
    executionId,
    isConnected: false,
    hasConnectedOnce: false,
  });
  const state = scopedState.executionId === executionId ? scopedState.activity : emptyAgentActivityState;
  const currentConnection =
    connection.executionId === executionId ? connection : { isConnected: false, hasConnectedOnce: false };

  useEffect(
    () =>
      connectAgentActivity({
        organizationId,
        canvasId,
        executionId,
        active,
        setScopedState,
        setConnection,
      }),
    [active, canvasId, executionId, organizationId],
  );

  return {
    activities: state.activities,
    error: currentConnection.error,
    isConnected: currentConnection.isConnected,
    hasConnectedOnce: currentConnection.hasConnectedOnce,
  };
}

function connectAgentActivity({
  organizationId,
  canvasId,
  executionId,
  active,
  setScopedState,
  setConnection,
}: {
  organizationId?: string;
  canvasId?: string;
  executionId?: string;
  active: boolean;
  setScopedState: Dispatch<SetStateAction<ScopedActivityState>>;
  setConnection: Dispatch<SetStateAction<StreamConnection>>;
}) {
  if (!organizationId || !canvasId || !executionId || !active) {
    return;
  }
  const abortController = new AbortController();
  let stream: LiveLogStream | undefined;
  let quietTimer: number | undefined;
  let stoppedForQuiet = false;

  const clearQuietTimer = () => {
    if (quietTimer === undefined) {
      return;
    }
    window.clearTimeout(quietTimer);
    quietTimer = undefined;
  };
  const armQuietTimer = () => {
    stoppedForQuiet = false;
    clearQuietTimer();
    quietTimer = window.setTimeout(() => {
      if (stoppedForQuiet || abortController.signal.aborted) {
        return;
      }
      stoppedForQuiet = true;
      stream?.stop();
    }, QUIET_ABORT_MS);
  };

  const recordQueue = createActivityRecordQueue((records) => {
    setScopedState((current) => reduceScopedActivityRecords(current, executionId, records));
  });

  const run = async () => {
    while (!abortController.signal.aborted) {
      const currentStream = new LiveLogStream(organizationId, canvasId, executionId);
      stream = currentStream;
      try {
        await currentStream.pump({
          onOpen: () => {
            setConnection({ executionId, isConnected: true, hasConnectedOnce: true });
            armQuietTimer();
          },
          onRecord: (record) => {
            armQuietTimer();
            recordQueue.enqueue(record);
          },
          onLogLine: () => undefined,
          onStreamError: (message) => setConnection((current) => disconnectedConnection(current, executionId, message)),
        });
      } catch (streamError) {
        if (!abortController.signal.aborted && !isAbortError(streamError)) {
          const message = streamError instanceof Error ? streamError.message : String(streamError);
          setConnection((current) => disconnectedConnection(current, executionId, message));
        }
      } finally {
        clearQuietTimer();
        currentStream.stop();
        if (stream === currentStream) {
          stream = undefined;
        }
        if (!abortController.signal.aborted) {
          setConnection((current) =>
            current.executionId === executionId ? { ...current, isConnected: false } : current,
          );
        }
      }
      if (!abortController.signal.aborted) {
        await waitToReconnect(abortController.signal);
      }
    }
  };

  void run();
  return () => {
    abortController.abort();
    clearQuietTimer();
    stream?.stop();
    recordQueue.clear();
  };
}
