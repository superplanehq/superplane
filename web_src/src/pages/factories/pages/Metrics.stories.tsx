import type { Meta, StoryObj } from "@storybook/react-vite";
import { FactoryLiveUpdates } from "@/hooks/useFactoryWebsocket";
import { FEATURE_FACTORY_METRICS, FEATURE_FACTORY_TASK_LABELS } from "@/lib/experimentalFeatures";
import { FactoriesHarness } from "../__fixtures__/FactoriesHarness";
import { PRIMARY_FACTORY_ROUTE_SEGMENT } from "../__fixtures__/factoryPageIds";
import { exampleMetrics, scansOnlyMetrics } from "../__fixtures__/workspaceMetricsFixtures";
import { MetricsPage } from "./MetricsPage";
import { MetricsDashboard } from "./metrics/MetricsDashboard";
import type { MetricsSnapshot } from "./metrics/metricsReport";

const meta = {
  title: "Factories/Pages/Metrics",
  component: MetricsPage,
  parameters: { layout: "fullscreen" },
} satisfies Meta<typeof MetricsPage>;

export default meta;
type Story = StoryObj<typeof meta>;

function workspace(snapshot: MetricsSnapshot, view = "overview") {
  const metrics = () => <MetricsDashboard snapshot={snapshot} sample />;
  return () => (
    <FactoryLiveUpdates.Provider value={false}>
      <FactoriesHarness
        mode="app"
        pathSuffix={`workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/metrics?view=${view}`}
        experimentalFeatures={[FEATURE_FACTORY_METRICS, FEATURE_FACTORY_TASK_LABELS]}
        pageOverrides={{ metrics }}
      />
    </FactoryLiveUpdates.Provider>
  );
}

export const Default: Story = { render: workspace(exampleMetrics) };
export const Velocity: Story = { render: workspace(exampleMetrics, "velocity") };
export const Health: Story = { render: workspace(exampleMetrics, "health") };
export const Spend: Story = { render: workspace(exampleMetrics, "spend") };
export const ScansOnly: Story = { render: workspace(scansOnlyMetrics) };
export const NoActivity: Story = { render: workspace({ asOf: exampleMetrics.asOf, tasks: [], runs: [] }) };
