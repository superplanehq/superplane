export type GitHubEnterpriseHostPhase = "host" | "organization" | "app";

export function isGitHubEnterpriseAppStep(stepName?: string): boolean {
  return stepName === "createApp" || stepName === "installApp";
}

export function githubEnterpriseHostPhase(args: {
  integrationId?: string;
  ready?: boolean;
  currentStepName?: string;
  showHost?: boolean;
}): GitHubEnterpriseHostPhase {
  if (args.showHost || args.ready) return "host";
  if (isGitHubEnterpriseAppStep(args.currentStepName)) return "app";
  if (args.integrationId?.trim()) return "organization";
  return "host";
}
