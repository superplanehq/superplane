import { usePermissions } from "@/contexts/usePermissions";
import { useFactoryConfigurationReadOnly } from "@/hooks/useFactoryConfigurationReadOnly";
import { useIntegration } from "@/hooks/useIntegrations";
import { usePageTitle } from "@/hooks/usePageTitle";
import { Navigate, useNavigate } from "react-router";

import { useFactoriesLayout, type ResolvedFactoriesLayout } from "../layout/factoriesLayoutContext";
import { factoryHomePath, firstFactoryLineId } from "../lib/factoryPagePaths";
import { RiskScoreSetupDialog } from "./RiskScoreSetupDialog";
import { RISK_SCORE_SETUP_COPY } from "./riskScoreSetupCopy";

export function RiskScoreSetupPage() {
  const configurationReadOnly = useFactoryConfigurationReadOnly();
  const { organizationId, factoryId, routeSegment, factory } = useFactoriesLayout();
  const { canAct } = usePermissions();
  const lineId = firstFactoryLineId(factory);
  const navigate = useNavigate();

  usePageTitle([RISK_SCORE_SETUP_COPY.pageTitle, factory?.name ?? "Workspace"]);

  const boardHref = factoryHomePath(organizationId, routeSegment);
  const line = factory?.lines?.find((entry) => entry.id === lineId);
  const returnHref = boardHref;
  const setupValues = riskScoreSetupValues(factory);
  const githubIntegration = useIntegration(organizationId, setupValues.githubIntegrationId);
  const githubInstallationName = githubIntegration.data?.metadata?.name?.trim() ?? "";

  if (configurationReadOnly || !canAct("factories", "update") || !lineId || (factory && !line)) {
    return <Navigate to={boardHref} replace />;
  }

  return (
    <div className="h-full min-h-0" data-testid="risk-score-setup-page">
      <RiskScoreSetupDialog
        organizationId={organizationId}
        factoryId={factoryId}
        githubIntegrationId={setupValues.githubIntegrationId}
        githubInstallationName={githubInstallationName}
        appRepository={setupValues.appRepository}
        backlogRepository={setupValues.backlogRepository}
        defaultBranch={setupValues.defaultBranch}
        onClose={() => navigate(returnHref)}
        onCreated={() => navigate(returnHref)}
      />
    </div>
  );
}

function riskScoreSetupValues(factory: ResolvedFactoriesLayout["factory"]): {
  githubIntegrationId: string;
  appRepository: string;
  backlogRepository: string;
  defaultBranch: string;
} {
  const onboarding = factory?.onboarding;
  return {
    githubIntegrationId: onboarding?.vcsIntegrationId?.trim() ?? "",
    appRepository: onboarding?.appRepository?.trim() ?? "",
    backlogRepository: onboarding?.backlogRepository?.trim() ?? "",
    defaultBranch: onboarding?.defaultBranch?.trim() ?? "",
  };
}
