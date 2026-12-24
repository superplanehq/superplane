import { RequirePermission } from "@/components/PermissionGate";
import { RequireExperimentalFeature } from "@/components/RequireExperimentalFeature";
import { usePageTitle } from "@/hooks/usePageTitle";
import { FEATURE_FACTORY_METRICS } from "@/lib/experimentalFeatures";
import type { ReactNode } from "react";
import { useFactoriesLayout } from "../layout/factoriesLayoutContext";
import { LiveMetrics } from "./metrics/LiveMetrics";

export function MetricsPage({ children }: { children?: ReactNode }) {
  return (
    <RequireExperimentalFeature featureId={FEATURE_FACTORY_METRICS}>
      <RequirePermission resource="work_orders" action="read">
        <WorkspaceMetrics>{children}</WorkspaceMetrics>
      </RequirePermission>
    </RequireExperimentalFeature>
  );
}

function WorkspaceMetrics({ children }: { children?: ReactNode }) {
  const { factory } = useFactoriesLayout();
  usePageTitle(["Metrics", factory?.name ?? "Workspace"]);

  return children ?? <LiveMetrics />;
}
