import type { QueryClient } from "@tanstack/react-query";
import { describe, expect, it, vi } from "bun:test";

import { canvasKeys } from "@/hooks/useCanvasData";
import type { CanvasesCanvas, SuperplaneComponentsNode } from "@/api-client";

import { executeCommitStaging } from "./commit-staging-flow";
import { reconcileSavedCanvasWorkflow } from "./saved-canvas-workflow";
import { getWorkflowSaveSignature } from "../utils";

describe("executeCommitStaging", () => {
  const node = { id: "node", type: "TYPE_ACTION", component: "render.updateEnvVar", name: "Render" } as const;
  const saveCases: [string, SuperplaneComponentsNode[], SuperplaneComponentsNode[]][] = [
    [
      "a replaced credential",
      [{ ...node, configuration: { value: "replacement" } }],
      [{ ...node, configuration: { value: { "$superplane.keep": "field:opaque" } } }],
    ],
    [
      "an ordinary field edit",
      [{ ...node, configuration: { service: "test", key: "changed" } }],
      [{ ...node, configuration: { key: "changed", service: "test" } }],
    ],
    ["a new node", [{ ...node, id: "new" }], [{ ...node, id: "new", configuration: {}, isCollapsed: false }]],
  ];

  it.each(saveCases)("commits after saving %s", async (_, submittedNodes, savedNodes) => {
    const submitted = { spec: { nodes: submittedNodes } };
    const version = { spec: { nodes: savedNodes } };
    let current: CanvasesCanvas = submitted;
    let savedSignature = "";
    reconcileSavedCanvasWorkflow({
      submitted,
      version,
      current,
      recordSaved: (saved) => {
        savedSignature = getWorkflowSaveSignature(saved);
      },
      applySaved: (saved) => {
        current = saved;
      },
    });
    expect(current.spec?.nodes).toEqual(savedNodes);
    const mutateAsync = vi.fn().mockResolvedValue({ version });
    expect(
      await executeCommitStaging({
        activeCanvasVersionId: "version-1",
        commitMessage: "Save changes",
        queryClient: {} as QueryClient,
        commitCanvasStagingMutation: { mutateAsync },
        consoleMutationGenerationRef: { current: 0 },
        draftCanvasSpecsRef: { current: new Map() },
        setDraftCanvasSpec: vi.fn(),
        setStagingResetNonce: vi.fn(),
        ensureVersionActionDraftReady: async () => getWorkflowSaveSignature(current) === savedSignature,
      }),
    ).toBe(true);
    expect(mutateAsync).toHaveBeenCalledWith("Save changes");
  });

  it("does not apply a save response over an edit made while the save was in progress", () => {
    const submitted = { spec: { nodes: [{ ...node, name: "First edit" }] } };
    const current = { spec: { nodes: [{ ...node, name: "Newer edit" }] } };
    const applySaved = vi.fn();
    reconcileSavedCanvasWorkflow({ submitted, current, recordSaved: vi.fn(), applySaved });
    expect(applySaved).not.toHaveBeenCalled();
  });
  it("exits edit before invalidating caches and clears local editor state", async () => {
    const committedVersion = {
      metadata: { id: "version-2" },
      spec: { nodes: [], edges: [] },
    };
    const commitCanvasStagingMutation = {
      mutateAsync: vi.fn().mockResolvedValue({ version: committedVersion }),
    };
    const draftCanvasSpecsRef = { current: new Map([["version-1", { nodes: [], edges: [] }]]) };
    const setDraftCanvasSpec = vi.fn();
    const setStagingResetNonce = vi.fn();
    const callOrder: string[] = [];
    const onCommittedVersionId = vi.fn(() => {
      callOrder.push("exit-edit");
    });
    const invalidateQueries = vi.fn().mockImplementation(async () => {
      callOrder.push("invalidate");
    });
    const setQueryData = vi.fn();
    const cancelQueries = vi.fn().mockResolvedValue(undefined);
    const removeQueries = vi.fn();
    const queryClient = { invalidateQueries, setQueryData, cancelQueries, removeQueries } as unknown as QueryClient;

    const result = await executeCommitStaging({
      organizationId: "org-1",
      canvasId: "canvas-1",
      activeCanvasVersionId: "version-1",
      commitMessage: "Update workflow",
      queryClient,
      commitCanvasStagingMutation,
      consoleMutationGenerationRef: { current: 0 },
      draftCanvasSpecsRef,
      setDraftCanvasSpec,
      setStagingResetNonce,
      ensureVersionActionDraftReady: vi.fn().mockResolvedValue(true),
      onCommittedVersionId,
    });

    expect(result).toBe(true);
    expect(onCommittedVersionId).toHaveBeenCalledWith("version-2");
    expect(callOrder[0]).toBe("exit-edit");
    expect(callOrder.indexOf("invalidate")).toBeGreaterThan(0);
    expect(setQueryData).toHaveBeenCalledWith(canvasKeys.detail("org-1", "canvas-1"), expect.any(Function));
    expect(invalidateQueries).toHaveBeenCalledWith({
      queryKey: canvasKeys.detail("org-1", "canvas-1"),
      refetchType: "all",
    });
    expect(invalidateQueries).toHaveBeenCalledWith({
      queryKey: canvasKeys.console("canvas-1", undefined),
      refetchType: "all",
    });
    expect(draftCanvasSpecsRef.current.has("version-1")).toBe(false);
    expect(setDraftCanvasSpec).toHaveBeenCalledWith(null);
    expect(setStagingResetNonce).toHaveBeenCalled();
  });
});
