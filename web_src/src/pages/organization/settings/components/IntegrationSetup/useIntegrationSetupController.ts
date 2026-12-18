import type {
  IntegrationSetupStepDefinition,
  IntegrationsIntegrationDefinition,
  OrganizationsIntegration,
} from "@/api-client";
import type { Dispatch, MutableRefObject, SetStateAction } from "react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useLocation, useNavigate, useParams } from "react-router";
import { useQueryClient } from "@tanstack/react-query";
import { usePageTitle } from "@/hooks/usePageTitle";
import { integrationDetailPath, useIntegrationsBasePath } from "@/lib/integrationSettingsPaths";
import {
  integrationKeys,
  useAvailableIntegrations,
  useConnectedIntegrations,
  useCreateIntegration,
  useDeleteIntegration,
  useIntegration,
  useNextIntegrationSetupStep,
  usePreviousIntegrationSetupStep,
} from "@/hooks/useIntegrations";
import { getIntegrationTypeDisplayName } from "@/lib/integrationDisplayName";
import { useIntegrationSetupActions } from "./useIntegrationSetupActions";
import {
  applyResumeDescribeIfChanged,
  canRevertSetupStep,
  getCurrentSetupStep,
  getNextIntegrationName,
  hasMissingSetupRevision,
  reconcileStepInputs,
} from "./lib";

type IntegrationSetupRouteState = {
  integrationId?: string;
};

export function useIntegrationSetupController(organizationId: string, route: IntegrationSetupRoute) {
  const queries = useIntegrationSetupQueries(organizationId, route.setupIntegrationId);
  const metadata = useIntegrationSetupMetadata({
    availableIntegrations: queries.availableIntegrations,
    connectedIntegrations: queries.connectedIntegrations,
    integrationName: route.integrationName,
  });
  const state = useIntegrationSetupLocalState({
    integrationName: route.integrationName,
    existingIntegrationNames: metadata.existingIntegrationNames,
    setupIntegrationId: route.setupIntegrationId,
    resumeIntegrationDescribe: queries.resumeIntegrationDescribe,
  });
  const progress = useIntegrationSetupProgress(state.createdIntegration, metadata.integrationLabel);
  useSyncSelectedCapabilitiesForStep(progress.currentStep, state.setSelectedCapabilities);
  const mutations = useIntegrationSetupMutations(organizationId, state.createdIntegration);
  const actions = useIntegrationSetupActions({
    organizationId,
    route,
    state,
    progress,
    mutations,
  });

  usePageTitle(["Integrations", progress.setupPageTitle]);
  useSetupCompletionRedirect({ route, queries, state, progress });

  return {
    organizationId,
    route,
    queries,
    metadata,
    state,
    progress,
    mutations,
    actions,
  };
}

export function useIntegrationSetupRoute(organizationId: string) {
  const navigate = useNavigate();
  const location = useLocation();
  const { integrationName: routeIntegrationName } = useParams<{ integrationName: string }>();
  const integrationName = routeIntegrationName || "";
  const integrationsHref = useIntegrationsBasePath(organizationId);
  const routeState = location.state as IntegrationSetupRouteState | null;
  // Query param supports opening setup in a new tab (location.state does not cross tabs).
  const integrationIdFromQuery = new URLSearchParams(location.search).get("integrationId") || undefined;

  return {
    navigate,
    integrationName,
    integrationsHref,
    setupIntegrationId: routeState?.integrationId || integrationIdFromQuery,
  };
}

function useIntegrationSetupQueries(organizationId: string, setupIntegrationId?: string) {
  const { data: availableIntegrations = [], isLoading: isAvailableIntegrationsLoading } = useAvailableIntegrations();
  const { data: connectedIntegrations = [] } = useConnectedIntegrations(organizationId);
  const canHydrateUnverifiedStep = useCanHydrateUnverifiedStep(organizationId, setupIntegrationId);
  const resumeQuery = useIntegration(organizationId, setupIntegrationId || "", hasMissingSetupRevision);
  const resumeDescribe = resumeQuery.data;
  const awaitingFreshDescribe = resumeDescribe && hasMissingSetupRevision(resumeDescribe) && !canHydrateUnverifiedStep;

  return {
    availableIntegrations,
    connectedIntegrations,
    resumeIntegrationDescribe: awaitingFreshDescribe ? undefined : resumeDescribe,
    isResumeDescribePending: resumeQuery.isPending,
    isResumeDescribeFetching: resumeQuery.isFetching,
    isResumeDescribePaused: resumeQuery.isPaused,
    retryResumeDescribe: resumeQuery.refetch,
    isAvailableIntegrationsLoading,
  };
}

