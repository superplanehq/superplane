import { describe, expect, it } from "bun:test";
import type { ExecutionInfo } from "../types";
import { listIssuesStateFunction } from "./list_issues";

function finishedExecution(outputs: ExecutionInfo["outputs"]): ExecutionInfo {
  const now = new Date().toISOString();
  return {
    id: "list-issues",
    createdAt: now,
    updatedAt: now,
    state: "STATE_FINISHED",
    result: "RESULT_PASSED",
    resultReason: "RESULT_REASON_OK",
    resultMessage: "",
    metadata: {},
    configuration: {},
    rootEvent: undefined,
    outputs,
  };
}

function issuePayload(statuses?: readonly string[]) {
  const result = statuses?.map((status) => ({ metric: {}, value: [Date.now() / 1000, status] }));
  return { data: { data: { result } } };
}

describe("listIssuesStateFunction", () => {
  it.each([
    ["degraded and critical issues", ["1", "2"], "critical"],
    ["only degraded issues", ["1"], "degraded"],
    ["missing results", undefined, "clear"],
    ["empty results", [], "clear"],
    ["unrecognized statuses", ["0", "3"], "clear"],
  ] as const)("maps legacy output with %s", (_scenario, statuses, expected) => {
    const execution = finishedExecution({ default: [issuePayload(statuses)] });
    expect(listIssuesStateFunction(execution)).toBe(expected);
  });

  it("uses the explicit clear channel even when both payloads report critical issues", () => {
    const execution = finishedExecution({ clear: [issuePayload(["2"])], default: [issuePayload(["2"])] });
    expect(listIssuesStateFunction(execution)).toBe("clear");
  });
});
