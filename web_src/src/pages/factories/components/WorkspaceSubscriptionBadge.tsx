import type { FactoriesFactoryOnboarding } from "@/api-client";
import { Link } from "@/components/Link/link";
import { subscriptionName, workspaceSubscriptionProvider } from "@/lib/subscriptionAssignment";
import { WorkspaceStatusBadge, workspaceStatusLinkClassName } from "./WorkspaceStatusBadge";

export function WorkspaceSubscriptionBadge({
  onboarding,
  modelsUrl,
}: {
  onboarding?: FactoriesFactoryOnboarding;
  modelsUrl: string;
}) {
  if (!onboarding?.codexSubscription) return null;
  const provider = workspaceSubscriptionProvider(onboarding);
  const name = subscriptionName[provider];

  return (
    <WorkspaceStatusBadge icon={provider === "claude" ? "claude" : "openai"} label={`${name} subscription`}>
      <p className="text-muted-foreground">This workspace uses {name} subscriptions to run models.</p>
      <Link href={modelsUrl} className={workspaceStatusLinkClassName}>
        Open Models
      </Link>
    </WorkspaceStatusBadge>
  );
}