function useCanHydrateUnverifiedStep(organizationId: string, integrationId?: string) {
  const cache = useQueryClient().getQueryCache();
  const [initial] = useState(() => {
    const queryKey = integrationKeys.integration(organizationId, integrationId || "");
    const query = cache.find<OrganizationsIntegration>({ queryKey, exact: true });
    return { data: query?.state.data, promise: query?.promise, fetchStatus: query?.state.fetchStatus };
  });
  const [canHydrateUnverifiedStep, setCanHydrateUnverifiedStep] = useState(() => {
    return Boolean(initial.data && !hasMissingSetupRevision(initial.data));
  });
  useEffect(() => {
    if (!integrationId || canHydrateUnverifiedStep) return;
    const queryKey = integrationKeys.integration(organizationId, integrationId);
    const findQuery = () => cache.find<OrganizationsIntegration>({ queryKey, exact: true });
    const unsubscribe = cache.subscribe((event) => {
      if (event.type !== "updated" || event.action.type !== "success") return;
      const query = findQuery();
      if (event.query !== query) return;
      const describe = query.state.data;
      // A revisionless cache write cannot substitute for the initial describe.
      if (describe && (!event.action.manual || !hasMissingSetupRevision(describe))) setCanHydrateUnverifiedStep(true);
    });

    // A describe can finish before subscription. Manual writes never resolve its request promise.
    let active = true;
    const query = findQuery();
    if (query?.state.data && !hasMissingSetupRevision(query.state.data)) setCanHydrateUnverifiedStep(true);
    const watchRequest = (request?: Promise<OrganizationsIntegration>) => {
      void request?.then(
        () => {
          if (active) setCanHydrateUnverifiedStep(true);
        },
        () => {},
      );
    };
    if (initial.fetchStatus !== "idle") watchRequest(initial.promise);
    if (query?.promise !== initial.promise) watchRequest(query?.promise);
    return () => {
      active = false;
      unsubscribe();
    };
  }, [cache, organizationId, integrationId, canHydrateUnverifiedStep, initial]);
  return canHydrateUnverifiedStep;
}

interface IntegrationSetupMetadataParams {
  availableIntegrations: IntegrationsIntegrationDefinition[];
  connectedIntegrations: OrganizationsIntegration[];
  integrationName: string;
}

function useIntegrationSetupMetadata({
  availableIntegrations,
  connectedIntegrations,
  integrationName,
}: IntegrationSetupMetadataParams) {
  const integrationDefinition = useMemo(
    () => availableIntegrations.find((integration) => integration.name === integrationName),
    [availableIntegrations, integrationName],
  );
  const integrationLabel =
    integrationDefinition?.label || getIntegrationTypeDisplayName(undefined, integrationName) || integrationName;
  const integrationCapabilities = useMemo(
    () => getIntegrationCapabilities(integrationDefinition),
    [integrationDefinition],
  );
  const existingIntegrationNames = useMemo(
    () => getExistingIntegrationNames(connectedIntegrations),
    [connectedIntegrations],
  );

  return {
    integrationDefinition,
    integrationLabel,
    integrationCapabilities,
    existingIntegrationNames,
  };
}

interface IntegrationSetupLocalStateParams {
  integrationName: string;
  existingIntegrationNames: Set<string>;
  setupIntegrationId?: string;
  resumeIntegrationDescribe?: OrganizationsIntegration | null;
}

