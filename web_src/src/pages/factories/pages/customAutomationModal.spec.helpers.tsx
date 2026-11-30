import { render } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, useLocation, useNavigate } from "react-router";
import { vi } from "bun:test";
import { useState, type ReactNode } from "react";
import type { CanvasesCanvasRun, FactoriesFactoryCustomAutomation } from "@/api-client";
import type { CustomAutomationColumn } from "../lib/customAutomation";
import { useCommandPaletteShortcuts } from "@/components/GlobalCommandPalette/hooks";
import { ThemeProvider } from "@/contexts/ThemeProvider";
import { FactoriesLayoutContext } from "../layout/factoriesLayoutContext";
import { CustomAutomationSetupModal } from "./CustomAutomationSetupModal";

export const hooks = vi.hoisted(() => ({
  describe: vi.fn(),
  create: vi.fn(),
  update: vi.fn(),
  delete: vi.fn(),
  runs: vi.fn(),
  run: vi.fn(),
  runtime: vi.fn(),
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

export const createApp = vi.fn(async () => {});

function BrowserControls() {
  useCommandPaletteShortcuts({
    createCanvas: createApp,
    createCanvasDisabled: false,
    enabled: true,
    open: false,
    page: "root",
    search: "",
    setOpen: () => {},
    setPage: () => {},
    setSearch: () => {},
  });
  const location = useLocation();
  const navigate = useNavigate();
  return (
    <>
      <output data-testid="url">{location.search}</output>
      <button onClick={() => navigate(-1)}>Browser Back</button>
      <button onClick={() => navigate(1)}>Browser Forward</button>
    </>
  );
}

export function renderModal(
  search = "?customAutomation=custom-1",
  automationId: string | undefined = search.includes("customAutomation=new") ? undefined : "custom-1",
  columnKey?: CustomAutomationColumn,
  yamlEnabled = false,
) {
  const onClose = vi.fn();
  render(
    <MemoryRouter initialEntries={[`/org/workspaces/sp${search}`]}>
      <BrowserControls />
      <AutomationModalProviders>
        <CustomAutomationSetupModal
          automationId={automationId}
          columnKey={columnKey}
          yamlEnabled={yamlEnabled}
          onClose={onClose}
        />
      </AutomationModalProviders>
    </MemoryRouter>,
  );
  return onClose;
}

export function AutomationModalProviders({ children, managed = false }: { children: ReactNode; managed?: boolean }) {
  const [client] = useState(() => new QueryClient({ defaultOptions: { queries: { retry: false } } }));
  return (
    <FactoriesLayoutContext.Provider
      value={{
        organizationId: "org",
        factoryId: "factory",
        factoryKey: "sp",
        factory: {
          id: "factory",
          key: "sp",
          configurationSource: { enabled: managed, status: managed ? "failed" : "disabled" },
        },
        factories: [],
        openCreateWorkOrder: vi.fn(),
      }}
    >
      <QueryClientProvider client={client}>
        <ThemeProvider>{children}</ThemeProvider>
      </QueryClientProvider>
    </FactoriesLayoutContext.Provider>
  );
}
