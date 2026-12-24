import { useState } from "react";
import { EmptyMetrics, MetricsComparison, MetricsLayout } from "./MetricsLayout";
import { useMetricsNavigation } from "./useMetricsNavigation";
import { useTaskLabelsEnabled } from "@/hooks/useTaskLabelsEnabled";

import { useFactoriesLayout } from "../../layout/factoriesLayoutContext";
import { MetricsOverview } from "./MetricsOverview";
import { MetricsDetails, MetricsWork, type Inspection } from "./MetricsWork";
import type { MetricsSnapshot } from "./metricsReport";

const columns = "grid min-w-0 grid-cols-1 gap-4 lg:grid-cols-[1.42fr_1fr]";

export function MetricsDashboard({ snapshot, sample = false }: { snapshot: MetricsSnapshot; sample?: boolean }) {
  const { organizationId } = useFactoriesLayout();
  const labelsEnabled = useTaskLabelsEnabled(organizationId);
  const navigation = useMetricsNavigation(snapshot, labelsEnabled);
  const { report, previous, view } = navigation;
  const [detail, inspect] = useState<Inspection | null>(null);
  const hasTasksForSpend = view.id === "spend" && report.taskCosts.tasks.length > 0;
  const active = report.runs.length || report.hasTaskActivity || hasTasksForSpend;
  return (
    <MetricsLayout navigation={navigation} sample={sample}>
      {active ? (
        <>
          {view.id === "overview" && <MetricsOverview report={report} previous={previous} />}
          <MetricsWork
            previous={previous}
            labelsEnabled={labelsEnabled}
            view={view.id}
            report={report}
            columns={columns}
            inspect={inspect}
          />
          {previous && <MetricsComparison start={previous.start} end={previous.end} />}
        </>
      ) : (
        <EmptyMetrics />
      )}
      <MetricsDetails detail={detail} close={() => inspect(null)} showLabels={labelsEnabled} report={report} />
    </MetricsLayout>
  );
}
