import type { FactoriesFactoryAgentResource, FactoriesFactoryOnboarding } from "@/api-client";

export const canonicalRepository = (name: string) => name.trim().toLowerCase();

export function validatePROpenedYamlRepositories(
  value: unknown,
  field: string,
  problem: (path: string, reason: string) => never,
) {
  if (value === undefined) return;
  if (!Array.isArray(value) || value.length === 0) problem(field, "Select at least one workspace repository.");
  const seen = new Set<string>();
  value.forEach((repository, index) => {
    const entry = `${field}[${index}]`;
    if (typeof repository !== "string" || !/^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/.test(repository)) {
      problem(entry, "Enter a full repository name, such as acme/app.");
    }
    const canonical = canonicalRepository(repository);
    if (seen.has(canonical)) problem(entry, "Select each repository once.");
    seen.add(canonical);
  });
}

export function prOpenedRepositoryChoices(
  onboarding: FactoriesFactoryOnboarding | undefined,
  resources: FactoriesFactoryAgentResource[],
): string[] {
  const provider = onboarding?.vcsProvider?.trim() || "github";
  const eligible = resources.filter(
    (repo) =>
      repo.enabled === true &&
      repo.access?.trim().toLowerCase() === "write" &&
      (repo.vcsProvider?.trim().toLowerCase() || "github") === provider,
  );
  const names = new Map<string, string>();
  for (const name of [onboarding?.appRepository, ...eligible.map((repo) => repo.repository)]) {
    if (name?.trim() && !names.has(canonicalRepository(name))) names.set(canonicalRepository(name), name.trim());
  }
  return [...names.values()];
}

export function prOpenedRepositoryError(selected: string[] | undefined, available: string[] | undefined) {
  if (!selected) return "";
  if (!available) return "Loading workspace repositories…";
  if (!selected.length) return "Select at least one workspace repository.";
  const eligible = new Set(available.map(canonicalRepository));
  if (selected.some((name) => !eligible.has(canonicalRepository(name)))) {
    return "Remove unavailable repositories before you save.";
  }
  return "";
}
