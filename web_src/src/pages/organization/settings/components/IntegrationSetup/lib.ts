import type { ConfigurationField, IntegrationSetupStepDefinition, OrganizationsIntegration } from "@/api-client";

function isMissingValue(value: unknown): boolean {
  if (value === null || value === undefined) {
    return true;
  }

  if (typeof value === "string") {
    return value.trim() === "";
  }

  if (Array.isArray(value)) {
    return value.length === 0;
  }

  return false;
}

export function getMissingRequiredFields(
  fields: Array<ConfigurationField> | undefined,
  values: Record<string, unknown>,
): Set<string> {
  const missing = new Set<string>();
  if (!fields) {
    return missing;
  }

  fields.forEach((field) => {
    if (!field.name || !field.required) {
      return;
    }

    if (isMissingValue(values[field.name])) {
      missing.add(field.name);
    }
  });

  return missing;
}

export function getNextIntegrationName(baseName: string, existingNames: Set<string>): string {
  const normalizedBaseName = baseName.trim() || "integration";
  if (!existingNames.has(normalizedBaseName)) {
    return normalizedBaseName;
  }

  let suffix = 2;
  let candidate = `${normalizedBaseName}-${suffix}`;
  while (existingNames.has(candidate)) {
    suffix += 1;
    candidate = `${normalizedBaseName}-${suffix}`;
  }

  return candidate;
}

/** Resolves github-<owner>, then github-<owner> (1), github-<owner> (2). */
export function getNextParentheticalIntegrationName(baseName: string, existingNames: Set<string>): string {
  const normalizedBaseName = baseName.trim() || "integration";
  if (!existingNames.has(normalizedBaseName)) {
    return normalizedBaseName;
  }

  let suffix = 1;
  let candidate = `${normalizedBaseName} (${suffix})`;
  while (existingNames.has(candidate)) {
    suffix += 1;
    candidate = `${normalizedBaseName} (${suffix})`;
  }

  return candidate;
}

export function getCurrentSetupStep(
  integration: OrganizationsIntegration | null,
): IntegrationSetupStepDefinition | null {
  return integration?.status?.setupState?.currentStep ?? null;
}

export function hasMissingSetupRevision(integration: OrganizationsIntegration): boolean {
  const setup = integration.status?.setupState;
  return Boolean(setup?.currentStep?.type && !setup.revision);
}

export function canRevertSetupStep(integration: OrganizationsIntegration | null): boolean {
  const previousSteps = integration?.status?.setupState?.previousSteps ?? [];
  return previousSteps.length > 0;
}

export function getInputStepContext(integration: OrganizationsIntegration) {
  return JSON.stringify(
    {
      step: integration.status?.setupState?.currentStep,
      previousSteps: integration.status?.setupState?.previousSteps,
      properties: integration.status?.properties,
      capabilities: integration.status?.capabilities
        ?.slice()
        .sort((left, right) => (left.name ?? "").localeCompare(right.name ?? "")),
      configuration: integration.spec?.configuration,
    },
    (_, value: unknown) => {
      if (!value || typeof value !== "object" || Array.isArray(value)) return value;
      const object = value as Record<string, unknown>;
      return Object.fromEntries(
        Object.keys(object)
          .sort()
          .map((key) => [key, object[key]]),
      );
    },
  );
}

function containsSensitiveInput(field: ConfigurationField): boolean {
  const { object, list } = field.typeOptions ?? {};
  return Boolean(
    field.sensitive ||
      object?.schema?.some(containsSensitiveInput) ||
      list?.itemDefinition?.schema?.some(containsSensitiveInput),
  );
}

export function reconcileStepInputs(
  values: Record<string, unknown>,
  current: OrganizationsIntegration | null,
  refreshed: OrganizationsIntegration,
): Record<string, unknown> {
  const setup = refreshed.status?.setupState;
  if (
    !current ||
    setup?.currentStep?.type !== "INPUTS" ||
    getInputStepContext(current) !== getInputStepContext(refreshed)
  ) {
    return {};
  }
  if (current.status?.setupState?.revision === setup.revision) return values;

  const retained = { ...values };
  for (const field of setup.currentStep.inputs ?? []) {
    if (field.name && containsSensitiveInput(field)) delete retained[field.name];
  }
  return retained;
}

/** Used for grouped capability checkbox UI and for clearing/selecting groups in sync. */
export function getGroupToggleState(capabilityNames: string[], selected: ReadonlySet<string>): "all" | "some" | "none" {
  if (capabilityNames.length === 0) {
    return "none";
  }

  let count = 0;
  for (const name of capabilityNames) {
    if (selected.has(name)) {
      count++;
    }
  }

  if (count === 0) {
    return "none";
  }
  if (count === capabilityNames.length) {
    return "all";
  }
  return "some";
}

/** Key that changes when the setup revision or input context changes. */
export function getResumeDescribeStateKey(describe: OrganizationsIntegration | null | undefined): string | null {
  if (!describe) return null;
  return JSON.stringify([
    describe.metadata?.updatedAt,
    describe.status?.setupState?.revision,
    getInputStepContext(describe),
  ]);
}

/**
 * Applies resume syncing when describe matches integration id and the state key differs from {@link lastKeyRef}.
 */
export function applyResumeDescribeIfChanged(
  setupIntegrationId: string | undefined,
  resumeDescribe: OrganizationsIntegration | null | undefined,
  lastKeyRef: { current: string | null },
  onApply: (describe: OrganizationsIntegration) => void,
): void {
  if (setupIntegrationId == null || setupIntegrationId === "") {
    return;
  }

  if (!resumeDescribe) {
    return;
  }

  if (resumeDescribe.metadata?.id !== setupIntegrationId) {
    return;
  }

  const resumeKey = getResumeDescribeStateKey(resumeDescribe);
  if (lastKeyRef.current === resumeKey) {
    return;
  }

  lastKeyRef.current = resumeKey;
  onApply(resumeDescribe);
}
