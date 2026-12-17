import type { Dispatch, SetStateAction } from "react";
import { useCallback, useEffect, useRef, useState } from "react";
import { isCancelledError, useQueryClient, type QueryClient } from "@tanstack/react-query";
import type {
  IntegrationSetupMutations,
  IntegrationSetupProgress,
  IntegrationSetupRoute,
  IntegrationSetupState,
} from "./useIntegrationSetupController";
import { privateGitHubAppCreateConfiguration } from "@/lib/privateGitHubApp";
import { showErrorToast, showInfoToast } from "@/lib/toast";
import { fetchIntegration, integrationKeys } from "@/hooks/useIntegrations";
import { getApiErrorReason } from "@/lib/errors";
import { getGroupToggleState, hasMissingSetupRevision } from "./lib";
import type {
  IntegrationSetupStepDefinition,
  IntegrationSetupStepDefinitionType,
  OrganizationsIntegration,
} from "@/api-client";

interface SetupActionsParams {
  organizationId: string;
  route: IntegrationSetupRoute;
  state: IntegrationSetupState;
  progress: IntegrationSetupProgress;
  mutations: IntegrationSetupMutations;
}

export function useIntegrationSetupActions({ organizationId, route, state, progress, mutations }: SetupActionsParams) {
  const handleCreateIntegration = useCreateIntegrationHandler({ route, state, mutations });
  const capabilityToggles = useCapabilitySelectionActions({
    createMutation: mutations.createMutation,
    submitStepMutation: mutations.submitStepMutation,
    revertStepMutation: mutations.revertStepMutation,
    setSelectedCapabilities: state.setSelectedCapabilities,
  });
  const submission = useSubmitCurrentStepAction({ organizationId, state, progress, mutations });
  const handleRevertCurrentStep = useRevertCurrentStepAction({ state, progress, mutations });
  const handleDiscardIntegration = useDiscardIntegrationAction({ route, state, mutations });
  const handleSetupStepBack = useSetupStepBackAction({
    state,
    progress,
    handleRevertCurrentStep,
  });

  return {
    handleCreateIntegration,
    ...submission,
    handleDiscardIntegration,
    handleSetupStepBack,
    ...capabilityToggles,
  };
}

interface CreateIntegrationHandlerParams {
  route: IntegrationSetupRoute;
  state: IntegrationSetupState;
  mutations: Pick<IntegrationSetupMutations, "createMutation">;
}

function useCreateIntegrationHandler({ route, state, mutations }: CreateIntegrationHandlerParams) {
  return useCallback(async () => {
    const trimmedName = state.instanceName.trim();
    if (!trimmedName) {
      showErrorToast("Integration name is required");
      return;
    }

    try {
      const configuration = privateGitHubAppCreateConfiguration(route.integrationName);
      const response = await mutations.createMutation.mutateAsync({
        integrationName: route.integrationName,
        name: trimmedName,
        ...(configuration ? { configuration } : {}),
      });
      state.setCreatedIntegration(response.data?.integration || null);
    } catch {
      // Error is shown by inline alert.
    }
  }, [route.integrationName, state, mutations.createMutation]);
}

interface CapabilitySelectionActionsParams {
  createMutation: IntegrationSetupMutations["createMutation"];
  submitStepMutation: IntegrationSetupMutations["submitStepMutation"];
  revertStepMutation: IntegrationSetupMutations["revertStepMutation"];
  setSelectedCapabilities: Dispatch<SetStateAction<Set<string>>>;
}

