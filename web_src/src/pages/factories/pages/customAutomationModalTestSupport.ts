import { vi } from "bun:test";
import type { CanvasesCanvasRun, FactoriesFactoryCustomAutomation } from "@/api-client";
import type { PlanningReviewForm } from "./PlanningReviewForm";
import type { CustomAutomationColumn } from "../lib/customAutomation";
import {
  automationDefinitionYaml,
  parseAutomationForCanvas,
  type AutomationDefinition,
} from "../lib/customAutomationDefinition";

export const hooks = vi.hoisted(() => ({
  describe: vi.fn(),
  create: vi.fn(),
  update: vi.fn(),
  delete: vi.fn(),
  runs: vi.fn(),
  run: vi.fn(),
  runtime: vi.fn(),
  editConfiguration: vi.fn<(configuration: Record<string, unknown>) => void>(),
}));
vi.mock("@/hooks/useFactoryCustomAutomationData", () => ({
  factoryCustomAutomationKey: (...parts: string[]) => ["custom", ...parts],
  useFactoryCustomAutomation: (...args: unknown[]) => hooks.describe(...args) ?? {},
  useCreateFactoryCustomAutomation: () => ({ mutateAsync: hooks.create }),
  useUpdateFactoryCustomAutomation: () => ({ mutateAsync: hooks.update }),
}));
vi.mock("@/hooks/useFactoryData", () => ({
  factoryAppsKey: (...parts: string[]) => ["factory-apps", ...parts],
  useDeleteFactoryAutomation: () => ({ mutateAsync: hooks.delete }),
}));
vi.mock("@/hooks/useCanvasData", () => ({
  useInfiniteCanvasRuns: (...args: unknown[]) => hooks.runs(...args),
  useDescribeRun: (...args: unknown[]) => hooks.run(...args),
  useEventExecutions: () => ({ data: { executions: [] } }),
  useCanvasVersion: () => ({ data: { spec: { nodes: [] } } }),
}));
vi.mock("@/hooks/useCanvasWebsocket", () => ({ useCanvasRuntimeWebsocket: hooks.runtime }));
vi.mock("@/hooks/useSecrets", () => ({ useSecrets: () => ({ data: [] }) }));
// Agent model controls have separate coverage; retain the real setup form and step selection.
vi.mock("@/hooks/useSelectableLLMModels", () => ({ useSelectableLLMModels: () => ({}) }));
vi.mock("./PlanningReviewForm", () => ({
  PlanningReviewForm: ({ draft, onChange }: Parameters<typeof PlanningReviewForm>[0]) => {
    hooks.editConfiguration.mockImplementation((configuration) => {
      const component = draft.components[0];
      const next = { ...component, configuration: { ...component.configuration, ...configuration } };
      onChange({ ...draft, components: [next] });
    });
    return null;
  },
}));

export const automation: FactoriesFactoryCustomAutomation = {
  automation: { id: "custom-1", name: "Deploy preview" },
  settings: {
    startMode: "START_MODE_MANUAL",
    steps: [{ name: "Deploy", type: "TYPE_PROMPT", prompt: "Deploy the preview." }],
  },
};
export const run: CanvasesCanvasRun = {
  id: "run-1",
  canvasId: "custom-1",
  state: "STATE_FINISHED",
  result: "RESULT_PASSED",
  task: { id: "task-1", key: "SP-123", title: "Preview settings" },
};

export const savedYaml = `# Saved from HTTP
apiVersion: v2
kind: Automation
name: Preview
agent:
  harness: codex
  model: gpt-5
  skip_setup_commands: true
  skip_repository_checkout: true
triggers:
  - uses: task_enters_stage
steps:
  - name: Print marker
    bash: echo original
  - {name: Review, working_directory: repo, prompt: Review the preview.}
`;
export const savedAutomation = {
  id: "custom-1",
  factory_id: "factory",
  stage: "backlog",
  name: "Preview",
  yaml: savedYaml,
  revision: 1,
};

export const timeoutEdits = [
  ["top-level", "timeout: 60m\n", "", 7200, ["2h", undefined]],
  ["agent-only", "", "  timeout: 60m\n", 7200, [undefined, "2h"]],
  ["dual-location", "timeout: 60m\n", "  timeout: 60m\n", 7200, ["2h", "2h"]],
  ["unchanged", "timeout: 60m\n", "  timeout: 60m\n", 3600, ["60m", "60m"]],
  ["nonnumeric", "timeout: 60m\n", "  timeout: 60m\n", "7200", ["60m", "60m"]],
  ["absent", "", "", 7200, ["2h", undefined]],
] as const;

export function automationWithTimeouts(location: (typeof timeoutEdits)[number][0], top: string, nested: string) {
  const stage: CustomAutomationColumn = location === "agent-only" ? "custom-qa" : "backlog";
  const yaml =
    location === "absent"
      ? savedYaml.replace(/^agent:\n(?: {2}.*\n)+/m, "")
      : savedYaml.replace("agent:\n", `${top}agent:\n${nested}`);
  const placed = { ...savedAutomation, stage, yaml };
  const fetch = vi
    .spyOn(globalThis, "fetch")
    .mockImplementation(async (_url, init) =>
      Response.json(init?.method === "PUT" ? { ...placed, revision: 2 } : placed),
    );
  return { placed, fetch };
}

export function resetModalHooks() {
  Object.values(hooks).forEach((hook) => hook.mockReset());
  hooks.describe.mockReturnValue({ data: automation });
  hooks.runs.mockImplementation((canvasId: string) => ({
    data: {
      pages: [
        {
          runs:
            canvasId === "custom-1" ? [run] : [{ ...run, id: "other-run", task: { title: "Other automation task" } }],
        },
      ],
    },
  }));
  hooks.run.mockReturnValue({ data: { run } });
}

const manualDefinition: AutomationDefinition = {
  ...parseAutomationForCanvas(savedYaml, "backlog"),
  triggers: [{ id: "launch", run_context: ["task"], uses: "manual" }],
};
const refreshedDefinition: AutomationDefinition = {
  ...manualDefinition,
  name: "From GitHub",
  triggers: [
    { id: "daily", uses: "schedule", config: { cron: "30 11 * * *" } },
    { id: "launch", uses: "manual", run_context: ["workspace"] },
  ],
};
export const sourceSync = {
  initial: { ...savedAutomation, yaml: automationDefinitionYaml(manualDefinition) },
  updated: { ...savedAutomation, revision: 2, yaml: automationDefinitionYaml(refreshedDefinition) },
  next: refreshedDefinition,
};
