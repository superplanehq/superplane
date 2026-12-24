import type { Meta, StoryObj } from "@storybook/react-vite";
import { FactoryLiveUpdates } from "@/hooks/useFactoryWebsocket";
import { FEATURE_FACTORY_METRICS, FEATURE_FACTORY_TASK_LABELS } from "@/lib/experimentalFeatures";
import { FactoriesHarness } from "../__fixtures__/FactoriesHarness";
import { refundLineCanvasFixture } from "../__fixtures__/factoryOwnedCanvasFixture";
import { PRIMARY_FACTORY_ID, PRIMARY_FACTORY_ROUTE_SEGMENT } from "../__fixtures__/factoryPageIds";
import { defaultFactoriesFixture } from "../__fixtures__/factoryPageResponses";
import { selectHealthRun } from "../__fixtures__/healthPreviewCanvas";
import { healthPreviewOrders, healthPreviewSnapshot } from "../__fixtures__/healthPreviewFixtures";
import { exampleMetrics, scansOnlyMetrics } from "../__fixtures__/workspaceMetricsFixtures";
import { MetricsPage } from "./MetricsPage";
import { MetricsDashboard } from "./metrics/MetricsDashboard";
import type { MetricsSnapshot } from "./metrics/metricsReport";
import { useMetricsParams } from "./metrics/useMetricsNavigation";

const meta = {
  title: "Factories/Pages/Metrics",
  component: MetricsPage,
  parameters: { layout: "fullscreen" },
} satisfies Meta<typeof MetricsPage>;

export default meta;
type Story = StoryObj<typeof meta>;

const healthSnapshot = healthPreviewSnapshot(exampleMetrics);
const metricsFixture = {
  ...defaultFactoriesFixture,
  workOrdersByFactoryId: {
    ...defaultFactoriesFixture.workOrdersByFactoryId,
    [PRIMARY_FACTORY_ID]: [
      ...defaultFactoriesFixture.workOrdersByFactoryId[PRIMARY_FACTORY_ID],
      ...healthPreviewOrders(healthSnapshot),
    ],
  },
};

function workspace(snapshot: MetricsSnapshot, view = "overview") {
  const appFixture = refundLineCanvasFixture();
  function StoryMetrics() {
    const { params } = useMetricsParams();
    if (snapshot !== exampleMetrics || params.get("view") !== "health") {
      return <MetricsDashboard snapshot={snapshot} sample />;
    }
    return (
      <div
        className="contents"
        onClickCapture={(event) => {
          const link = event.target instanceof Element ? event.target.closest<HTMLAnchorElement>("a[href]") : null;
          const runId = link && new URLSearchParams(link.search).get("run");
          if (runId) selectHealthRun(appFixture, healthSnapshot, runId);
        }}
      >
        <MetricsDashboard snapshot={healthSnapshot} sample />
      </div>
    );
  }

  return () => (
    <FactoryLiveUpdates.Provider value={false}>
      <FactoriesHarness
        mode="app"
        appFixture={appFixture}
        factoriesFixture={snapshot === exampleMetrics ? metricsFixture : undefined}
        pathSuffix={`workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/metrics?view=${view}`}
        experimentalFeatures={[FEATURE_FACTORY_METRICS, FEATURE_FACTORY_TASK_LABELS]}
        pageOverrides={{ metrics: StoryMetrics }}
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