function useCapabilitySelectionActions({
  createMutation,
  submitStepMutation,
  revertStepMutation,
  setSelectedCapabilities,
}: CapabilitySelectionActionsParams) {
  const toggleCapabilitySelection = useCallback(
    (capabilityName: string) => {
      if (createMutation.isPending || submitStepMutation.isPending || revertStepMutation.isPending) {
        return;
      }

      setSelectedCapabilities((current) => {
        const next = new Set(current);
        if (next.has(capabilityName)) {
          next.delete(capabilityName);
        } else {
          next.add(capabilityName);
        }
        return next;
      });
    },
    [createMutation.isPending, submitStepMutation.isPending, revertStepMutation.isPending, setSelectedCapabilities],
  );

  const toggleCapabilityGroup = useCallback(
    (capabilityNames: string[]) => {
      if (
        createMutation.isPending ||
        submitStepMutation.isPending ||
        revertStepMutation.isPending ||
        capabilityNames.length === 0
      ) {
        return;
      }

      setSelectedCapabilities((previous) => {
        const groupState = getGroupToggleState(capabilityNames, previous);
        const next = new Set(previous);
        if (groupState === "all") {
          capabilityNames.forEach((name) => next.delete(name));
        } else {
          capabilityNames.forEach((name) => next.add(name));
        }
        return next;
      });
    },
    [createMutation.isPending, submitStepMutation.isPending, revertStepMutation.isPending, setSelectedCapabilities],
  );

  return {
    toggleCapabilitySelection,
    toggleCapabilityGroup,
  };
}

interface CurrentStepActionParams {
  state: IntegrationSetupState;
  progress: IntegrationSetupProgress;
  mutations: Pick<IntegrationSetupMutations, "submitStepMutation" | "revertStepMutation">;
}

function submitStepBody(type: IntegrationSetupStepDefinitionType, state: IntegrationSetupState) {
  switch (type) {
    case "INPUTS":
      return {
        inputs: state.stepInputs,
      };

    case "CAPABILITY_SELECTION":
      return {
        capabilities: Array.from(state.selectedCapabilities),
      };
  }

  return {};
}

function canSubmitStep(step: IntegrationSetupStepDefinition, selectedCapabilities: Set<string>) {
  if (step.type !== "DONE" && !step.name) return false;
  if (step.type === "CAPABILITY_SELECTION" && step.capabilities?.length && selectedCapabilities.size === 0) {
    showErrorToast("Select at least one capability");
    return false;
  }
  return true;
}

async function fetchRecoveryDescribe(
  queryClient: QueryClient,
  organizationId: string,
  integrationId: string,
  isActive: { current: boolean },
) {
  const queryKey = integrationKeys.integration(organizationId, integrationId);
  // Recovery must read again after any describe that started before the conflict.
  await queryClient.cancelQueries({ queryKey, exact: true });
  if (!isActive.current) return;

  let request = queryClient.fetchQuery({
    queryKey,
    staleTime: 0,
    retry: false,
    networkMode: "always",
    queryFn: ({ signal }) => fetchIntegration(organizationId, integrationId, signal),
  });
  const cache = queryClient.getQueryCache();
  const findQuery = () => cache.find<OrganizationsIntegration>({ queryKey, exact: true });
  let activePromise = findQuery()?.promise;
  while (isActive.current) {
    const query = findQuery();
    let unsubscribe: (() => void) | undefined;
    try {
      const paused = new Promise<never>((_, reject) => {
        const rejectIfPaused = () => {
          if (query?.state.fetchStatus === "paused") reject(new Error("Integration describe is paused"));
        };
        unsubscribe = cache.subscribe((event) => {
          if (event.type === "updated" && event.query === query) rejectIfPaused();
        });
        rejectIfPaused();
      });
      return await Promise.race([request, paused]);
    } catch (error) {
      if (!isCancelledError(error)) throw error;
      // An invalidation can replace this request with a later describe of the same integration.
      const replacement = findQuery()?.promise;
      if (!replacement || replacement === activePromise) throw error;
      activePromise = request = replacement;
    } finally {
      unsubscribe?.();
    }
  }
}

