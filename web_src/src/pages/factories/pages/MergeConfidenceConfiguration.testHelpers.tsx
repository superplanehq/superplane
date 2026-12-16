import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { vi } from "bun:test";
import type { SuperplaneComponentsNode } from "@/api-client";
import { experimentalFeaturesKeys } from "@/hooks/useExperimentalFeatures";
import { FactoriesLayoutContext } from "../layout/factoriesLayoutContext";
import { MergeConfidenceConfiguration } from "./MergeConfidenceConfiguration";
import type { PlanningReviewStep } from "./planningReviewMockup";

export function renderSettings(
  savedSteps: PlanningReviewStep[],
  onSave = vi.fn(),
  onClose = vi.fn(),
  publishing?: SuperplaneComponentsNode,
  options: {
    configuration?: Record<string, unknown>;
    publicationNodes?: SuperplaneComponentsNode[];
    yamlManaged?: boolean;
  } = {},
) {
  const agent: SuperplaneComponentsNode = {
    id: "assess-risk",
    name: "Assess risk",
    component: "runnerClaudeCode",
    configuration: { model: "sonnet", executionTimeoutSeconds: 3600, steps: savedSteps, ...options.configuration },
    concurrency: { max: 5, key: "pr" },
  };
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(experimentalFeaturesKeys.registry(), { features: [] });
  const rendered = render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <FactoriesLayoutContext.Provider
          value={{
            organizationId: "org",
            factoryId: "factory",
            factoryKey: "RF",
            factory: { configurationSource: { enabled: options.yamlManaged } },
            factories: [],
            openCreateWorkOrder: vi.fn(),
          }}
        >
          <MergeConfidenceConfiguration
            agent={agent}
            publishing={publishing}
            publicationNodes={options.publicationNodes}
            organizationId="org"
            factoryId="factory"
            canvasId="automation"
            onSave={onSave}
            onClose={onClose}
          />
        </FactoriesLayoutContext.Provider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
  return { onSave, onClose, unmount: rendered.unmount };
}
