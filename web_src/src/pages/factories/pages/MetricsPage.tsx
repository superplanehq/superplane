import { RequirePermission } from "@/components/PermissionGate";
import { usePageTitle } from "@/hooks/usePageTitle";
import { useFactoriesLayout } from "../layout/factoriesLayoutContext";
import { LiveMetrics } from "./metrics/LiveMetrics";

export function MetricsPage() {
  return (
    <RequirePermission resource="work_orders" action="read">
      <WorkspaceMetrics />
    </RequirePermission>
  );
}

function WorkspaceMetrics() {
  const { factory } = useFactoriesLayout();
  usePageTitle(["Metrics", factory?.name ?? "Workspace"]);

  return <LiveMetrics />;
}
