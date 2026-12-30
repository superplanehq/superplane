import type { CanvasesCanvas, CanvasesCanvasVersion } from "@/api-client";
import { getWorkflowSaveSignature } from "../utils";

export function reconcileSavedCanvasWorkflow({
  submitted,
  version,
  current,
  recordSaved,
  applySaved,
}: {
  submitted: CanvasesCanvas;
  version?: CanvasesCanvasVersion;
  current: CanvasesCanvas | null | undefined;
  recordSaved: (workflow: CanvasesCanvas) => void;
  applySaved: (workflow: CanvasesCanvas) => void;
}): boolean {
  const saved = { ...submitted, spec: version?.spec ?? submitted.spec };
  recordSaved(saved);
  if (!current || getWorkflowSaveSignature(current) !== getWorkflowSaveSignature(submitted)) return false;

  applySaved({ ...current, spec: saved.spec });
  return true;
}