function useIntegrationSetupLocalState({
  integrationName,
  existingIntegrationNames,
  setupIntegrationId,
  resumeIntegrationDescribe,
}: IntegrationSetupLocalStateParams) {
  const lastResumeDescribeKey = useRef<string | null>(null);
  const hasEditedInstanceName = useRef(false);
  const [instanceName, setInstanceName] = useState("");
  const handleInstanceNameChange = useCallback((value: string) => {
    hasEditedInstanceName.current = true;
    setInstanceName(value);
  }, []);
  const [{ createdIntegration, stepInputs, isSetupStepStale }, setDraft] = useState<{
    createdIntegration: OrganizationsIntegration | null;
    stepInputs: Record<string, unknown>;
    isSetupStepStale: boolean;
  }>({ createdIntegration: null, stepInputs: {}, isSetupStepStale: false });
  const setCreatedIntegration = useCallback((integration: OrganizationsIntegration | null) => {
    setDraft({
      createdIntegration: integration,
      stepInputs: {},
      isSetupStepStale: Boolean(integration && hasMissingSetupRevision(integration)),
    });
  }, []);
  const markSetupStepStale = useCallback(() => {
    setDraft((current) => ({ ...current, isSetupStepStale: true }));
  }, []);
  const applyRefreshedIntegration = useCallback((integration: OrganizationsIntegration) => {
    setDraft((current) => {
      if (hasMissingSetupRevision(integration)) {
        return { ...current, createdIntegration: current.createdIntegration ?? integration, isSetupStepStale: true };
      }
      return {
        createdIntegration: integration,
        stepInputs: reconcileStepInputs(current.stepInputs, current.createdIntegration, integration),
        isSetupStepStale: false,
      };
    });
  }, []);
  const setStepInput = useCallback((fieldName: string, value: unknown) => {
    setDraft((current) => ({ ...current, stepInputs: { ...current.stepInputs, [fieldName]: value } }));
  }, []);
  const [selectedCapabilities, setSelectedCapabilities] = useState<Set<string>>(new Set());
  const setters = useMemo(
    () => ({
      applyRefreshedIntegration,
      hasEditedInstanceName,
      setInstanceName,
    }),
    [applyRefreshedIntegration],
  );

  useDefaultInstanceName(
    instanceName,
    integrationName,
    existingIntegrationNames,
    hasEditedInstanceName,
    setInstanceName,
  );
  useResumeIntegrationDescribe(setupIntegrationId, resumeIntegrationDescribe, lastResumeDescribeKey, setters);

  return {
    instanceName,
    setInstanceName: handleInstanceNameChange,
    createdIntegration,
    setCreatedIntegration,
    applyRefreshedIntegration,
    markSetupStepStale,
    isSetupStepStale,
    stepInputs,
    setStepInput,
    selectedCapabilities,
    setSelectedCapabilities,
  };
}

function useSyncSelectedCapabilitiesForStep(
  currentStep: IntegrationSetupStepDefinition | null,
  setSelectedCapabilities: Dispatch<SetStateAction<Set<string>>>,
) {
  const offerKey = getCapabilitySelectionOfferKey(currentStep);

  useEffect(() => {
    if (!offerKey) {
      return;
    }
    const names = getCapabilitiesFromOfferKey(offerKey);
    setSelectedCapabilities(new Set(names));
  }, [offerKey, setSelectedCapabilities]);
}

function getCapabilitySelectionOfferKey(currentStep: IntegrationSetupStepDefinition | null) {
  if (currentStep?.type !== "CAPABILITY_SELECTION") {
    return "";
  }

  return JSON.stringify({
    name: currentStep.name ?? "",
    capabilities: (currentStep.capabilities ?? []).filter((name): name is string => Boolean(name)).sort(),
  });
}

function getCapabilitiesFromOfferKey(offerKey: string) {
  return (JSON.parse(offerKey) as { capabilities: string[] }).capabilities;
}

function useIntegrationSetupProgress(createdIntegration: OrganizationsIntegration | null, integrationLabel: string) {
  const currentStep = getCurrentSetupStep(createdIntegration);
  const canRevertCurrentStep = canRevertSetupStep(createdIntegration);
  const integrationReady = createdIntegration?.status?.state === "ready";
  const setupPageTitle = useMemo(
    () => getSetupPageTitle(createdIntegration, currentStep, integrationLabel),
    [createdIntegration, currentStep, integrationLabel],
  );

  return {
    currentStep,
    canRevertCurrentStep,
    integrationReady,
    setupPageTitle,
  };
}

function useIntegrationSetupMutations(organizationId: string, createdIntegration: OrganizationsIntegration | null) {
  const createMutation = useCreateIntegration(organizationId, "integrations_page");
  const submitStepMutation = useNextIntegrationSetupStep(organizationId);
  const revertStepMutation = usePreviousIntegrationSetupStep(organizationId);
  const deleteIntegrationMutation = useDeleteIntegration(organizationId, createdIntegration?.metadata?.id ?? "");

  return {
    createMutation,
    submitStepMutation,
    revertStepMutation,
    deleteIntegrationMutation,
  };
}

