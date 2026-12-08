import { describe, expect, it, vi } from "bun:test";
import ts from "typescript";

import { JAVASCRIPT_STEP_TEMPLATE } from "./customAutomation";

const AsyncFunction = Object.getPrototypeOf(async () => {}).constructor as new (
  ...arguments_: string[]
) => (...arguments_: unknown[]) => Promise<void>;

describe("JavaScript step starter", () => {
  it.each(["task", "workspace"])("runs the SDK example in a %s context", async (context) => {
    const addArtifact = vi.fn(async () => ({ id: "artifact-1" }));
    const tasks = [{ key: "DEMO-1", title: "Example task" }];
    const listTasks = vi.fn(async () => ({ tasks }));
    const log = vi.fn();
    const superplane = {
      artifacts: { add: addArtifact },
      tasks: { list: listTasks },
    };
    const compiled = ts.transpileModule(JAVASCRIPT_STEP_TEMPLATE, {
      compilerOptions: { target: ts.ScriptTarget.ESNext, module: ts.ModuleKind.CommonJS },
    });
    const run = new AsyncFunction("require", "exports", "process", "console", compiled.outputText);
    await run(
      (name: string) => {
        if (name !== "@superplane/sdk") throw new Error(`Unexpected import: ${name}`);
        return { __esModule: true, default: superplane };
      },
      {},
      { env: context === "task" ? { SUPERPLANE_TASK_ID: "task-1" } : {} },
      { log },
    );

    if (context === "task") {
      expect(addArtifact).toHaveBeenCalledWith(expect.objectContaining({ type: "markdown", body: expect.any(String) }));
      expect(listTasks).not.toHaveBeenCalled();
      return;
    }
    expect(addArtifact).not.toHaveBeenCalled();
    expect(listTasks).toHaveBeenCalledWith({ state: "open", limit: 10 });
    expect(log).toHaveBeenCalledWith(tasks);
  });
});
