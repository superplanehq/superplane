import { describe, expect, it } from "bun:test";
import type { CanvasesCanvas } from "@/api-client";
import { dematerializeCanvasSpec } from "@/pages/app/lib/workflow-spec-files";

import {
  applyPlanningReviewDraftToCanvas,
  canvasNodeToPlanningReviewComponent,
  findAgentNodes,
  planningReviewDraftFromCanvas,
  primaryAgentNode,
  serializeColumnAgentCanvas,
  type CanvasSpecNode,
} from "./columnCanvasAgent";

const implementerSteps = [
  { name: "Clone Repo", type: "bash", command: "git clone $REPO repo" },
  { name: "Implement", type: "prompt", prompt: "Implement the plan.", workingDirectory: "repo" },
];

const implementerConfiguration = {
  machineType: "e1-large-amd64",
  model: "sonnet",
  credentials: { source: "integration", integration: { name: "claude" } },
  environmentFrom: [{ source: "integration", integration: { name: "github" } }],
  environment: [{ name: "REPO", valueSource: "literal", value: "acme/web" }],
  steps: implementerSteps,
  executionTimeoutSeconds: 3600,
};

function agentNode(overrides: Partial<CanvasSpecNode> = {}): CanvasSpecNode {
  return {
    id: "implementation-agent",
    name: "Implement From Task Description",
    type: "TYPE_ACTION",
    component: "runnerClaudeCode",
    concurrency: { max: 5, key: "ci-{{ $.data.branch }}" },
    configuration: implementerConfiguration,
    ...overrides,
  };
}

function triggerNode(): CanvasSpecNode {
  return { id: "on-run", name: "On run", type: "TYPE_TRIGGER", component: "onRun", configuration: {} };
}

function canvasWith(nodes: CanvasSpecNode[]): CanvasesCanvas {
  return { metadata: { id: "app-1", liveVersionId: "version-1" }, spec: { nodes, edges: [] } };
}

describe("findAgentNodes", () => {
  it("returns no nodes when the canvas has no agent harness", () => {
    expect(findAgentNodes({ nodes: [triggerNode()] })).toEqual([]);
  });

  it("returns runner harness actions and skips bash runners", () => {
    const bash: CanvasSpecNode = {
      id: "bash-1",
      type: "TYPE_ACTION",
      component: "runnerBash",
      configuration: {},
    };
    const claude = agentNode();
    expect(findAgentNodes({ nodes: [triggerNode(), bash, claude] })).toEqual([claude]);
  });

  it("skips harness components that are not actions", () => {
    const trigger = agentNode({ id: "not-an-action", type: "TYPE_TRIGGER" });
    expect(findAgentNodes({ nodes: [trigger] })).toEqual([]);
  });

  it("returns SuperPlane harness actions", () => {
    const superplane = agentNode({
      id: "superplane-agent",
      component: "runnerSuperPlane",
      configuration: { machineType: "e1-large-amd64", steps: implementerSteps },
    });
    expect(findAgentNodes({ nodes: [triggerNode(), superplane] })).toEqual([superplane]);
  });
});

describe("primaryAgentNode", () => {
  it("returns the first agent in canvas order", () => {
    const planner = agentNode({ id: "planner-agent", name: "Agent - Plan" });
    const implementer = agentNode();
    expect(primaryAgentNode({ nodes: [triggerNode(), planner, implementer] })?.id).toBe("planner-agent");
  });

  it("returns the preferred agent when it exists", () => {
    const analysis = agentNode({ id: "analyze", name: "Analyze intake" });
    const refinement = agentNode({ id: "refine-task", name: "Refine Task" });

    expect(primaryAgentNode({ nodes: [triggerNode(), analysis, refinement] }, "refine-task")?.id).toBe("refine-task");
  });

  it("returns the first agent when the preferred agent does not exist", () => {
    const analysis = agentNode({ id: "analyze", name: "Analyze intake" });

    expect(primaryAgentNode({ nodes: [triggerNode(), analysis] }, "refine-task")?.id).toBe("analyze");
  });

  it("returns undefined when no agent exists", () => {
    expect(primaryAgentNode({ nodes: [triggerNode()] })).toBeUndefined();
  });
});

