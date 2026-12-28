import { describe, expect, it } from "bun:test";
import type { EventState } from "@/ui/componentBase";
import type { ExecutionInfo, OutputPayload } from "../types";
import { runPipelineStateFunction } from "./run_pipeline";
import { buildGitLabDetailsContext } from "./test_support";

function buildExecution(overrides: Partial<ExecutionInfo>): ExecutionInfo {
  return buildGitLabDetailsContext({ name: "Run Pipeline", componentName: "gitlab.runPipeline" }, overrides).execution;
}

const pipelineOutput: OutputPayload = {
  type: "gitlab.pipeline",
  timestamp: new Date().toISOString(),
  data: { id: 123 },
};

describe("runPipelineStateFunction", () => {
  it("returns neutral when the execution is missing at runtime", () => {
    expect(runPipelineStateFunction(undefined as unknown as ExecutionInfo)).toBe("neutral");
  });

  it.each([
    ["success", "passed"],
    ["failed", "failed"],
    ["canceled", "failed"],
    ["cancelled", "failed"],
    ["skipped", "failed"],
    ["manual", "failed"],
    ["blocked", "failed"],
    ["", "neutral"],
    ["unknown", "neutral"],
    ["Success", "neutral"],
    ["constructor", "neutral"],
    ["toString", "neutral"],
    ["__proto__", "neutral"],
  ] satisfies [string, EventState][])("maps pipeline status %j to %s", (status, expected) => {
    expect(runPipelineStateFunction(buildExecution({ metadata: { pipeline: { status } } }))).toBe(expected);
  });

  it.each([undefined, {}, { pipeline: {} }])("returns neutral without a pipeline status: %j", (metadata) => {
    expect(runPipelineStateFunction(buildExecution({ metadata }))).toBe("neutral");
  });

  it.each([undefined, {}, { failed: [], passed: [] }])("uses pipeline status without output events: %j", (outputs) => {
    const execution = buildExecution({ outputs, metadata: { pipeline: { status: "success" } } });
    expect(runPipelineStateFunction(execution)).toBe("passed");
  });

  it("prefers failed output over passed output and success metadata", () => {
    const execution = buildExecution({
      outputs: { failed: [pipelineOutput], passed: [pipelineOutput] },
      metadata: { pipeline: { status: "success" } },
    });
    expect(runPipelineStateFunction(execution)).toBe("failed");
  });

  it("prefers passed output over failed metadata", () => {
    const execution = buildExecution({
      outputs: { passed: [pipelineOutput] },
      metadata: { pipeline: { status: "failed" } },
    });
    expect(runPipelineStateFunction(execution)).toBe("passed");
  });

  it.each([
    [
      "prefers an explicit error with a message over cancellation",
      { result: "RESULT_CANCELLED", resultReason: "RESULT_REASON_ERROR", resultMessage: "Pipeline error" },
      "error",
    ],
    [
      "prefers cancellation over a started execution when the error has no message",
      { result: "RESULT_CANCELLED", resultReason: "RESULT_REASON_ERROR", state: "STATE_STARTED" },
      "cancelled",
    ],
    ["prefers a pending execution over outputs and metadata", { state: "STATE_PENDING" }, "running"],
    ["prefers a started execution over outputs and metadata", { state: "STATE_STARTED" }, "running"],
    [
      "treats a failed execution with a message as an error",
      { result: "RESULT_FAILED", resultMessage: "Failed" },
      "error",
    ],
    ["uses output for a failed execution with no message", { result: "RESULT_FAILED" }, "failed"],
    [
      "uses output for a resolved error with a message",
      { result: "RESULT_FAILED", resultReason: "RESULT_REASON_ERROR_RESOLVED", resultMessage: "Resolved" },
      "failed",
    ],
  ] satisfies [string, Partial<ExecutionInfo>, EventState][])("%s", (_name, overrides, expected) => {
    const execution = buildExecution({
      outputs: { failed: [pipelineOutput] },
      metadata: { pipeline: { status: "success" } },
      ...overrides,
    });
    expect(runPipelineStateFunction(execution)).toBe(expected);
  });
});