function useSubmitCurrentStepAction({
  organizationId,
  state,
  progress,
  mutations,
}: CurrentStepActionParams & { organizationId: string }) {
  const queryClient = useQueryClient();
  const [isRefreshingStep, setIsRefreshingStep] = useState(false);
  const isActive = useRef(false);
  useEffect(() => {
    isActive.current = true;
    return () => {
      isActive.current = false;
    };
  }, []);
  const { submitStepMutation } = mutations;
  const expectedStepRevision = state.createdIntegration?.status?.setupState?.revision;

  const refreshStep = async () => {
    const integrationId = state.createdIntegration?.metadata?.id;
    if (!integrationId || !isActive.current) return;
    setIsRefreshingStep(true);
    try {
      const integration = await fetchRecoveryDescribe(queryClient, organizationId, integrationId, isActive);
      if (!isActive.current || !integration) return;
      state.applyRefreshedIntegration(integration);
      if (hasMissingSetupRevision(integration)) throw new Error("Setup revision is missing");
      submitStepMutation.reset();
      if (integration.status?.setupState?.currentStep?.type) {
        showInfoToast("Review the current setup step before you continue.");
      }
    } catch {
      if (isActive.current) showErrorToast("Could not load the current setup step. Try again.");
    } finally {
      if (isActive.current) setIsRefreshingStep(false);
    }
  };

  const handleSubmitCurrentStep = async () => {
    const integrationId = state.createdIntegration?.metadata?.id;
    if (!integrationId || !progress.currentStep || state.isSetupStepStale || isRefreshingStep) {
      return;
    }
    if (!expectedStepRevision || getApiErrorReason(submitStepMutation.error) === "SETUP_STEP_CHANGED") {
      await refreshStep();
      return;
    }

    if (!canSubmitStep(progress.currentStep, state.selectedCapabilities)) return;

    try {
      const response = await submitStepMutation.mutateAsync({
        integrationId,
        expectedStepRevision,
        ...submitStepBody(progress.currentStep.type!, state),
      });
      state.setCreatedIntegration(response.data?.integration || null);
    } catch (error) {
      if (getApiErrorReason(error) === "SETUP_STEP_CHANGED") await refreshStep();
    }
  };
  return { handleSubmitCurrentStep, isRefreshingStep, refreshStep };
}

function useRevertCurrentStepAction({ state, progress, mutations }: CurrentStepActionParams) {
  return useCallback(async () => {
    const integrationId = state.createdIntegration?.metadata?.id;
    if (!integrationId || !progress.currentStep || state.isSetupStepStale) {
      return;
    }

    if (progress.currentStep.type !== "DONE" && !progress.currentStep.name) {
      return;
    }

    try {
      const response = await mutations.revertStepMutation.mutateAsync({ integrationId });
      state.setCreatedIntegration(response.data?.integration || null);
    } catch {
      // Error is shown by inline alert.
    }
  }, [state, progress.currentStep, mutations.revertStepMutation]);
}

interface DiscardIntegrationActionParams {
  route: IntegrationSetupRoute;
  state: IntegrationSetupState;
  mutations: Pick<IntegrationSetupMutations, "deleteIntegrationMutation">;
}

function useDiscardIntegrationAction({ route, state, mutations }: DiscardIntegrationActionParams) {
  return useCallback(async () => {
    const integrationId = state.createdIntegration?.metadata?.id;
    if (!integrationId) {
      return;
    }
    if (!window.confirm("Delete this integration? It will be removed and this cannot be undone.")) {
      return;
    }
    try {
      await mutations.deleteIntegrationMutation.mutateAsync({
        integrationName: state.createdIntegration?.metadata?.integrationName ?? "",
      });
      state.setCreatedIntegration(null);
      route.navigate(route.integrationsHref);
    } catch {
      showErrorToast("Failed to delete integration");
    }
  }, [route, state, mutations.deleteIntegrationMutation]);
}

interface SetupStepBackActionParams {
  state: IntegrationSetupState;
  progress: IntegrationSetupProgress;
  handleRevertCurrentStep: () => Promise<void>;
}

function useSetupStepBackAction({ state, progress, handleRevertCurrentStep }: SetupStepBackActionParams) {
  return useCallback(async () => {
    if (!progress.currentStep || !state.createdIntegration?.metadata?.id) {
      return;
    }

    await handleRevertCurrentStep();
  }, [state, progress.currentStep, handleRevertCurrentStep]);
}