describe("planningReviewDraftFromCanvas", () => {
  it("maps the agent name, configuration, and concurrency without flattening integration refs", () => {
    const canvas = canvasWith([triggerNode(), agentNode()]);
    const draft = planningReviewDraftFromCanvas(canvas, "implementation-agent");

    expect(draft?.title).toBe("Implement From Task Description");
    expect(draft?.components).toHaveLength(1);
    expect(draft?.components[0].component).toBe("runnerClaudeCode");
    expect(draft?.components[0].configuration).toEqual(implementerConfiguration);
    expect(draft?.components[0].configuration.credentials).toEqual({
      source: "integration",
      integration: { name: "claude" },
    });
    expect(draft?.components[0].concurrency).toEqual({ max: "5", key: "ci-{{ $.data.branch }}" });
    expect((draft?.components[0].configuration.steps as typeof implementerSteps)[0].name).toBe("Clone Repo");
  });

  it("returns null when the node id is missing", () => {
    expect(planningReviewDraftFromCanvas(canvasWith([agentNode()]), "missing")).toBeNull();
  });
});

describe("applyPlanningReviewDraftToCanvas", () => {
  it("round-trips steps, model, environment, and integration refs onto the same node", () => {
    const original = agentNode({ configuration: { ...implementerConfiguration, requestedModel: "sonnet" } });
    const canvas = canvasWith([triggerNode(), original]);
    const draft = planningReviewDraftFromCanvas(canvas, "implementation-agent");
    if (!draft) {
      throw new Error("expected a draft");
    }
    draft.components[0].title = "Agent - Implement";
    draft.components[0].configuration = {
      ...draft.components[0].configuration,
      model: "opus",
    };
    draft.components[0].concurrency = { max: "8", key: "" };

    const next = applyPlanningReviewDraftToCanvas(canvas, "implementation-agent", draft);
    const patched = next.spec?.nodes?.find((node) => node.id === "implementation-agent");
    const untouched = next.spec?.nodes?.find((node) => node.id === "on-run");

    expect(untouched).toEqual(triggerNode());
    expect(patched?.name).toBe("Agent - Implement");
    expect(patched?.configuration).toMatchObject({
      model: "opus",
      requestedModel: "opus",
      credentials: { source: "integration", integration: { name: "claude" } },
      environment: [{ name: "REPO", valueSource: "literal", value: "acme/web" }],
      steps: implementerSteps,
    });
    expect(patched?.concurrency).toEqual({ max: 8 });

    const cleared = planningReviewDraftFromCanvas(next, "implementation-agent")!;
    cleared.components[0].configuration.model = "";
    const reset = applyPlanningReviewDraftToCanvas(next, "implementation-agent", cleared);
    expect(reset.spec?.nodes?.find((node) => node.id === "implementation-agent")?.configuration).toMatchObject({
      model: "",
      requestedModel: "",
    });
  });

  it.each(["raw Canvas", "legacy automation"])("serializes a patched %s agent into canvas.yaml", (kind) => {
    const trigger = triggerNode();
    if (kind === "legacy automation") trigger.metadata = { factoryTemplate: { id: "line-implementation", version: 1 } };
    const canvas = canvasWith([trigger, agentNode()]);
    const draft = planningReviewDraftFromCanvas(canvas, "implementation-agent");
    if (!draft) {
      throw new Error("expected a draft");
    }
    draft.components[0].configuration = {
      ...draft.components[0].configuration,
      model: "opus",
    };

    const yamlText = serializeColumnAgentCanvas(canvas, "implementation-agent", draft);

    expect(yamlText).toContain("kind: Canvas");
    expect(yamlText).toContain("opus");
    expect(yamlText).toContain("Clone Repo");
    expect(yamlText).toContain("name: claude");
    const configuration = dematerializeCanvasSpec(yamlText)?.nodes?.find(
      (node) => node.id === "implementation-agent",
    )?.configuration;
    expect(configuration?.model).toBe("opus");
    if (kind === "legacy automation") {
      expect(configuration?.requestedModel).toBe("opus");
      return;
    }
    expect(configuration).not.toHaveProperty("requestedModel");
  });
});

describe("canvasNodeToPlanningReviewComponent", () => {
  it("defaults a missing name and concurrency", () => {
    const component = canvasNodeToPlanningReviewComponent({
      id: "agent-1",
      type: "TYPE_ACTION",
      component: "runnerCodex",
    });
    expect(component.title).toBe("Agent");
    expect(component.component).toBe("runnerCodex");
    expect(component.concurrency).toEqual({ max: "1", key: "" });
  });

  it("keeps the Run SuperPlane Agent runner id", () => {
    const component = canvasNodeToPlanningReviewComponent(
      agentNode({
        id: "superplane-agent",
        component: "runnerSuperPlane",
      }),
    );
    expect(component.component).toBe("runnerSuperPlane");
  });
});
