import { describe, expect, it } from "bun:test";

import {
  DRAFT_START_MODEL_AUTO,
  canvasNodesForRunnerModel,
  displayRunnerModel,
  draftStartModelPayload,
  phaseWithRunnerModel,
  runnerModelsFromCanvasNodes,
} from "./draftStartModel";

describe("draftStartModelPayload", () => {
  it("sends no model for Auto", () => {
    expect(draftStartModelPayload(DRAFT_START_MODEL_AUTO)).toBeUndefined();
    expect(draftStartModelPayload("")).toBeUndefined();
    expect(draftStartModelPayload("  ")).toBeUndefined();
  });

  it("sends the listed id", () => {
    expect(draftStartModelPayload("claude-opus-4-6")).toBe("claude-opus-4-6");
  });
});

describe("displayRunnerModel", () => {
  it("keeps a short alias when no versioned models are known", () => {
    expect(displayRunnerModel("opus")).toBe("opus 5-5");
  });

  it("keeps an exact native model ID when the catalog also includes versioned Claude models", () => {
    expect(displayRunnerModel("opus", ["opus", "claude-opus-5-5"])).toBe("opus");
  });

  it("shows the newest model in the alias family", () => {
    expect(displayRunnerModel("sonnet", ["claude-sonnet-4-5", "claude-sonnet-4-6", "claude-opus-5-5"])).toBe(
      "sonnet 4-6",
    );
  });

  it("uses the short Claude label for a provider path", () => {
    expect(displayRunnerModel("anthropic/claude-opus-4-6")).toBe("opus 4-6");
    expect(displayRunnerModel("anthropic/claude-opus-5-5")).toBe("opus 5-5");
  });

  it("keeps the last path segment of a hosted SuperPlane id", () => {
    expect(displayRunnerModel("hosted::openrouter::x-ai/grok-4.6")).toBe("grok-4.6");
  });

  it("shortens each id in a joined list", () => {
    expect(displayRunnerModel("anthropic/claude-opus-4-6 · anthropic/claude-sonnet-4-6")).toBe("opus 4-6 · sonnet 4-6");
  });
});

describe("runnerModelsFromCanvasNodes", () => {
  it("joins distinct runner models from canvas nodes", () => {
    expect(
      runnerModelsFromCanvasNodes([
        { configuration: { model: "anthropic/claude-opus-4-6" } },
        { configuration: { model: "anthropic/claude-opus-4-6" } },
        { configuration: { model: "anthropic/claude-sonnet-4-6" } },
      ]),
    ).toBe("anthropic/claude-opus-4-6 · anthropic/claude-sonnet-4-6");
  });
});

describe("canvasNodesForRunnerModel", () => {
  const ran = { id: "ran", configuration: { model: "hosted::openrouter::x-ai/grok-4.6" } };
  const idle = { id: "idle", configuration: { model: "anthropic/claude-sonnet-4-6" } };

  it("keeps all nodes when the run has no executed runner model", () => {
    expect(canvasNodesForRunnerModel([ran, idle], { ran: "did_not_run", idle: "did_not_run" })).toEqual([ran, idle]);
    expect(canvasNodesForRunnerModel([ran, idle])).toEqual([ran, idle]);
  });

  it("keeps nodes that ran when one of them has a model", () => {
    expect(canvasNodesForRunnerModel([ran, idle], { ran: "running", idle: "did_not_run" })).toEqual([ran]);
  });
});

describe("phaseWithRunnerModel", () => {
  it("keeps an explicit Cursor model and uses its configured model as the default", () => {
    const nodes = [{ component: "runnerCursor", configuration: { model: "claude-sonnet-4-6" } }];
    expect(phaseWithRunnerModel({ model: "gpt-5" }, nodes).model).toBe("gpt-5");
    expect(phaseWithRunnerModel({ model: undefined }, nodes).model).toBe("claude-sonnet-4-6");
  });

  it("keeps a model already on the phase", () => {
    expect(phaseWithRunnerModel({ model: "opus" }, [{ configuration: { model: "sonnet" } }]).model).toBe("opus");
  });

  it("fills Auto from the canvas when the phase has no model", () => {
    expect(phaseWithRunnerModel({ model: undefined }, [{ configuration: { model: "opus" } }]).model).toBe("opus");
  });

  it("keeps a start model the canvas runners can use", () => {
    expect(
      phaseWithRunnerModel({ model: "claude-opus-4-6" }, [
        { component: "runnerClaudeCode", configuration: { model: "claude-sonnet-4-6" } },
      ]).model,
    ).toBe("claude-opus-4-6");
  });

  it("uses the canvas model when the start model is for another runner", () => {
    expect(
      phaseWithRunnerModel({ model: "claude-opus-4-6" }, [
        { component: "runnerCodex", configuration: { model: "gpt-5" } },
      ]).model,
    ).toBe("gpt-5");
  });

  it("keeps a hosted SuperPlane start model", () => {
    expect(
      phaseWithRunnerModel({ model: "hosted::openrouter::x-ai/grok-4.6" }, [
        { component: "runnerSuperPlane", configuration: {} },
      ]).model,
    ).toBe("hosted::openrouter::x-ai/grok-4.6");
  });
});
