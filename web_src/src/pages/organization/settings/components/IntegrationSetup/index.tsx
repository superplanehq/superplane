import { SetupView } from "./SetupView";
import {
  useIntegrationSetupController,
  useIntegrationSetupRoute,
  type IntegrationSetupRoute,
} from "./useIntegrationSetupController";
import { useReportPageReady } from "@/hooks/useReportPageReady";

interface IntegrationSetupProps {
  organizationId: string;
}

export function IntegrationSetup({ organizationId }: IntegrationSetupProps) {
  const route = useIntegrationSetupRoute(organizationId);
  return (
    <IntegrationSetupSession
      key={JSON.stringify([organizationId, route.integrationName, route.setupIntegrationId])}
      organizationId={organizationId}
      route={route}
    />
  );
}

function IntegrationSetupSession({ organizationId, route }: IntegrationSetupProps & { route: IntegrationSetupRoute }) {
  const setup = useIntegrationSetupController(organizationId, route);

  useReportPageReady(!setup.queries.isAvailableIntegrationsLoading);

  return <SetupView setup={setup} />;
}
