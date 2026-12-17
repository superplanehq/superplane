import type { FactoriesFactoryAgentResource, FactoriesFactoryOnboarding } from "@/api-client";

export const canonicalRepository = (name: string) => name.trim().toLowerCase();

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

export function prOpenedRepositoryError(selected: string[] | undefined, available: string[], loading: boolean) {
  if (!selected) return "";
  if (loading) return "Loading workspace repositories…";
  if (!selected.length) return "Select at least one workspace repository.";
  const eligible = new Set(available.map(canonicalRepository));
  if (selected.some((name) => !eligible.has(canonicalRepository(name)))) {
    return "Remove unavailable repositories before you save.";
  }
  return "";
}
