import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "bun:test";

import type { AgentStep, AutomationStage } from "./automationsViewModel";
import { CompactAgentLog } from "./CompactAgentLog";

function step(overrides: Partial<AgentStep>): AgentStep {
  return {
    id: "step",
    title: "Step",
    type: "bash",
    status: "passed",
    summary: "",
    toolCount: 0,
    events: [],
    ...overrides,
  };
}

function renderLog(agentSteps: AgentStep[]) {
  const stage = { id: "implement", agentSteps } as AutomationStage;
  render(<CompactAgentLog stage={stage} />);
  return screen.getByTestId("redesign-compact-agent-log-implement");
}

describe("CompactAgentLog", () => {
  it("shows the command that runs after the agent prompt", () => {
    const log = renderLog([
      step({ id: "prompt", title: "Implement the change", type: "prompt" }),
      step({ id: "push", title: "Push branch", status: "running" }),
    ]);

    expect(log).toHaveTextContent("Push branch");
    expect(log).not.toHaveTextContent("Implement the change");
  });

  it("shows the failed command instead of the earlier prompt", () => {
    const log = renderLog([
      step({ id: "prompt", title: "Implement the change", type: "prompt" }),
      step({ id: "push", title: "Push branch", status: "failed" }),
    ]);

    expect(log).toHaveTextContent("Push branch");
  });

  it("shows the last agent prompt of a passed run", () => {
    const log = renderLog([
      step({ id: "prompt", title: "Implement the change", type: "prompt" }),
      step({ id: "cleanup", title: "Clean up workspace" }),
    ]);

    expect(log).toHaveTextContent("Implement the change");
  });
});
