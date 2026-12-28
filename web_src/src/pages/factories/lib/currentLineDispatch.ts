import type { FactoriesWorkOrderLineDispatch } from "@/api-client";

/** Match stage reporting without changing the chronological history. */
export function currentLineDispatch(dispatches: readonly FactoriesWorkOrderLineDispatch[] = []) {
  let latest: FactoriesWorkOrderLineDispatch | undefined;
  for (let index = dispatches.length - 1; index >= 0; index--) {
    const dispatch = dispatches[index];
    if (dispatch.state === "STATE_ACTIVE") return dispatch;
    if (!latest || dispatchTimestamp(dispatch) > dispatchTimestamp(latest)) latest = dispatch;
  }
  return latest;
}

function dispatchTimestamp(dispatch: FactoriesWorkOrderLineDispatch) {
  // Protobuf uses UTC. Remove Z so timestamps with fractional seconds sort after the whole second.
  return (dispatch.updatedAt ?? dispatch.finishedAt ?? dispatch.createdAt ?? "").replace(/Z$/, "");
}
