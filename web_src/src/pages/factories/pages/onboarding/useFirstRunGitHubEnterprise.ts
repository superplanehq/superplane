import {
  EmptyIntegrationDescribeError,
  fetchRecoveryDescribe,
  integrationKeys,
  useConnectedIntegrations,
  useCreateIntegration,
  useIntegration,
  useNextIntegrationSetupStep,
} from "@/hooks/useIntegrations";
import { rememberIntegrationSetupReturn } from "@/lib/integrationSetupReturn";
import { getApiErrorReason } from "@/lib/errors";
import { openRedirectPrompt } from "@/lib/integrations";
import { connectPrivateGitHubApp, githubPrivateAppSetupPath } from "@/lib/privateGitHubApp";
import { useQueryClient } from "@tanstack/react-query";
import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { useNavigate } from "react-router";

import { factorySettingsSectionPath } from "../../lib/factoryPagePaths";
import { writeOnboardingGithubEnterprise } from "./onboardingGithubEnterprise";

const GITHUB_OWNER_TYPE_ORGANIZATION = "Organization";
const GITHUB_LOCATION_ENTERPRISE_CLOUD = "ghe.com";

function githubEnterpriseIntegrationsBasePath(organizationId: string, factoryKey: string) {
  return factorySettingsSectionPath(organizationId, factoryKey, "organization", "integrations");
}

type RejectedOwnerStep = { organizationId: string; integrationId: string; revision: string };

function getOwnerStepRevision(described: ReturnType<typeof useIntegration>, rejectedStep?: RejectedOwnerStep) {
  if (described.isFetching || (described.isError && !(described.error instanceof EmptyIntegrationDescribeError))) {
    return undefined;
  }
  const setup = described.data?.status?.setupState;
  return setup?.currentStep?.name === "selectOwner" && setup.revision !== rejectedStep?.revision
    ? setup.revision
    : undefined;
}

function useOwnerStepRecovery(
  organizationId: string,
  integrationId: string,
  described: ReturnType<typeof useIntegration>,
) {
  const queryClient = useQueryClient();
  const [rejectedStep, setRejectedStep] = useState<RejectedOwnerStep>();
  const activeOwnerStep = useRef<{ current: boolean }>(null);
  useLayoutEffect(() => {
    if (!organizationId || !integrationId) return;
    const isActive = { current: true };
    activeOwnerStep.current = isActive;
    const queryKey = integrationKeys.integration(organizationId, integrationId);
    const cache = queryClient.getQueryCache();
    const unsubscribe = cache.subscribe((event) => {
      // Only a successful describe after the conflict can confirm the rejected revision.
      if (event.type !== "updated" || event.action.type !== "success" || event.action.manual) return;
      if (event.query !== cache.find({ queryKey, exact: true })) return;
      setRejectedStep((current) =>
        current?.organizationId === organizationId && current.integrationId === integrationId ? undefined : current,
      );
    });
    return () => {
      isActive.current = false;
      unsubscribe();
    };
  }, [queryClient, organizationId, integrationId]);
  const currentRejection =
    rejectedStep?.organizationId === organizationId && rejectedStep.integrationId === integrationId
      ? rejectedStep
      : undefined;
  const ownerRevision = getOwnerStepRevision(described, currentRejection);
  const refreshOwnerStep = async (isActive: typeof activeOwnerStep.current) => {
    if (!isActive?.current) return;
    await fetchRecoveryDescribe(queryClient, organizationId, integrationId, isActive).catch(() => undefined);
  };
  return { activeOwnerStep, ownerRevision, refreshOwnerStep, setRejectedStep };
}