export type IntegrationSetupRoute = ReturnType<typeof useIntegrationSetupRoute>;
export type IntegrationSetupMetadata = ReturnType<typeof useIntegrationSetupMetadata>;
export type IntegrationSetupState = ReturnType<typeof useIntegrationSetupLocalState>;
export type IntegrationSetupProgress = ReturnType<typeof useIntegrationSetupProgress>;
export type IntegrationSetupMutations = ReturnType<typeof useIntegrationSetupMutations>;

interface ResumeStateSetters {
  applyRefreshedIntegration: (integration: OrganizationsIntegration) => void;
  hasEditedInstanceName: MutableRefObject<boolean>;
  setInstanceName: Dispatch<SetStateAction<string>>;
}

function useDefaultInstanceName(
  instanceName: string,
  integrationName: string,
  existingIntegrationNames: Set<string>,
  hasEditedInstanceName: MutableRefObject<boolean>,
  setInstanceName: Dispatch<SetStateAction<string>>,
) {
  useEffect(() => {
    if (instanceName || !integrationName || hasEditedInstanceName.current) {
      return;
    }

    setInstanceName(getNextIntegrationName(integrationName, existingIntegrationNames));
  }, [instanceName, integrationName, existingIntegrationNames, hasEditedInstanceName, setInstanceName]);
}

function useResumeIntegrationDescribe(
  setupIntegrationId: string | undefined,
  resumeIntegrationDescribe: OrganizationsIntegration | null | undefined,
  lastResumeDescribeKey: MutableRefObject<string | null>,
  setters: ResumeStateSetters,
) {
  useEffect(() => {
    applyResumeDescribeIfChanged(setupIntegrationId, resumeIntegrationDescribe, lastResumeDescribeKey, (describe) => {
      setters.applyRefreshedIntegration(describe);
      setters.hasEditedInstanceName.current = true;
      setters.setInstanceName(describe.metadata?.name || describe.metadata?.integrationName || "");
    });
  }, [setupIntegrationId, resumeIntegrationDescribe, lastResumeDescribeKey, setters]);
}

interface CompletionRedirectParams {
  route: ReturnType<typeof useIntegrationSetupRoute>;
  queries: ReturnType<typeof useIntegrationSetupQueries>;
  state: ReturnType<typeof useIntegrationSetupLocalState>;
  progress: ReturnType<typeof useIntegrationSetupProgress>;
}

function useSetupCompletionRedirect({ route, queries, state, progress }: CompletionRedirectParams) {
  useEffect(() => {
    const id = state.createdIntegration?.metadata?.id;
    if (!id || progress.currentStep) {
      return;
    }

    if (
      route.setupIntegrationId &&
      id === route.setupIntegrationId &&
      (queries.isResumeDescribePending || !queries.resumeIntegrationDescribe)
    ) {
      return;
    }

    route.navigate(integrationDetailPath(route.integrationsHref, id), { replace: true });
  }, [route, queries, state.createdIntegration, progress.currentStep]);
}

function getIntegrationCapabilities(integrationDefinition?: IntegrationsIntegrationDefinition) {
  return [...(integrationDefinition?.capabilities || [])]
    .filter((capability) => Boolean(capability.name))
    .sort((left, right) => left.label!.localeCompare(right.label!));
}

function getExistingIntegrationNames(connectedIntegrations: OrganizationsIntegration[]) {
  return new Set(
    connectedIntegrations
      .map((integration) => integration.metadata?.name?.trim())
      .filter((name): name is string => Boolean(name)),
  );
}

function getSetupPageTitle(
  createdIntegration: OrganizationsIntegration | null,
  currentStep: ReturnType<typeof getCurrentSetupStep>,
  integrationLabel: string,
) {
  if (!createdIntegration) {
    return `Set up ${integrationLabel}`;
  }

  if (currentStep) {
    const label = currentStep.label?.trim();
    if (currentStep.type === "DONE") {
      return label || "Setup complete";
    }
    if (label) {
      return label;
    }
  }

  return `Setup ${integrationLabel}`;
}
