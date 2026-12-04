import { useEffect, useState } from "react";
import { getApiErrorMessage } from "@/lib/errors";
import type { CustomAutomationColumn } from "@/pages/factories/lib/customAutomation";
import {
  automationDefinitionYaml,
  parseAutomationForCanvas,
  type AutomationDefinition,
} from "@/pages/factories/lib/customAutomationDefinition";

export function useCustomAutomationSourceDraft(initial: string, stage: CustomAutomationColumn, revision?: number) {
  const [baseline, setBaseline] = useState(() => ({
    source: initial,
    stage,
    revision,
    canvas: projectSource(initial, stage),
  }));
  const [source, setSource] = useState(initial);
  const [isYamlOpen, setYamlOpen] = useState(false);
  const [problem, setProblem] = useState("");
  const [definition, setDefinition] = useState(baseline.canvas.definition);
  const dirty = source !== baseline.source;
  const sourceChanged = initial !== baseline.source || revision !== baseline.revision || stage !== baseline.stage;

  useEffect(() => {
    // A background sync can refresh a clean editor without replacing unsaved input.
    if (dirty || !sourceChanged) return;
    const canvas = projectSource(initial, stage);
    setBaseline({ source: initial, revision, stage, canvas });
    setSource(initial);
    setDefinition(canvas.definition);
    setProblem("");
  }, [dirty, sourceChanged, initial, revision, stage]);
  const editYaml = (yaml: string) => {
    setSource(yaml);
    setProblem("");
    setDefinition(undefined);
  };
  const editCanvas = (patch: Partial<AutomationDefinition>) => {
    if (!definition) return;
    const next = { ...definition, ...patch };
    const yaml = automationDefinitionYaml(next);
    if (yaml === automationDefinitionYaml(definition)) return;
    setDefinition(next);
    setSource(yaml);
  };
  const openVisualEditor = () => {
    if (!definition) {
      const projected = projectSource(source, baseline.stage);
      if (!projected.definition) {
        setProblem(projected.problem);
        return;
      }
      setDefinition(projected.definition);
    }
    setProblem("");
    setYamlOpen(false);
  };
  return {
    isYamlOpen: isYamlOpen || !definition,
    source,
    definition,
    dirty,
    stage: baseline.stage,
    revision: baseline.revision,
    hasNewerRevision: dirty && sourceChanged,
    problem: problem || (!dirty ? baseline.canvas.problem : ""),
    editYaml,
    editCanvas,
    openYaml: () => setYamlOpen(true),
    openVisualEditor,
  };
}

function projectSource(source: string, stage: CustomAutomationColumn) {
  try {
    return { definition: parseAutomationForCanvas(source, stage), problem: "" };
  } catch (error) {
    return {
      definition: undefined,
      problem: getApiErrorMessage(error, "SuperPlane could not open this YAML in the visual editor."),
    };
  }
}