export function useFirstRunGitHubEnterprise(args: {
  organizationId: string;
  factoryId: string;
  factoryKey: string;
  integrationId?: string;
  host?: string;
  onCreated?: (integrationId: string) => Promise<void> | void;
}) {
  const navigate = useNavigate();
  const { organizationId } = args;
  const createIntegration = useCreateIntegration(organizationId, "install_wizard");
  const nextSetupStep = useNextIntegrationSetupStep(organizationId);
  const connectedQuery = useConnectedIntegrations(organizationId, { enabled: Boolean(organizationId) });
  const connected = useMemo(() => connectedQuery.data ?? [], [connectedQuery.data]);
  const existingNames = useMemo(
    () =>
      new Set(
        connected
          .map((integration) => integration.metadata?.name?.trim())
          .filter((name): name is string => Boolean(name)),
      ),
    [connected],
  );
  const integrationId = args.integrationId?.trim() ?? "";
  const described = useIntegration(organizationId, integrationId);
  const { activeOwnerStep, ownerRevision, refreshOwnerStep, setRejectedStep } = useOwnerStepRecovery(
    organizationId,
    integrationId,
    described,
  );
  const instance = described.data ?? connected.find((integration) => integration.metadata?.id === integrationId);
  const ready = instance?.status?.state === "ready";
  const setupState = instance?.status?.setupState;
  const currentStep = setupState?.currentStep;
  const currentStepName = currentStep?.name?.trim() ?? "";
  const integrationsBasePath = githubEnterpriseIntegrationsBasePath(organizationId, args.factoryKey);

  const connect = async (host: string, returnTo: string) => {
    writeOnboardingGithubEnterprise(args.factoryId, true, host);
    return connectPrivateGitHubApp({
      useWizard: true,
      stayAfterCreate: true,
      organizationId: args.organizationId,
      integrationsBasePath,
      host,
      factoryOnboarding: true,
      returnTo,
      existingNames,
      connected,
      goTo: navigate,
      create: async (payload) => {
        const response = await createIntegration.mutateAsync(payload);
        return response.data;
      },
      onCreated: args.onCreated,
    });
  };

  const submitOwner = async (owner: string, returnTo: string) => {
    if (!integrationId || !ownerRevision)
      throw new Error("Could not load the GitHub Enterprise setup step. Try again.");
    const isActive = activeOwnerStep.current;
    rememberIntegrationSetupReturn(args.organizationId, returnTo);
    const response = await nextSetupStep
      .mutateAsync({
        integrationId,
        expectedStepRevision: ownerRevision,
        inputs: {
          githubLocation: GITHUB_LOCATION_ENTERPRISE_CLOUD,
          host: args.host?.trim() ?? "",
          ownerType: GITHUB_OWNER_TYPE_ORGANIZATION,
          owner,
        },
      })
      .catch(async (error: unknown) => {
        if (isActive?.current && getApiErrorReason(error) === "SETUP_STEP_CHANGED") {
          setRejectedStep({ organizationId, integrationId, revision: ownerRevision });
          await refreshOwnerStep(isActive);
        }
        throw error;
      });
    const step = response.data?.integration?.status?.setupState?.currentStep;
    if (!step?.redirectPrompt?.url) {
      throw new Error("The private GitHub App setup page did not open.");
    }
    openRedirectPrompt(step);
    return true;
  };

  const resume = (returnTo: string) => {
    if (!integrationId) {
      return false;
    }
    rememberIntegrationSetupReturn(args.organizationId, returnTo);
    if (currentStepName === "createApp") {
      openRedirectPrompt(currentStep ?? null);
      return Boolean(currentStep?.redirectPrompt?.url);
    }
    if (currentStepName === "selectOwner" || !currentStepName) {
      return false;
    }
    navigate(`${githubPrivateAppSetupPath(args.organizationId, integrationsBasePath)}?integrationId=${integrationId}`);
    return true;
  };

  return {
    connect,
    submitOwner,
    resume,
    ready,
    currentStepName,
    ownerStepReady: Boolean(ownerRevision),
    retryOwnerStep: described.isFetching ? undefined : () => void refreshOwnerStep(activeOwnerStep.current),
  };
}
