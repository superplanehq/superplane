import { describe, expect, it } from "bun:test";
import { buildBuildingBlockCategories } from "./buildingBlocks";

const triggers = [
  { name: "onBroadcast", label: "On Broadcast" },
  { name: "onRun", label: "On Run" },
  { name: "onWorkOrder", label: "On Task" },
];

const components = [
  { name: "deploy", label: "Deploy" },
  { name: "broadcastMessage", label: "Broadcast Message" },
  { name: "runApp", label: "Run App" },
  { name: "addRunError", label: "Add Run Error" },
  { name: "createWorkOrder", label: "Create Task" },
  { name: "addPullRequest", label: "Add Pull Request" },
  { name: "runnerJS", label: "Run JavaScript" },
  { name: "runnerBash", label: "Run Bash" },
  { name: "runnerPython", label: "Run Python" },
  { name: "runnerSuperPlane", label: "Run SuperPlane Agent" },
  { name: "runnerClaudeCode", label: "Run Claude Code" },
  { name: "runnerCodex", label: "Run Codex" },
  { name: "runnerCursor", label: "Run Cursor Agent" },
  { name: "runnerOpenRouter", label: "Run OpenRouter Agent" },
  { name: "runner", label: "Run Shell Commands" },
  { name: "display", label: "Display" },
  { name: "addmemory", label: "Add Memory" },
];

describe("buildBuildingBlockCategories", () => {
  it("orders categories as Core, Runners, Debugging, Memory, then SuperPlane", () => {
    const categories = buildBuildingBlockCategories(triggers, components, []);

    expect(categories.map((category) => category.name)).toEqual([
      "Core",
      "Runners",
      "Debugging",
      "Memory",
      "SuperPlane",
    ]);
    expect(categories.find((category) => category.name === "SuperPlane")?.blocks.map((block) => block.name)).toEqual([
      "onBroadcast",
      "onRun",
      "addRunError",
      "broadcastMessage",
      "runApp",
    ]);
    expect(categories.find((category) => category.name === "Runners")?.blocks.map((block) => block.name)).toEqual([
      "runner",
      "runnerBash",
      "runnerJS",
      "runnerPython",
      "runnerSuperPlane",
      "runnerClaudeCode",
      "runnerCodex",
      "runnerOpenRouter",
    ]);
    expect(categories.find((category) => category.name === "Core")?.blocks.map((block) => block.name)).toEqual([
      "deploy",
    ]);
  });

  it("offers Run Cursor Agent in Runners when the organization enables it", () => {
    const categories = buildBuildingBlockCategories(triggers, components, [], { cursorAgentEnabled: true });
    expect(categories.find((category) => category.name === "Runners")?.blocks).toContainEqual(
      expect.objectContaining({ name: "runnerCursor" }),
    );
  });

  it("includes factory components in SuperPlane for factory-owned apps", () => {
    const categories = buildBuildingBlockCategories(triggers, components, [], { isFactoryApp: true });

    expect(categories.find((category) => category.name === "SuperPlane")?.blocks.map((block) => block.name)).toEqual([
      "onBroadcast",
      "onRun",
      "onWorkOrder",
      "addPullRequest",
      "addRunError",
      "broadcastMessage",
      "createWorkOrder",
      "runApp",
    ]);
  });

  it("hides retired core actions from the picker in all apps", () => {
    const withRetired = [...components, { name: "updatePullRequestBodySection", label: "Update PR Body Section" }];

    for (const isFactoryApp of [false, true]) {
      const blockNames = buildBuildingBlockCategories(triggers, withRetired, [], { isFactoryApp }).flatMap((category) =>
        category.blocks.map((block) => block.name),
      );

      expect(blockNames).not.toContain("updatePullRequestBodySection");
    }
  });
});
