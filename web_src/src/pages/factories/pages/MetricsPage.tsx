import { RequirePermission } from "@/components/PermissionGate";
import { RequireExperimentalFeature } from "@/components/RequireExperimentalFeature";
import { usePageTitle } from "@/hooks/usePageTitle";
import { FEATURE_FACTORY_METRICS } from "@/lib/experimentalFeatures";
import { useFactoriesLayout } from "../layout/factoriesLayoutContext";
import { LiveMetrics } from "./metrics/LiveMetrics";

export function MetricsPage() {
  return (
    <RequireExperimentalFeature featureId={FEATURE_FACTORY_METRICS}>
      <RequirePermission resource="work_orders" action="read">
        <WorkspaceMetrics />
      </RequirePermission>
    </RequireExperimentalFeature>
  );
}

function WorkspaceMetrics() {
  const { factory } = useFactoriesLayout();
  usePageTitle(["Metrics", factory?.name ?? "Workspace"]);

  return <LiveMetrics />;
}
