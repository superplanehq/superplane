import { vi } from "bun:test";
import type { CanvasesCanvasRun, FactoriesFactoryCustomAutomation } from "@/api-client";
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
}));
vi.mock("@/hooks/useIntegrations", () => ({ useConnectedIntegrations: () => ({ data: [] }) }));
vi.mock("@/hooks/useFactoryCustomAutomationData", () => ({
  factoryCustomAutomationKey: (...parts: string[]) => ["custom", ...parts],
  useFactoryCustomAutomation: (...args: unknown[]) => hooks.describe(...args) ?? {},
  useCreateFactoryCustomAutomation: () => ({ mutateAsync: hooks.create }),
  useUpdateFactoryCustomAutomation: () => ({ mutateAsync: hooks.update }),
}));
vi.mock("@/hooks/useFactoryData", () => ({
  factoryQueryKeys: { detail: (...parts: string[]) => ["factories", ...parts] },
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
vi.mock("./PlanningReviewForm", () => ({ PlanningReviewForm: () => null }));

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
  - {name: Review, prompt: Review the preview.}
`;
export const savedAutomation = {
  id: "custom-1",
  factory_id: "factory",
  stage: "backlog",
  name: "Preview",
  yaml: savedYaml,
  revision: 1,
};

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
